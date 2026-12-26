package pyproc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIsTrustedPeer(t *testing.T) {
	trustCases := []struct {
		name        string
		peer        PeerCredentials
		workerPID   int32
		wantTrusted bool
	}{
		{"same user", PeerCredentials{UID: 1000, PID: 1}, 42, true},
		{"spawned process with dropped privileges", PeerCredentials{UID: 2000, PID: 42}, 42, true},
		{"other user", PeerCredentials{UID: 2000, PID: 1}, 42, false},
		{"other user, platform without peer PID", PeerCredentials{UID: 2000}, 0, false},
	}
	for _, testCase := range trustCases {
		t.Run(testCase.name, func(t *testing.T) {
			if trusted := isTrustedPeer(&testCase.peer, 1000, testCase.workerPID); trusted != testCase.wantTrusted {
				t.Errorf("isTrustedPeer() = %v, want %v", trusted, testCase.wantTrusted)
			}
		})
	}
}

func TestWorkerStart_RefusesNonSocketPath(t *testing.T) {
	regularFile := filepath.Join(t.TempDir(), "important.txt")
	if err := os.WriteFile(regularFile, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	worker := NewWorker(WorkerConfig{ID: "w", SocketPath: regularFile, PythonExec: "true", StartTimeout: time.Second}, nil)
	if err := worker.Start(context.Background()); err == nil {
		t.Fatal("expected Start to refuse a path that is not a socket")
	}
	if _, err := os.Stat(regularFile); err != nil {
		t.Errorf("file must not be removed: %v", err)
	}
	if workerState := worker.GetState(); workerState != WorkerStateStopped {
		t.Errorf("state = %v, want stopped", workerState)
	}
}

func TestWorkerStart_FailsWhenStaleSocketCannotBeRemoved(t *testing.T) {
	requireUnixSocket(t)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	socketDir := shortSocketDir(t)
	socketPath := filepath.Join(socketDir, "w.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	if err := os.Chmod(socketDir, 0500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(socketDir, 0700) }()

	worker := NewWorker(WorkerConfig{ID: "w", SocketPath: socketPath, PythonExec: "true", StartTimeout: time.Second}, nil)
	if err := worker.Start(context.Background()); err == nil {
		t.Fatal("expected Start to fail instead of using a socket it does not control")
	}
}

func TestWorkerStart_FailsFastWhenProcessExits(t *testing.T) {
	requireUnixSocket(t)
	worker := NewWorker(WorkerConfig{
		ID:           "w",
		SocketPath:   filepath.Join(shortSocketDir(t), "w.sock"),
		PythonExec:   "false",
		StartTimeout: 30 * time.Second,
	}, nil)
	startedAt := time.Now()
	err := worker.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("expected an early exit error, got %v", err)
	}
	if startupDuration := time.Since(startedAt); startupDuration > 10*time.Second {
		t.Errorf("Start took %v, expected it to fail fast", startupDuration)
	}
}

func TestSecureSocketPath_RejectsUnsafeInput(t *testing.T) {
	securityConfig := SocketSecurityConfig{SocketDir: t.TempDir(), DirPerms: 0750}
	for _, unsafeName := range []string{"", ".", "..", "../x.sock", "a/b.sock", "/abs.sock"} {
		if _, err := SecureSocketPath(securityConfig, unsafeName); err == nil {
			t.Errorf("expected socket name %q to be rejected", unsafeName)
		}
	}
}

func TestSecureSocketPath_RejectsSymlinkedDirectory(t *testing.T) {
	parentDir := t.TempDir()
	targetDir := filepath.Join(parentDir, "target")
	if err := os.Mkdir(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	symlinkPath := filepath.Join(parentDir, "link")
	if err := os.Symlink(targetDir, symlinkPath); err != nil {
		t.Fatal(err)
	}
	if _, err := SecureSocketPath(SocketSecurityConfig{SocketDir: symlinkPath, DirPerms: 0777}, "x.sock"); err == nil {
		t.Fatal("expected a symlinked socket directory to be rejected")
	}
	targetInfo, err := os.Stat(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	if targetInfo.Mode().Perm() != 0700 {
		t.Errorf("permissions of the symlink target changed to %o", targetInfo.Mode().Perm())
	}
}

func TestSecureSocketPath_KeepsNonSocketEntries(t *testing.T) {
	socketDir := t.TempDir()
	existingFile := filepath.Join(socketDir, "data", "file")
	if err := os.MkdirAll(filepath.Dir(existingFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SecureSocketPath(SocketSecurityConfig{SocketDir: socketDir, DirPerms: 0750}, "data"); err == nil {
		t.Fatal("expected an existing directory entry to be rejected")
	}
	if _, err := os.Stat(existingFile); err != nil {
		t.Errorf("existing data was removed: %v", err)
	}
}

func TestSecureListener_AcceptSkipsRejectedPeers(t *testing.T) {
	requireUnixSocket(t)
	socketDir := shortSocketDir(t)
	listener, err := NewSecureListener(filepath.Join(socketDir, "s.sock"), SocketSecurityConfig{
		SocketDir:   socketDir,
		SocketPerms: 0600,
		DirPerms:    0700,
		AllowedUIDs: []uint32{uint32(os.Geteuid()) + 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	acceptErrCh := make(chan error, 1)
	go func() {
		_, err := listener.Accept()
		acceptErrCh <- err
	}()
	rejectedClient, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rejectedClient.Close() }()

	// The rejected connection is closed, and Accept keeps serving.
	_ = rejectedClient.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := rejectedClient.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected the rejected connection to be closed, got %v", err)
	}
	select {
	case err := <-acceptErrCh:
		t.Fatalf("Accept returned for a rejected peer: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = listener.Close()
	if err := <-acceptErrCh; !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close = %v, want net.ErrClosed", err)
	}
}

func TestHMACListener_SurvivesBadClients(t *testing.T) {
	requireUnixSocket(t)
	socketPath := filepath.Join(shortSocketDir(t), "h.sock")
	unixListener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	sharedSecret := []byte("secret")
	listener := NewHMACListener(unixListener, sharedSecret)

	acceptErrCh := make(chan error, 1)
	go func() {
		serverConn, err := listener.Accept()
		if err == nil {
			_ = serverConn.Close()
		}
		acceptErrCh <- err
	}()

	// One client never answers the challenge, another uses the wrong secret.
	silentClient, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silentClient.Close() }()
	if _, err := DialSecure("unix", socketPath, []byte("wrong")); err == nil {
		t.Fatal("expected the wrong secret to be rejected")
	}

	dialStart := time.Now()
	validClient, err := DialSecure("unix", socketPath, sharedSecret)
	if err != nil {
		t.Fatalf("valid client was rejected: %v", err)
	}
	defer func() { _ = validClient.Close() }()
	if err := <-acceptErrCh; err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if dialDuration := time.Since(dialStart); dialDuration > 3*time.Second {
		t.Errorf("valid client waited %v behind a silent one", dialDuration)
	}

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := listener.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close = %v, want net.ErrClosed", err)
	}
}

// shortSocketDir returns a temporary directory whose path is short enough for a
// Unix domain socket on every platform.
func shortSocketDir(t *testing.T) string {
	t.Helper()
	socketDir, err := os.MkdirTemp("", "pp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	return socketDir
}
