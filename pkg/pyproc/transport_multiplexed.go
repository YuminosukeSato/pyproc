package pyproc

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

// MultiplexedTransport implements Transport with request multiplexing
type MultiplexedTransport struct {
	config TransportConfig
	logger *Logger
	conn   net.Conn
	framer *framing.Framer

	// Request tracking
	requestIDCounter atomic.Uint64
	pendingByID      map[uint64]*pendingCall
	pendingMu        sync.RWMutex
	writeMu          sync.Mutex

	// Connection state
	closed       atomic.Bool
	closeOnce    sync.Once
	stopReaderCh chan struct{}

	// Reader goroutine
	readerWG sync.WaitGroup
}

// pendingCall routes a response or transport error to the waiting caller.
type pendingCall struct {
	requestID      uint64
	responseCh     chan *protocol.Response
	transportErrCh chan error
	unregisterOnce sync.Once
}

func (p *pendingCall) unregister(transport *MultiplexedTransport) {
	p.unregisterOnce.Do(func() {
		transport.pendingMu.Lock()
		delete(transport.pendingByID, p.requestID)
		transport.pendingMu.Unlock()
	})
}

var marshalMultiplexedRequest = func(request *protocol.Request) ([]byte, error) {
	return request.Marshal()
}

// NewMultiplexedTransport creates a new multiplexed transport
func NewMultiplexedTransport(config TransportConfig, logger *Logger) (*MultiplexedTransport, error) {
	if config.Address == "" {
		return nil, fmt.Errorf("address is required for multiplexed transport")
	}

	transport := &MultiplexedTransport{
		config:       config,
		logger:       logger,
		pendingByID:  make(map[uint64]*pendingCall),
		stopReaderCh: make(chan struct{}),
	}

	// Connect to the socket
	if err := transport.connect(); err != nil {
		return nil, err
	}

	// Start the reader goroutine
	transport.readerWG.Add(1)
	go transport.dispatchResponses()

	return transport, nil
}

// connect establishes the connection
func (t *MultiplexedTransport) connect() error {
	dialTimeout := 5 * time.Second
	if configuredDialTimeout, ok := t.config.Options["timeout"].(time.Duration); ok {
		dialTimeout = configuredDialTimeout
	}

	// Connect with timeout
	conn, err := net.DialTimeout("unix", t.config.Address, dialTimeout)
	if err != nil {
		return fmt.Errorf("failed to connect to %s: %w", t.config.Address, err)
	}

	t.conn = conn
	t.framer = framing.NewFramer(conn)

	t.logger.Debug("multiplexed transport connected", "address", t.config.Address)
	return nil
}

// dispatchResponses routes each response to the call with the matching request ID.
func (t *MultiplexedTransport) dispatchResponses() {
	defer t.readerWG.Done()

	for {
		select {
		case <-t.stopReaderCh:
			return
		default:
		}

		// Read a frame
		responseFrame, err := t.framer.ReadFrame()
		if err != nil {
			if t.closed.Load() {
				return // Expected on shutdown
			}
			t.logger.Error("failed to read frame", "error", err)
			t.shutdownOnReadError(err)
			return
		}

		// Parse response
		var response protocol.Response
		if err := response.Unmarshal(responseFrame.Payload); err != nil {
			t.logger.Error("failed to unmarshal response", "error", err)
			continue
		}

		// Prefer request ID from payload; fall back to frame header if present.
		if response.ID == 0 && responseFrame.Header.RequestID != 0 {
			response.ID = responseFrame.Header.RequestID
		}

		// Find pending request
		t.pendingMu.RLock()
		call, ok := t.pendingByID[response.ID]
		t.pendingMu.RUnlock()

		if !ok {
			t.logger.Warn("received response for unknown request", "id", response.ID)
			continue
		}

		// Deliver response
		select {
		case call.responseCh <- &response:
		default:
			// Caller may have already timed out or exited
		}
	}
}

// shutdownOnReadError fails pending calls and marks the transport as closed.
func (t *MultiplexedTransport) shutdownOnReadError(err error) {
	t.pendingMu.RLock()
	pendingCalls := make([]*pendingCall, 0, len(t.pendingByID))
	for _, call := range t.pendingByID {
		pendingCalls = append(pendingCalls, call)
	}
	t.pendingMu.RUnlock()

	// Notify all pending requests of the error
	for _, call := range pendingCalls {
		select {
		case call.transportErrCh <- fmt.Errorf("connection error: %w", err):
		default:
		}
		call.unregister(t)
	}

	// Close the transport
	t.closed.Store(true)
	select {
	case <-t.stopReaderCh:
	default:
		close(t.stopReaderCh)
	}
}

// Call sends a request and receives a response
func (t *MultiplexedTransport) Call(ctx context.Context, req *protocol.Request) (*protocol.Response, error) {
	if t.closed.Load() {
		return nil, fmt.Errorf("transport is closed")
	}
	callStartedAt := time.Now()

	// Generate request ID
	requestID := t.requestIDCounter.Add(1)
	req.ID = requestID

	// Create pending request
	call := &pendingCall{
		requestID:      requestID,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}

	// Register pending request
	t.pendingMu.Lock()
	t.pendingByID[requestID] = call
	t.pendingMu.Unlock()

	// Clean up on exit
	defer call.unregister(t)

	// Marshal request
	encodedRequest, err := marshalMultiplexedRequest(req)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Create and write frame
	requestFrame := framing.NewFrame(requestID, encodedRequest)
	select {
	case <-ctx.Done():
		return nil, timeoutErrorForContext(ctx, callStartedAt)
	default:
	}

	t.writeMu.Lock()
	err = t.framer.WriteFrame(requestFrame)
	t.writeMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to write frame: %w", err)
	}

	transportTimeout := 30 * time.Second
	if configuredRequestTimeout, ok := t.config.Options["request_timeout"].(time.Duration); ok {
		transportTimeout = configuredRequestTimeout
	}
	deadline, timeoutKind, hasDeadline := effectiveDeadline(ctx, callStartedAt, nil, transportTimeout)
	var responseTimeoutCh <-chan time.Time
	var responseTimer *time.Timer
	if hasDeadline && timeoutKind != TimeoutKindContext {
		callBudget := callTimeoutBudget(callStartedAt, deadline)
		responseTimer = time.NewTimer(callBudget)
		responseTimeoutCh = responseTimer.C
		defer responseTimer.Stop()
	}

	// Wait for response
	select {
	case response := <-call.responseCh:
		return response, nil
	case err := <-call.transportErrCh:
		return nil, err
	case <-ctx.Done():
		if ctx.Err() == context.DeadlineExceeded {
			return nil, newTimeoutError(TimeoutKindContext, callTimeoutBudget(callStartedAt, deadline), context.DeadlineExceeded)
		}
		return nil, ctx.Err()
	case <-responseTimeoutCh:
		return nil, newTimeoutError(timeoutKind, callTimeoutBudget(callStartedAt, deadline), context.DeadlineExceeded)
	}
}

// Close closes the transport
func (t *MultiplexedTransport) Close() error {
	var closeErr error

	t.closeOnce.Do(func() {
		t.closed.Store(true)
		select {
		case <-t.stopReaderCh:
		default:
			close(t.stopReaderCh)
		}

		// Close connection
		if t.conn != nil {
			closeErr = t.conn.Close()
		}

		// Wait for reader to finish
		t.readerWG.Wait()

		// Clean up pending requests
		t.pendingMu.RLock()
		pendingCalls := make([]*pendingCall, 0, len(t.pendingByID))
		for _, call := range t.pendingByID {
			pendingCalls = append(pendingCalls, call)
		}
		t.pendingMu.RUnlock()
		for _, call := range pendingCalls {
			select {
			case call.transportErrCh <- fmt.Errorf("transport closed"):
			default:
			}
			call.unregister(t)
		}
	})

	return closeErr
}

// IsHealthy checks if the transport is healthy
func (t *MultiplexedTransport) IsHealthy() bool {
	return !t.closed.Load() && t.conn != nil
}
