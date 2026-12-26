package pyproc

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

// UDSTransport implements Transport using Unix Domain Sockets
type UDSTransport struct {
	config     TransportConfig
	logger     *Logger
	conn       net.Conn
	framer     *framing.Framer
	codec      Codec
	connMu     sync.Mutex
	closed     bool
	healthy    bool
	lastUsedAt time.Time
}

// NewUDSTransport creates a new UDS transport
func NewUDSTransport(config TransportConfig, logger *Logger) (*UDSTransport, error) {
	if config.Address == "" {
		return nil, fmt.Errorf("address is required for UDS transport")
	}

	// Create codec (default to JSON)
	codecType := CodecJSON
	if configuredCodec, ok := config.Options["codec"].(string); ok {
		codecType = CodecType(configuredCodec)
	}

	codec, err := NewCodec(codecType)
	if err != nil {
		return nil, fmt.Errorf("failed to create codec: %w", err)
	}

	transport := &UDSTransport{
		config:  config,
		logger:  logger,
		codec:   codec,
		healthy: false,
	}

	// Establish connection
	if err := transport.connect(); err != nil {
		return nil, err
	}

	return transport, nil
}

// connect establishes the UDS connection
func (t *UDSTransport) connect() error {
	t.connMu.Lock()
	defer t.connMu.Unlock()

	if t.conn != nil {
		_ = t.conn.Close()
	}

	// Connect with timeout
	dialTimeout := 5 * time.Second
	if configuredDialTimeout, ok := t.config.Options["timeout"].(time.Duration); ok {
		dialTimeout = configuredDialTimeout
	}

	conn, err := net.DialTimeout("unix", t.config.Address, dialTimeout)
	if err != nil {
		return fmt.Errorf("failed to connect to %s: %w", t.config.Address, err)
	}
	if err := t.verifyPeer(conn); err != nil {
		return err
	}

	t.conn = conn
	t.framer = framing.NewFramer(conn)
	t.healthy = true
	t.lastUsedAt = time.Now()

	t.logger.Debug("UDS transport connected", "address", t.config.Address)
	return nil
}

// verifyPeer runs the optional "verify_peer" check and closes conn if it fails.
func (t *UDSTransport) verifyPeer(conn net.Conn) error {
	peerVerifier, ok := t.config.Options["verify_peer"].(func(net.Conn) error)
	if !ok {
		return nil
	}
	if err := peerVerifier(conn); err != nil {
		_ = conn.Close()
		return err
	}
	return nil
}

// Call sends a request and receives a response
func (t *UDSTransport) Call(ctx context.Context, req *protocol.Request) (*protocol.Response, error) {
	t.connMu.Lock()
	defer t.connMu.Unlock()

	if t.closed {
		return nil, fmt.Errorf("transport is closed")
	}

	// Check connection health
	if !t.healthy || t.conn == nil {
		if err := t.reconnectLocked(); err != nil {
			return nil, fmt.Errorf("failed to reconnect: %w", err)
		}
	}

	// Set deadline from context
	if deadline, ok := ctx.Deadline(); ok {
		if err := t.conn.SetDeadline(deadline); err != nil {
			return nil, fmt.Errorf("failed to set deadline: %w", err)
		}
		defer func() { _ = t.conn.SetDeadline(time.Time{}) }()
	}

	// Send request
	encodedRequest, err := req.Marshal()
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	if err := t.framer.WriteMessage(encodedRequest); err != nil {
		t.healthy = false
		return nil, fmt.Errorf("failed to write request: %w", err)
	}

	// Read response
	encodedResponse, err := t.framer.ReadMessage()
	if err != nil {
		t.healthy = false
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	// Unmarshal response
	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return nil, fmt.Errorf("failed to unmarshal response: %w", err)
	}

	t.lastUsedAt = time.Now()
	return &response, nil
}

// reconnectLocked reopens the worker socket while the caller holds connMu.
func (t *UDSTransport) reconnectLocked() error {
	if t.conn != nil {
		_ = t.conn.Close()
		t.conn = nil
	}

	// Reconnect with timeout
	dialTimeout := 5 * time.Second
	if configuredDialTimeout, ok := t.config.Options["timeout"].(time.Duration); ok {
		dialTimeout = configuredDialTimeout
	}

	conn, err := net.DialTimeout("unix", t.config.Address, dialTimeout)
	if err != nil {
		return fmt.Errorf("failed to reconnect to %s: %w", t.config.Address, err)
	}
	if err := t.verifyPeer(conn); err != nil {
		return err
	}

	t.conn = conn
	t.framer = framing.NewFramer(conn)
	t.healthy = true
	t.lastUsedAt = time.Now()

	t.logger.Debug("UDS transport reconnected", "address", t.config.Address)
	return nil
}

// Close closes the transport connection
func (t *UDSTransport) Close() error {
	t.connMu.Lock()
	defer t.connMu.Unlock()

	if t.closed {
		return nil
	}

	t.closed = true
	t.healthy = false

	if t.conn != nil {
		err := t.conn.Close()
		t.conn = nil
		return err
	}

	return nil
}

// IsHealthy checks if the transport is healthy
func (t *UDSTransport) IsHealthy() bool {
	t.connMu.Lock()
	defer t.connMu.Unlock()

	if t.closed || t.conn == nil {
		return false
	}

	// Check if connection has been idle too long
	idleTimeout := 30 * time.Second
	if configuredIdleTimeout, ok := t.config.Options["idle_timeout"].(time.Duration); ok {
		idleTimeout = configuredIdleTimeout
	}

	if time.Since(t.lastUsedAt) > idleTimeout {
		// Try a simple ping to verify connection
		if err := t.pingLocked(); err != nil {
			t.healthy = false
			return false
		}
	}

	return t.healthy
}

// pingLocked sends a health check request while the caller holds connMu.
func (t *UDSTransport) pingLocked() error {
	healthRequest, err := protocol.NewRequest(0, "health", nil)
	if err != nil {
		return err
	}

	encodedHealthRequest, err := healthRequest.Marshal()
	if err != nil {
		return err
	}

	// Set a short timeout for ping
	_ = t.conn.SetDeadline(time.Now().Add(1 * time.Second))
	defer func() { _ = t.conn.SetDeadline(time.Time{}) }()

	if err := t.framer.WriteMessage(encodedHealthRequest); err != nil {
		return err
	}

	_, err = t.framer.ReadMessage()
	return err
}
