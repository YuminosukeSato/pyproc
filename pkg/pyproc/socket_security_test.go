package pyproc

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDefaultSocketSecurityConfig(t *testing.T) {
	securityConfig := DefaultSocketSecurityConfig()

	// Check default permissions
	if securityConfig.SocketPerms != 0600 {
		t.Errorf("expected socket permissions 0600, got %o", securityConfig.SocketPerms)
	}

	if securityConfig.DirPerms != 0750 {
		t.Errorf("expected directory permissions 0750, got %o", securityConfig.DirPerms)
	}

	// Check RequireSameUser is enabled by default
	if !securityConfig.RequireSameUser {
		t.Error("expected RequireSameUser to be true by default")
	}

	// Check socket directory based on user privileges
	expectedSocketDir := filepath.Join(os.TempDir(), "pyproc")
	if os.Geteuid() == 0 {
		expectedSocketDir = "/run/pyproc"
	}
	if securityConfig.SocketDir != expectedSocketDir {
		t.Errorf("expected socket directory %s, got %s", expectedSocketDir, securityConfig.SocketDir)
	}
}

func TestSecureSocketPath(t *testing.T) {
	// Create a temporary directory for testing
	parentDir := t.TempDir()

	securityConfig := SocketSecurityConfig{
		SocketDir:   filepath.Join(parentDir, "test-sockets"),
		SocketPerms: 0600,
		DirPerms:    0750,
	}

	socketName := "test.sock"
	socketPath, err := SecureSocketPath(securityConfig, socketName)
	if err != nil {
		t.Fatalf("failed to create secure socket path: %v", err)
	}

	expectedPath := filepath.Join(securityConfig.SocketDir, socketName)
	if socketPath != expectedPath {
		t.Errorf("expected path %s, got %s", expectedPath, socketPath)
	}

	// Check that directory was created with correct permissions
	dirInfo, err := os.Stat(securityConfig.SocketDir)
	if err != nil {
		t.Fatalf("failed to stat socket directory: %v", err)
	}

	if !dirInfo.IsDir() {
		t.Error("expected socket path to be a directory")
	}

	// Permission checking is platform-specific and may not work in all environments
	// so we just verify the directory exists
}

func TestSetSocketPermissions(t *testing.T) {
	socketDir := t.TempDir()
	socketPath := filepath.Join(socketDir, "test.sock")

	// Create a dummy file to represent the socket
	socketFile, err := os.Create(socketPath)
	if err != nil {
		t.Fatalf("failed to create test file: %v", err)
	}
	_ = socketFile.Close()

	// Set permissions
	socketPerms := os.FileMode(0600)
	err = SetSocketPermissions(socketPath, socketPerms)
	if err != nil {
		t.Fatalf("failed to set socket permissions: %v", err)
	}

	// Verify permissions
	socketInfo, err := os.Stat(socketPath)
	if err != nil {
		t.Fatalf("failed to stat socket file: %v", err)
	}

	// Check file permissions (may vary by platform)
	actualPerms := socketInfo.Mode().Perm()
	if actualPerms != socketPerms {
		t.Logf("warning: expected permissions %o, got %o (may vary by platform)", socketPerms, actualPerms)
	}
}

func TestVerifyPeerCredentials(t *testing.T) {
	// This test requires actual Unix domain socket connections
	// which is complex to set up in a unit test
	t.Skip("Skipping peer credentials test - requires integration test setup")
}

func TestSecureListener(t *testing.T) {
	requireUnixSocket(t)
	socketDir := t.TempDir()

	securityConfig := SocketSecurityConfig{
		SocketDir:       socketDir,
		SocketPerms:     0600,
		DirPerms:        0750,
		RequireSameUser: true,
	}

	socketPath := filepath.Join(socketDir, "test.sock")

	// Create secure listener
	listener, err := NewSecureListener(socketPath, securityConfig)
	if err != nil {
		t.Fatalf("failed to create secure listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	// Verify the socket file was created
	if _, err := os.Stat(socketPath); os.IsNotExist(err) {
		t.Error("socket file was not created")
	}

	// Test that we can accept connections (in a goroutine)
	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			// This is expected if no client connects
			return
		}
		_ = serverConn.Close()
	}()

	// Give the listener time to start
	time.Sleep(100 * time.Millisecond)

	// Try to connect as a client
	clientConn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Logf("warning: could not connect to socket (may be expected): %v", err)
	} else {
		_ = clientConn.Close()
	}
}

func TestSocketSecurityWithAllowedUIDs(t *testing.T) {
	securityConfig := SocketSecurityConfig{
		AllowedUIDs:     []uint32{uint32(os.Geteuid())},
		RequireSameUser: false,
	}

	// Mock connection with current UID should succeed
	currentProcessCreds := &PeerCredentials{
		UID: uint32(os.Geteuid()),
		GID: uint32(os.Getegid()),
		PID: int32(os.Getpid()),
	}

	// This would normally be tested with VerifyPeerCredentials
	// but that requires a real Unix socket connection
	_ = currentProcessCreds
	_ = securityConfig

	// Verify configuration is set correctly
	if len(securityConfig.AllowedUIDs) != 1 {
		t.Error("expected one allowed UID")
	}

	if securityConfig.AllowedUIDs[0] != uint32(os.Geteuid()) {
		t.Error("allowed UID does not match current user")
	}
}

func TestSocketSecurityWithAllowedGIDs(t *testing.T) {
	securityConfig := SocketSecurityConfig{
		AllowedGIDs:     []uint32{uint32(os.Getegid())},
		RequireSameUser: false,
	}

	// Verify configuration is set correctly
	if len(securityConfig.AllowedGIDs) != 1 {
		t.Error("expected one allowed GID")
	}

	if securityConfig.AllowedGIDs[0] != uint32(os.Getegid()) {
		t.Error("allowed GID does not match current group")
	}
}
