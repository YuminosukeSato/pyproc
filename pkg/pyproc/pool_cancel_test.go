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

// startFakeWorker runs handleConn for every connection on a new socket.
func startFakeWorker(t *testing.T, handleConn func(net.Conn)) string {
	t.Helper()
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "fake")
	listener, err := net.Listen("unix", socketPath)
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
			go handleConn(conn)
		}
	}()
	return socketPath
}

func echoHandler(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	framer := framing.NewFramer(conn)
	for {
		encodedRequest, err := framer.ReadMessage()
		if err != nil {
			return
		}
		var request protocol.Request
		if err := request.Unmarshal(encodedRequest); err != nil || request.Method == "" {
			continue // cancellation message
		}
		response, _ := protocol.NewResponse(request.ID, request.Body)
		encodedResponse, _ := response.Marshal()
		if err := framer.WriteMessage(encodedResponse); err != nil {
			return
		}
	}
}

func startExternalPool(t *testing.T, socketPath string, poolConfig PoolConfig) *Pool {
	t.Helper()
	pool, err := NewPool(PoolOptions{
		Config:              poolConfig,
		ExternalMode:        true,
		ExternalSocketPaths: []string{socketPath},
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

	for callIndex := 0; callIndex < 3000; callIndex++ {
		ctx, cancel := context.WithCancel(context.Background())
		var echoOutput map[string]int
		err := pool.Call(ctx, "echo", map[string]int{"i": callIndex}, &echoOutput)
		cancel()
		if err != nil {
			t.Fatalf("call %d failed because of an earlier cancel: %v", callIndex, err)
		}
		if echoOutput["i"] != callIndex {
			t.Fatalf("call %d got response %v", callIndex, echoOutput)
		}
	}
}

// A worker that stops reading must not keep Call blocked past its deadline.
func TestPoolCall_DeadlineUnblocksStuckWrite(t *testing.T) {
	releaseWorker := make(chan struct{})
	socketPath := startFakeWorker(t, func(conn net.Conn) {
		<-releaseWorker
		_ = conn.Close()
	})
	pool := startExternalPool(t, socketPath, PoolConfig{})
	defer func() {
		close(releaseWorker)
		_ = pool.Shutdown(context.Background())
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	callErrCh := make(chan error, 1)
	go func() {
		callErrCh <- pool.Call(ctx, "big", make([]byte, 5*1024*1024), nil)
	}()
	select {
	case err := <-callErrCh:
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
	socketPath := filepath.Join(t.TempDir(), "b.sock")
	listenerFD, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = syscall.Close(listenerFD) }()
	if err := syscall.Bind(listenerFD, &syscall.SockaddrUnix{Name: socketPath}); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Listen(listenerFD, 1); err != nil {
		t.Fatal(err)
	}

	worker := NewExternalWorker(socketPath, time.Second)
	for probeIndex := 0; probeIndex < 5; probeIndex++ {
		if !worker.IsHealthy(context.Background()) {
			t.Fatalf("probe %d reported a listening worker as unhealthy", probeIndex)
		}
	}
}
