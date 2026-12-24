package pyproc

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

// startFakeWorker serves handle for every connection on a new socket.
func startFakeWorker(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	requireUnixSocket(t)
	path := tempSocketPath(t, "fake")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go handle(conn)
		}
	}()
	return path
}

func echoHandler(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	framer := framing.NewFramer(conn)
	for {
		data, err := framer.ReadMessage()
		if err != nil {
			return
		}
		var req protocol.Request
		if err := req.Unmarshal(data); err != nil || req.Method == "" {
			continue // cancellation message
		}
		resp, _ := protocol.NewResponse(req.ID, req.Body)
		out, _ := resp.Marshal()
		if err := framer.WriteMessage(out); err != nil {
			return
		}
	}
}

func startExternalPool(t *testing.T, path string, cfg PoolConfig) *Pool {
	t.Helper()
	pool, err := NewPool(PoolOptions{
		Config:              cfg,
		ExternalMode:        true,
		ExternalSocketPaths: []string{path},
	}, NewLogger(LoggingConfig{Level: "error", Format: "text"}))
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return pool
}

// Cancelling a context after its call returned must not affect the next call,
// which reuses the same pooled connection.
func TestPoolCall_LateCancelDoesNotBreakNextCall(t *testing.T) {
	pool := startExternalPool(t, startFakeWorker(t, echoHandler), PoolConfig{})
	defer func() { _ = pool.Shutdown(context.Background()) }()

	for i := 0; i < 3000; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		var out map[string]int
		err := pool.Call(ctx, "echo", map[string]int{"i": i}, &out)
		cancel()
		if err != nil {
			t.Fatalf("call %d failed because of an earlier cancel: %v", i, err)
		}
		if out["i"] != i {
			t.Fatalf("call %d got response %v", i, out)
		}
	}
}

// A worker that stops reading must not keep Call blocked past its deadline.
func TestPoolCall_DeadlineUnblocksStuckWrite(t *testing.T) {
	stop := make(chan struct{})
	path := startFakeWorker(t, func(conn net.Conn) {
		<-stop
		_ = conn.Close()
	})
	pool := startExternalPool(t, path, PoolConfig{})
	defer func() {
		close(stop)
		_ = pool.Shutdown(context.Background())
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- pool.Call(ctx, "big", make([]byte, 5*1024*1024), nil)
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Call returned %v, want context.DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Call is still blocked long after its deadline")
	}
}

// The Python worker serves one connection at a time, so health probes pile up in
// the listen backlog. A full backlog means busy, not dead.
func TestExternalWorker_HealthyWithFullBacklog(t *testing.T) {
	requireUnixSocket(t)
	if runtime.GOOS != "linux" {
		t.Skip("a full backlog reports EAGAIN only on Linux")
	}
	path := filepath.Join(t.TempDir(), "b.sock")
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := syscall.Bind(fd, &syscall.SockaddrUnix{Name: path}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(fd, 1); err != nil {
		t.Fatal(err)
	}

	worker := NewExternalWorker(path, time.Second)
	for i := 0; i < 5; i++ {
		if !worker.IsHealthy(context.Background()) {
			t.Fatalf("probe %d reported a listening worker as unhealthy", i)
		}
	}
}
