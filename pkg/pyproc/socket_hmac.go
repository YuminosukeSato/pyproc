package pyproc

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

// HMACAuth provides HMAC-based authentication for socket connections
type HMACAuth struct {
	secret []byte
}

// NewHMACAuth creates a new HMAC authenticator with the given secret
func NewHMACAuth(secret []byte) *HMACAuth {
	return &HMACAuth{
		secret: secret,
	}
}

// GenerateSecret generates a random secret key
func GenerateSecret() ([]byte, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("failed to generate secret: %w", err)
	}
	return secret, nil
}

// AuthenticateClient performs client-side authentication
func (h *HMACAuth) AuthenticateClient(conn net.Conn) error {
	// Set timeout for auth handshake
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return fmt.Errorf("failed to set deadline: %w", err)
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }() // Reset deadline

	// Read challenge from server
	challenge := make([]byte, 32)
	if _, err := io.ReadFull(conn, challenge); err != nil {
		return fmt.Errorf("failed to read challenge: %w", err)
	}

	// Compute HMAC response
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(challenge)
	response := mac.Sum(nil)

	// Send response
	if _, err := conn.Write(response); err != nil {
		return fmt.Errorf("failed to send response: %w", err)
	}

	// Read authentication result
	result := make([]byte, 1)
	if _, err := io.ReadFull(conn, result); err != nil {
		return fmt.Errorf("failed to read auth result: %w", err)
	}

	if result[0] != 1 {
		return fmt.Errorf("authentication failed")
	}

	return nil
}

// AuthenticateServer performs server-side authentication
func (h *HMACAuth) AuthenticateServer(conn net.Conn) error {
	// Set timeout for auth handshake
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return fmt.Errorf("failed to set deadline: %w", err)
	}
	defer func() { _ = conn.SetDeadline(time.Time{}) }() // Reset deadline

	// Generate random challenge
	challenge := make([]byte, 32)
	if _, err := rand.Read(challenge); err != nil {
		return fmt.Errorf("failed to generate challenge: %w", err)
	}

	// Send challenge to client
	if _, err := conn.Write(challenge); err != nil {
		return fmt.Errorf("failed to send challenge: %w", err)
	}

	// Read response from client
	response := make([]byte, 32)
	if _, err := io.ReadFull(conn, response); err != nil {
		return fmt.Errorf("failed to read response: %w", err)
	}

	// Verify HMAC
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(challenge)
	expected := mac.Sum(nil)

	if !hmac.Equal(response, expected) {
		// Authentication failed
		_, _ = conn.Write([]byte{0})
		return fmt.Errorf("HMAC verification failed")
	}

	// Authentication succeeded
	if _, err := conn.Write([]byte{1}); err != nil {
		return fmt.Errorf("failed to send auth success: %w", err)
	}

	return nil
}

// maxPendingHandshakes bounds how many unauthenticated connections an
// HMACListener serves at once.
const maxPendingHandshakes = 64

// HMACListener wraps a listener with HMAC authentication
type HMACListener struct {
	net.Listener
	auth *HMACAuth

	startOnce sync.Once
	closeOnce sync.Once
	results   chan acceptResult
	done      chan struct{}
}

type acceptResult struct {
	conn net.Conn
	err  error
}

// NewHMACListener creates a new HMAC-authenticated listener
func NewHMACListener(listener net.Listener, secret []byte) *HMACListener {
	return &HMACListener{
		Listener: listener,
		auth:     NewHMACAuth(secret),
		results:  make(chan acceptResult),
		done:     make(chan struct{}),
	}
}

// Accept returns the next authenticated connection. Handshakes run concurrently,
// and connections that fail authentication are closed and skipped, so a client
// without the secret can neither stall nor stop the server.
func (l *HMACListener) Accept() (net.Conn, error) {
	l.startOnce.Do(func() { go l.acceptLoop() })
	select {
	case res := <-l.results:
		return res.conn, res.err
	case <-l.done:
		return nil, net.ErrClosed
	}
}

// Close closes the underlying listener and unblocks Accept.
func (l *HMACListener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return l.Listener.Close()
}

func (l *HMACListener) acceptLoop() {
	pending := make(chan struct{}, maxPendingHandshakes)
	for {
		select {
		case pending <- struct{}{}:
		case <-l.done:
			return
		}
		conn, err := l.Listener.Accept()
		if err != nil {
			<-pending
			if !l.deliver(acceptResult{err: err}) {
				return
			}
			continue
		}
		go func() {
			defer func() { <-pending }()
			if err := l.auth.AuthenticateServer(conn); err != nil {
				_ = conn.Close()
				return
			}
			if !l.deliver(acceptResult{conn: conn}) {
				_ = conn.Close()
			}
		}()
	}
}

// deliver hands a result to Accept and reports whether the listener is still open.
func (l *HMACListener) deliver(res acceptResult) bool {
	select {
	case l.results <- res:
		return true
	case <-l.done:
		return false
	}
}

// SecureConn wraps a connection with HMAC authentication
type SecureConn struct {
	net.Conn
	authenticated bool
}

// DialSecure dials a connection with HMAC authentication
func DialSecure(network, address string, secret []byte) (*SecureConn, error) {
	conn, err := net.Dial(network, address)
	if err != nil {
		return nil, err
	}

	auth := NewHMACAuth(secret)
	if err := auth.AuthenticateClient(conn); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("authentication failed: %w", err)
	}

	return &SecureConn{
		Conn:          conn,
		authenticated: true,
	}, nil
}

// IsAuthenticated returns whether the connection is authenticated
func (c *SecureConn) IsAuthenticated() bool {
	return c.authenticated
}

// SecretFromString creates a secret from a string
func SecretFromString(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// SecretFromHex decodes a hex-encoded secret
func SecretFromHex(hexStr string) ([]byte, error) {
	return hex.DecodeString(hexStr)
}
