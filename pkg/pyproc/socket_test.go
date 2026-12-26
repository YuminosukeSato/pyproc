package pyproc

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNewSocketManager(t *testing.T) {
	socketConfig := SocketConfig{
		Dir:         "/tmp/test-sockets",
		Prefix:      "pyproc",
		Permissions: 0o600,
	}

	socketManager := NewSocketManager(socketConfig)

	if socketManager.socketDir != socketConfig.Dir {
		t.Errorf("expected dir %s, got %s", socketConfig.Dir, socketManager.socketDir)
	}
	if socketManager.filenamePrefix != socketConfig.Prefix {
		t.Errorf("expected prefix %s, got %s", socketConfig.Prefix, socketManager.filenamePrefix)
	}
	if socketManager.socketPerms != os.FileMode(socketConfig.Permissions) {
		t.Errorf("expected permissions %o, got %o", socketConfig.Permissions, socketManager.socketPerms)
	}
}

func TestGenerateSocketPath(t *testing.T) {
	socketManager := &SocketManager{
		socketDir:      "/tmp/sockets",
		filenamePrefix: "test",
	}

	socketPath := socketManager.GenerateSocketPath("worker-1")
	expectedPath := "/tmp/sockets/test-worker-1.sock"
	if socketPath != expectedPath {
		t.Errorf("expected %s, got %s", expectedPath, socketPath)
	}
}

func TestCleanupSocket(t *testing.T) {
	socketDir := t.TempDir()
	socketManager := &SocketManager{socketDir: socketDir}

	t.Run("socket does not exist", func(t *testing.T) {
		missingSocketPath := filepath.Join(socketDir, "nonexistent.sock")
		err := socketManager.CleanupSocket(missingSocketPath)
		if err != nil {
			t.Errorf("expected no error for non-existent socket, got %v", err)
		}
	})

	t.Run("socket exists and is removed", func(t *testing.T) {
		socketPath := filepath.Join(socketDir, "test.sock")
		if err := os.WriteFile(socketPath, []byte{}, 0o600); err != nil {
			t.Fatalf("failed to create test socket: %v", err)
		}

		err := socketManager.CleanupSocket(socketPath)
		if err != nil {
			t.Errorf("expected no error, got %v", err)
		}

		if _, err := os.Stat(socketPath); !os.IsNotExist(err) {
			t.Error("socket file should have been removed")
		}
	})
}

func TestCleanupAllSockets(t *testing.T) {
	socketDir := t.TempDir()
	socketManager := &SocketManager{
		socketDir:      socketDir,
		filenamePrefix: "pyproc",
	}

	socketPaths := []string{
		filepath.Join(socketDir, "pyproc-worker1.sock"),
		filepath.Join(socketDir, "pyproc-worker2.sock"),
		filepath.Join(socketDir, "other-worker.sock"),
	}
	for _, socketPath := range socketPaths {
		if err := os.WriteFile(socketPath, []byte{}, 0o600); err != nil {
			t.Fatalf("failed to create socket %s: %v", socketPath, err)
		}
	}

	err := socketManager.CleanupAllSockets()
	if err != nil {
		t.Errorf("CleanupAllSockets failed: %v", err)
	}

	if _, err := os.Stat(socketPaths[0]); !os.IsNotExist(err) {
		t.Error("pyproc-worker1.sock should have been removed")
	}
	if _, err := os.Stat(socketPaths[1]); !os.IsNotExist(err) {
		t.Error("pyproc-worker2.sock should have been removed")
	}
	if _, err := os.Stat(socketPaths[2]); os.IsNotExist(err) {
		t.Error("other-worker.sock should NOT have been removed")
	}
}

func TestEnsureSocketDir(t *testing.T) {
	parentDir := t.TempDir()
	socketDir := filepath.Join(parentDir, "nested", "sockets")
	socketManager := &SocketManager{socketDir: socketDir}

	err := socketManager.EnsureSocketDir()
	if err != nil {
		t.Fatalf("EnsureSocketDir failed: %v", err)
	}

	dirInfo, err := os.Stat(socketDir)
	if err != nil {
		t.Fatalf("failed to stat socket dir: %v", err)
	}
	if !dirInfo.IsDir() {
		t.Error("expected socket dir to be a directory")
	}
}

func TestSocketManager_SetSocketPermissions(t *testing.T) {
	socketDir := t.TempDir()
	socketPath := filepath.Join(socketDir, "test.sock")
	if err := os.WriteFile(socketPath, []byte{}, 0o644); err != nil {
		t.Fatalf("failed to create test socket: %v", err)
	}

	socketManager := &SocketManager{socketPerms: 0o600}
	err := socketManager.SetSocketPermissions(socketPath)
	if err != nil {
		t.Fatalf("SetSocketPermissions failed: %v", err)
	}

	socketInfo, err := os.Stat(socketPath)
	if err != nil {
		t.Fatalf("failed to stat socket: %v", err)
	}

	if socketInfo.Mode().Perm() != 0o600 {
		t.Errorf("expected permissions 0600, got %o", socketInfo.Mode().Perm())
	}
}
