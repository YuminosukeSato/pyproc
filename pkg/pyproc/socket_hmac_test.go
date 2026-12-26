package pyproc

import (
	"bytes"
	"encoding/hex"
	"net"
	"testing"
)

func TestNewHMACAuth(t *testing.T) {
	secret := []byte("test-secret-key")
	authenticator := NewHMACAuth(secret)

	if authenticator == nil {
		t.Fatal("expected non-nil HMACAuth")
	} else if !bytes.Equal(authenticator.secret, secret) {
		t.Error("secret mismatch")
	}
}

func TestGenerateSecret(t *testing.T) {
	firstSecret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret failed: %v", err)
	}

	if len(firstSecret) != 32 {
		t.Errorf("expected 32 bytes, got %d", len(firstSecret))
	}

	secondSecret, err := GenerateSecret()
	if err != nil {
		t.Fatalf("GenerateSecret failed: %v", err)
	}

	if bytes.Equal(firstSecret, secondSecret) {
		t.Error("generated secrets should be unique")
	}
}

func TestSecretFromString(t *testing.T) {
	secret := SecretFromString("my-password")

	if len(secret) != 32 {
		t.Errorf("expected 32 bytes (SHA256 output), got %d", len(secret))
	}

	samePasswordSecret := SecretFromString("my-password")
	if !bytes.Equal(secret, samePasswordSecret) {
		t.Error("same input should produce same secret")
	}

	differentPasswordSecret := SecretFromString("different-password")
	if bytes.Equal(secret, differentPasswordSecret) {
		t.Error("different input should produce different secret")
	}
}

func TestSecretFromHex(t *testing.T) {
	hexSecret := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	decodedSecret, err := SecretFromHex(hexSecret)
	if err != nil {
		t.Fatalf("SecretFromHex failed: %v", err)
	}

	if len(decodedSecret) != 32 {
		t.Errorf("expected 32 bytes, got %d", len(decodedSecret))
	}

	expectedSecret, _ := hex.DecodeString(hexSecret)
	if !bytes.Equal(decodedSecret, expectedSecret) {
		t.Error("decoded secret mismatch")
	}
}

func TestSecretFromHex_InvalidHex(t *testing.T) {
	_, err := SecretFromHex("not-valid-hex")
	if err == nil {
		t.Error("expected error for invalid hex")
	}
}

func TestHMACAuthClientServer(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "hmac-test")

	sharedSecret := []byte("shared-secret-key-for-testing")
	serverAuth := NewHMACAuth(sharedSecret)
	clientAuth := NewHMACAuth(sharedSecret)

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	serverAuthErrCh := make(chan error, 1)
	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			serverAuthErrCh <- err
			return
		}
		defer func() { _ = serverConn.Close() }()
		serverAuthErrCh <- serverAuth.AuthenticateServer(serverConn)
	}()

	clientConn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer func() { _ = clientConn.Close() }()

	err = clientAuth.AuthenticateClient(clientConn)
	if err != nil {
		t.Errorf("client authentication failed: %v", err)
	}

	if err := <-serverAuthErrCh; err != nil {
		t.Errorf("server authentication failed: %v", err)
	}
}

func TestHMACAuthWrongSecret(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "hmac-wrong")

	serverAuth := NewHMACAuth([]byte("server-secret"))
	clientAuth := NewHMACAuth([]byte("wrong-client-secret"))

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	serverAuthErrCh := make(chan error, 1)
	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			serverAuthErrCh <- err
			return
		}
		defer func() { _ = serverConn.Close() }()
		serverAuthErrCh <- serverAuth.AuthenticateServer(serverConn)
	}()

	clientConn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to connect: %v", err)
	}
	defer func() { _ = clientConn.Close() }()

	err = clientAuth.AuthenticateClient(clientConn)
	if err == nil {
		t.Error("expected authentication to fail with wrong secret")
	}

	if err := <-serverAuthErrCh; err == nil {
		t.Error("expected server to detect authentication failure")
	}
}

func TestNewHMACListener(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "hmac-listener")

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}

	secret := []byte("test-secret")
	hmacListener := NewHMACListener(listener, secret)

	if hmacListener == nil {
		t.Fatal("expected non-nil HMACListener")
	} else {
		if hmacListener.authenticator == nil {
			t.Error("expected non-nil auth in HMACListener")
		}
		_ = hmacListener.Close()
	}
}

func TestSecureConnIsAuthenticated(t *testing.T) {
	secureConn := &SecureConn{
		authenticated: true,
	}

	if !secureConn.IsAuthenticated() {
		t.Error("expected IsAuthenticated to return true")
	}

	secureConn.authenticated = false
	if secureConn.IsAuthenticated() {
		t.Error("expected IsAuthenticated to return false")
	}
}
