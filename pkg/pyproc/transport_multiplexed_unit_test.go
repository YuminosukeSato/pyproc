package pyproc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

func newMultiplexedPipe(t *testing.T, options map[string]interface{}) (*MultiplexedTransport, net.Conn) {
	t.Helper()
	if options == nil {
		options = map[string]interface{}{}
	}
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
	})
	transport := &MultiplexedTransport{
		config:       TransportConfig{Options: options},
		logger:       NewLogger(LoggingConfig{Level: "error"}),
		conn:         clientConn,
		framer:       framing.NewFramer(clientConn),
		pendingByID:  make(map[uint64]*pendingCall),
		stopReaderCh: make(chan struct{}),
	}
	return transport, serverConn
}

func startResponseDispatcher(t *testing.T, transport *MultiplexedTransport) {
	t.Helper()
	transport.readerWG.Add(1)
	go transport.dispatchResponses()
	t.Cleanup(func() { _ = transport.Close() })
}

func TestMultiplexedTransportCallSuccess(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	startResponseDispatcher(t, transport)
	serverFramer := framing.NewFramer(serverConn)

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		encodedRequest, err := serverFramer.ReadMessage()
		if err != nil {
			t.Errorf("server read failed: %v", err)
			return
		}
		var receivedRequest protocol.Request
		if err := receivedRequest.Unmarshal(encodedRequest); err != nil {
			t.Errorf("request unmarshal failed: %v", err)
			return
		}
		serverResponse, err := protocol.NewResponse(receivedRequest.ID, map[string]interface{}{"result": float64(receivedRequest.ID)})
		if err != nil {
			t.Errorf("response marshal failed: %v", err)
			return
		}
		encodedResponse, err := serverResponse.Marshal()
		if err != nil {
			t.Errorf("response marshal failed: %v", err)
			return
		}
		if err := serverFramer.WriteMessage(encodedResponse); err != nil {
			t.Errorf("server write failed: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	t.Cleanup(cancel)
	request, _ := protocol.NewRequest(0, "predict", map[string]interface{}{"value": 1})
	response, err := transport.Call(ctx, request)
	if err != nil {
		t.Fatalf("call failed: %v", err)
	}
	var responseBody map[string]interface{}
	if err := response.UnmarshalBody(&responseBody); err != nil {
		t.Fatalf("unmarshal body failed: %v", err)
	}
	if responseBody["result"] != float64(response.ID) {
		t.Fatalf("unexpected result: %v", responseBody["result"])
	}
	<-serverDone
}

func TestMultiplexedTransportCallClosed(t *testing.T) {
	transport := &MultiplexedTransport{}
	transport.closed.Store(true)
	_, err := transport.Call(context.Background(), &protocol.Request{})
	if err == nil {
		t.Fatal("expected error on closed transport")
	}
}

func TestMultiplexedTransportCallContextCanceledBeforeWrite(t *testing.T) {
	transport, _ := newMultiplexedPipe(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := transport.Call(ctx, &protocol.Request{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}
}

func TestMultiplexedTransportCallWriteError(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	_ = serverConn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	t.Cleanup(cancel)
	_, err := transport.Call(ctx, &protocol.Request{})
	if err == nil || !strings.Contains(err.Error(), "failed to write frame") {
		t.Fatalf("expected write error, got %v", err)
	}
}

func TestMultiplexedTransportCallContextDeadline(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	serverFramer := framing.NewFramer(serverConn)

	// Drain the request but do not respond.
	go func() {
		_, _ = serverFramer.ReadMessage()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	t.Cleanup(cancel)
	_, err := transport.Call(ctx, &protocol.Request{})
	var timeoutErr *TimeoutError
	if !errors.As(err, &timeoutErr) || timeoutErr.Kind != TimeoutKindContext {
		t.Fatalf("expected context TimeoutError, got %T (%v)", err, err)
	}
}

func TestMultiplexedTransportCallContextCanceledAfterWrite(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	serverFramer := framing.NewFramer(serverConn)

	requestRead := make(chan struct{})
	go func() {
		_, _ = serverFramer.ReadMessage()
		close(requestRead)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	callErrCh := make(chan error, 1)
	go func() {
		_, err := transport.Call(ctx, &protocol.Request{})
		callErrCh <- err
	}()

	<-requestRead
	cancel()

	err := <-callErrCh
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context canceled, got %v", err)
	}
}

func TestMultiplexedTransportCallTransportTimeout(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, map[string]interface{}{
		"request_timeout": 20 * time.Millisecond,
	})
	serverFramer := framing.NewFramer(serverConn)

	go func() {
		_, _ = serverFramer.ReadMessage()
	}()

	_, err := transport.Call(context.Background(), &protocol.Request{})
	var timeoutErr *TimeoutError
	if !errors.As(err, &timeoutErr) || timeoutErr.Kind != TimeoutKindTransport {
		t.Fatalf("expected transport TimeoutError, got %T (%v)", err, err)
	}
}

func TestMultiplexedTransportCallErrCh(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	serverFramer := framing.NewFramer(serverConn)

	requestRead := make(chan struct{})
	go func() {
		_, _ = serverFramer.ReadMessage()
		close(requestRead)
	}()

	callErrCh := make(chan error, 1)
	go func() {
		_, err := transport.Call(context.Background(), &protocol.Request{})
		callErrCh <- err
	}()

	<-requestRead
	transport.shutdownOnReadError(errors.New("boom"))
	err := <-callErrCh
	if err == nil || !strings.Contains(err.Error(), "connection error") {
		t.Fatalf("expected connection error, got %v", err)
	}
}

func TestMultiplexedTransportCallMarshalError(t *testing.T) {
	transport, _ := newMultiplexedPipe(t, nil)
	originalMarshalRequest := marshalMultiplexedRequest
	marshalMultiplexedRequest = func(*protocol.Request) ([]byte, error) {
		return nil, errors.New("marshal failed")
	}
	t.Cleanup(func() { marshalMultiplexedRequest = originalMarshalRequest })

	_, err := transport.Call(context.Background(), &protocol.Request{})
	if err == nil || !strings.Contains(err.Error(), "failed to marshal request") {
		t.Fatalf("expected marshal error, got %v", err)
	}
}

func TestMultiplexedTransportDispatchResponsesUnmarshalError(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	startResponseDispatcher(t, transport)
	serverFramer := framing.NewFramer(serverConn)
	if err := serverFramer.WriteMessage([]byte("not-json")); err != nil {
		t.Fatalf("failed to write invalid message: %v", err)
	}
	_ = serverConn.Close()
	time.Sleep(10 * time.Millisecond)
}

func TestMultiplexedTransportDispatchResponsesResponseChannelFull(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	startResponseDispatcher(t, transport)
	serverFramer := framing.NewFramer(serverConn)

	call := &pendingCall{
		requestID:      1,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	call.responseCh <- &protocol.Response{ID: 1, OK: true}
	transport.pendingMu.Lock()
	transport.pendingByID[1] = call
	transport.pendingMu.Unlock()

	response := &protocol.Response{ID: 1, OK: true, Body: []byte(`{}`)}
	encodedResponse, _ := response.Marshal()
	if err := serverFramer.WriteMessage(encodedResponse); err != nil {
		t.Fatalf("failed to write response: %v", err)
	}
	_ = serverConn.Close()
	time.Sleep(10 * time.Millisecond)
}

func TestMultiplexedTransportDispatchResponsesUnknownRequest(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	startResponseDispatcher(t, transport)
	serverFramer := framing.NewFramer(serverConn)

	response := &protocol.Response{
		ID:   999,
		OK:   true,
		Body: []byte(`{}`),
	}
	encodedResponse, _ := response.Marshal()
	if err := serverFramer.WriteMessage(encodedResponse); err != nil {
		t.Fatalf("failed to write response: %v", err)
	}
	_ = serverConn.Close()
	time.Sleep(10 * time.Millisecond)
}

func TestMultiplexedTransportDispatchResponsesHeaderFallback(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	transport.framer = framing.NewEnhancedFramer(transport.conn)
	startResponseDispatcher(t, transport)
	serverFramer := framing.NewEnhancedFramer(serverConn)

	call := &pendingCall{
		requestID:      7,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	transport.pendingMu.Lock()
	transport.pendingByID[7] = call
	transport.pendingMu.Unlock()

	response := &protocol.Response{
		ID:   0,
		OK:   true,
		Body: []byte(`{}`),
	}
	encodedResponse, _ := response.Marshal()
	responseFrame := framing.NewFrame(7, encodedResponse)
	if err := serverFramer.WriteFrame(responseFrame); err != nil {
		t.Fatalf("failed to write frame: %v", err)
	}

	select {
	case deliveredResponse := <-call.responseCh:
		if deliveredResponse.ID != 7 {
			t.Fatalf("expected response ID 7, got %d", deliveredResponse.ID)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("timed out waiting for response")
	}
}

func TestMultiplexedTransportDispatchResponsesClosedSkipsHandle(t *testing.T) {
	transport, serverConn := newMultiplexedPipe(t, nil)
	transport.closed.Store(true)
	transport.readerWG.Add(1)
	go transport.dispatchResponses()
	_ = serverConn.Close()
	transport.readerWG.Wait()
}

func TestMultiplexedTransportShutdownOnReadErrorClosedChannel(t *testing.T) {
	transport := &MultiplexedTransport{
		logger:       NewLogger(LoggingConfig{Level: "error"}),
		pendingByID:  make(map[uint64]*pendingCall),
		stopReaderCh: make(chan struct{}),
	}
	call := &pendingCall{
		requestID:      1,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	transport.pendingByID[1] = call
	close(transport.stopReaderCh)

	transport.shutdownOnReadError(errors.New("boom"))
	if !transport.closed.Load() {
		t.Fatal("expected transport to be closed")
	}
	if len(transport.pendingByID) != 0 {
		t.Fatal("expected pending to be cleared")
	}
}

func TestMultiplexedTransportShutdownOnReadErrorErrChannelFull(t *testing.T) {
	transport := &MultiplexedTransport{
		logger:       NewLogger(LoggingConfig{Level: "error"}),
		pendingByID:  make(map[uint64]*pendingCall),
		stopReaderCh: make(chan struct{}),
	}
	call := &pendingCall{
		requestID:      1,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	call.transportErrCh <- errors.New("filled")
	transport.pendingByID[1] = call

	transport.shutdownOnReadError(errors.New("boom"))
	if len(transport.pendingByID) != 0 {
		t.Fatal("expected pending to be cleared")
	}
}

func TestMultiplexedTransportCloseAndIsHealthy(t *testing.T) {
	transport, _ := newMultiplexedPipe(t, nil)
	call := &pendingCall{
		requestID:      1,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	transport.pendingByID[1] = call
	if !transport.IsHealthy() {
		t.Fatal("expected transport to be healthy")
	}
	if err := transport.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
	if transport.IsHealthy() {
		t.Fatal("expected transport to be unhealthy after close")
	}
	if len(transport.pendingByID) != 0 {
		t.Fatal("expected pending to be cleared on close")
	}
}

func TestMultiplexedTransportCloseErrChannelFull(t *testing.T) {
	transport, _ := newMultiplexedPipe(t, nil)
	call := &pendingCall{
		requestID:      1,
		responseCh:     make(chan *protocol.Response, 1),
		transportErrCh: make(chan error, 1),
	}
	call.transportErrCh <- errors.New("filled")
	transport.pendingByID[1] = call
	if err := transport.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
}

func TestMultiplexedTransportCloseWithClosedChannel(t *testing.T) {
	transport, _ := newMultiplexedPipe(t, nil)
	close(transport.stopReaderCh)
	if err := transport.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
}

func TestMultiplexedTransportConnectSuccess(t *testing.T) {
	requireUnixSocket(t)
	socketPath := filepath.Join(os.TempDir(), fmt.Sprintf("mux-connect-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.Remove(socketPath)
	})

	acceptDone := make(chan struct{})
	go func() {
		serverConn, _ := listener.Accept()
		if serverConn != nil {
			_ = serverConn.Close()
		}
		close(acceptDone)
	}()

	transport := &MultiplexedTransport{
		config: TransportConfig{
			Address: socketPath,
			Options: map[string]interface{}{
				"timeout": 50 * time.Millisecond,
			},
		},
		logger: NewLogger(LoggingConfig{Level: "error"}),
	}
	if err := transport.connect(); err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	if transport.conn == nil || transport.framer == nil {
		t.Fatal("expected connection and framer to be initialized")
	}
	<-acceptDone
	_ = transport.conn.Close()
}

func TestMultiplexedTransportConnectError(t *testing.T) {
	transport := &MultiplexedTransport{
		config: TransportConfig{
			Address: "/tmp/nonexistent-transport.sock",
		},
		logger: NewLogger(LoggingConfig{Level: "error"}),
	}
	if err := transport.connect(); err == nil {
		t.Fatal("expected connect error")
	}
}

func TestNewMultiplexedTransportSuccess(t *testing.T) {
	requireUnixSocket(t)
	socketPath := filepath.Join(os.TempDir(), fmt.Sprintf("mux-new-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.Remove(socketPath)
	})

	go func() {
		serverConn, _ := listener.Accept()
		if serverConn != nil {
			time.Sleep(20 * time.Millisecond)
			_ = serverConn.Close()
		}
	}()

	transport, err := NewMultiplexedTransport(TransportConfig{
		Type:    "multiplexed",
		Address: socketPath,
	}, NewLogger(LoggingConfig{Level: "error"}))
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}
	if err := transport.Close(); err != nil {
		t.Fatalf("close failed: %v", err)
	}
}
