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
	tests := []struct {
		name  string
		creds PeerCredentials
		pid   int32
		want  bool
	}{
		{"same user", PeerCredentials{UID: 1000, PID: 1}, 42, true},
		{"spawned process with dropped privileges", PeerCredentials{UID: 2000, PID: 42}, 42, true},
		{"other user", PeerCredentials{UID: 2000, PID: 1}, 42, false},
		{"other user, platform without peer PID", PeerCredentials{UID: 2000}, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isTrustedPeer(&tt.creds, 1000, tt.pid); got != tt.want {
				t.Errorf("isTrustedPeer() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWorkerStart_RefusesNonSocketPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "important.txt")
	if err := os.WriteFile(path, []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	w := NewWorker(WorkerConfig{ID: "w", SocketPath: path, PythonExec: "true", StartTimeout: time.Second}, nil)
	if err := w.Start(context.Background()); err == nil {
		t.Fatal("expected Start to refuse a path that is not a socket")
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file must not be removed: %v", err)
	}
	if got := w.GetState(); got != WorkerStateStopped {
		t.Errorf("state = %v, want stopped", got)
	}
}

func TestWorkerStart_FailsWhenStaleSocketCannotBeRemoved(t *testing.T) {
	requireUnixSocket(t)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := shortTempDir(t)
	path := filepath.Join(dir, "w.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0700) }()

	w := NewWorker(WorkerConfig{ID: "w", SocketPath: path, PythonExec: "true", StartTimeout: time.Second}, nil)
	if err := w.Start(context.Background()); err == nil {
		t.Fatal("expected Start to fail instead of using a socket it does not control")
	}
}

func TestWorkerStart_FailsFastWhenProcessExits(t *testing.T) {
	requireUnixSocket(t)
	w := NewWorker(WorkerConfig{
		ID:           "w",
		SocketPath:   filepath.Join(shortTempDir(t), "w.sock"),
		PythonExec:   "false",
		StartTimeout: 30 * time.Second,
	}, nil)
	start := time.Now()
	err := w.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("expected an early exit error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Start took %v, expected it to fail fast", elapsed)
	}
}

func TestSecureSocketPath_RejectsUnsafeInput(t *testing.T) {
	cfg := SocketSecurityConfig{SocketDir: t.TempDir(), DirPerms: 0750}
	for _, name := range []string{"", ".", "..", "../x.sock", "a/b.sock", "/abs.sock"} {
		if _, err := SecureSocketPath(cfg, name); err == nil {
			t.Errorf("expected socket name %q to be rejected", name)
		}
	}
}

func TestSecureSocketPath_RejectsSymlinkedDirectory(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := SecureSocketPath(SocketSecurityConfig{SocketDir: link, DirPerms: 0777}, "x.sock"); err == nil {
		t.Fatal("expected a symlinked socket directory to be rejected")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0700 {
		t.Errorf("permissions of the symlink target changed to %o", info.Mode().Perm())
	}
}

func TestSecureSocketPath_KeepsNonSocketEntries(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "data", "file")
	if err := os.MkdirAll(filepath.Dir(keep), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SecureSocketPath(SocketSecurityConfig{SocketDir: dir, DirPerms: 0750}, "data"); err == nil {
		t.Fatal("expected an existing directory entry to be rejected")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("existing data was removed: %v", err)
	}
}

func TestSecureListener_AcceptSkipsRejectedPeers(t *testing.T) {
	requireUnixSocket(t)
	dir := shortTempDir(t)
	listener, err := NewSecureListener(filepath.Join(dir, "s.sock"), SocketSecurityConfig{
		SocketDir:   dir,
		SocketPerms: 0600,
		DirPerms:    0700,
		AllowedUIDs: []uint32{uint32(os.Geteuid()) + 1},
	})
	if err != nil {
		t.Fatal(err)
	}

	accepted := make(chan error, 1)
	go func() {
		_, err := listener.Accept()
		accepted <- err
	}()
	conn, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	// The rejected connection is closed, and Accept keeps serving.
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected the rejected connection to be closed, got %v", err)
	}
	select {
	case err := <-accepted:
		t.Fatalf("Accept returned for a rejected peer: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = listener.Close()
	if err := <-accepted; !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close = %v, want net.ErrClosed", err)
	}
}

func TestHMACListener_SurvivesBadClients(t *testing.T) {
	requireUnixSocket(t)
	path := filepath.Join(shortTempDir(t), "h.sock")
	inner, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	secret := []byte("secret")
	listener := NewHMACListener(inner, secret)

	accepted := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			_ = conn.Close()
		}
		accepted <- err
	}()

	// One client never answers the challenge, another uses the wrong secret.
	silent, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	if _, err := DialSecure("unix", path, []byte("wrong")); err == nil {
		t.Fatal("expected the wrong secret to be rejected")
	}

	start := time.Now()
	conn, err := DialSecure("unix", path, secret)
	if err != nil {
		t.Fatalf("valid client was rejected: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := <-accepted; err != nil {
		t.Fatalf("Accept failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("valid client waited %v behind a silent one", elapsed)
	}

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := listener.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Errorf("Accept after Close = %v, want net.ErrClosed", err)
	}
}

// shortTempDir returns a temporary directory whose path is short enough for a
// Unix domain socket on every platform.
func shortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}
