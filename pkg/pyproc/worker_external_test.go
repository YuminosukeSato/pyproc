package pyproc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// startTestUnixListener creates a temporary Unix socket listener for testing.
// It uses /tmp directly to avoid macOS socket path length limits.
func startTestUnixListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	socketDir := filepath.Join(os.TempDir(), "pyproc")
	if err := os.MkdirAll(socketDir, 0755); err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	placeholder, err := os.CreateTemp(socketDir, "pyproc-test-*.sock")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	socketPath := placeholder.Name()
	_ = placeholder.Close()
	_ = os.Remove(socketPath)

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create test unix listener: %v", err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		_ = os.Remove(socketPath)
	})
	// Accept connections in background to avoid blocking dials
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return // listener closed
			}
			_ = conn.Close()
		}
	}()
	return listener, socketPath
}

func TestNewExternalWorker(t *testing.T) {
	worker := NewExternalWorker("/tmp/test.sock", 0)
	if worker.socketPath != "/tmp/test.sock" {
		t.Errorf("expected socketPath /tmp/test.sock, got %q", worker.socketPath)
	}
	if worker.dialTimeout != defaultDialTimeout {
		t.Errorf("expected default timeout %v, got %v", defaultDialTimeout, worker.dialTimeout)
	}
}

func TestNewExternalWorker_CustomTimeout(t *testing.T) {
	worker := NewExternalWorker("/tmp/test.sock", 10*time.Second)
	if worker.dialTimeout != 10*time.Second {
		t.Errorf("expected timeout 10s, got %v", worker.dialTimeout)
	}
}

func TestExternalWorker_GetSocketPath(t *testing.T) {
	worker := NewExternalWorker("/tmp/myworker.sock", 0)
	if got := worker.GetSocketPath(); got != "/tmp/myworker.sock" {
		t.Errorf("expected /tmp/myworker.sock, got %q", got)
	}
}

func TestExternalWorker_Start_Success(t *testing.T) {
	_, socketPath := startTestUnixListener(t)

	worker := NewExternalWorker(socketPath, time.Second)
	err := worker.Start(context.Background())
	if err != nil {
		t.Fatalf("expected Start to succeed, got: %v", err)
	}
	if ExternalWorkerState(worker.state.Load()) != ExternalWorkerRunning {
		t.Error("expected state to be Running after Start")
	}
}

func TestExternalWorker_Start_Failure(t *testing.T) {
	socketPath := "/tmp/pyproc-nonexistent-test.sock"
	worker := NewExternalWorker(socketPath, 100*time.Millisecond)
	err := worker.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail for nonexistent socket")
	}
	if ExternalWorkerState(worker.state.Load()) != ExternalWorkerStopped {
		t.Error("expected state to remain Stopped after failed Start")
	}
}

func TestExternalWorker_Stop(t *testing.T) {
	_, socketPath := startTestUnixListener(t)

	worker := NewExternalWorker(socketPath, time.Second)
	_ = worker.Start(context.Background())

	err := worker.Stop()
	if err != nil {
		t.Fatalf("expected Stop to succeed, got: %v", err)
	}
	if ExternalWorkerState(worker.state.Load()) != ExternalWorkerStopped {
		t.Error("expected state to be Stopped after Stop")
	}
}

func TestExternalWorker_IsHealthy_Reachable(t *testing.T) {
	_, socketPath := startTestUnixListener(t)

	worker := NewExternalWorker(socketPath, time.Second)
	if !worker.IsHealthy(context.Background()) {
		t.Error("expected IsHealthy to return true for reachable socket")
	}
}

func TestExternalWorker_IsHealthy_Unreachable(t *testing.T) {
	socketPath := "/tmp/pyproc-gone-test.sock"
	worker := NewExternalWorker(socketPath, 100*time.Millisecond)
	if worker.IsHealthy(context.Background()) {
		t.Error("expected IsHealthy to return false for unreachable socket")
	}
}

func TestExternalWorker_IsHealthy_AfterListenerClose(t *testing.T) {
	listener, socketPath := startTestUnixListener(t)
	worker := NewExternalWorker(socketPath, 100*time.Millisecond)

	// Healthy while listener is up
	if !worker.IsHealthy(context.Background()) {
		t.Error("expected IsHealthy true while listener is up")
	}

	// Close listener and remove socket
	_ = listener.Close()
	_ = os.Remove(socketPath)

	// Unhealthy after listener is gone
	if worker.IsHealthy(context.Background()) {
		t.Error("expected IsHealthy false after listener closed")
	}
}

// Verify ExternalWorker satisfies workerHandle interface at compile time.
var _ workerHandle = (*ExternalWorker)(nil)

// --- New tests for ExternalWorkerOptions and retry logic ---

func TestExternalWorkerWithOptions_Defaults(t *testing.T) {
	worker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
		SocketPath: "/tmp/test.sock",
	})
	if worker.dialTimeout != defaultDialTimeout {
		t.Errorf("expected default connect timeout %v, got %v", defaultDialTimeout, worker.dialTimeout)
	}
	if worker.maxDialAttempts != defaultMaxDialAttempts {
		t.Errorf("expected default max retries %d, got %d", defaultMaxDialAttempts, worker.maxDialAttempts)
	}
	if worker.initialRetryDelay != defaultInitialRetryDelay {
		t.Errorf("expected default retry interval %v, got %v", defaultInitialRetryDelay, worker.initialRetryDelay)
	}
}

func TestExternalWorkerWithOptions_CustomValues(t *testing.T) {
	worker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
		SocketPath:     "/tmp/custom.sock",
		ConnectTimeout: 2 * time.Second,
		MaxRetries:     3,
		RetryInterval:  100 * time.Millisecond,
	})
	if worker.socketPath != "/tmp/custom.sock" {
		t.Errorf("expected socketPath /tmp/custom.sock, got %q", worker.socketPath)
	}
	if worker.dialTimeout != 2*time.Second {
		t.Errorf("expected connect timeout 2s, got %v", worker.dialTimeout)
	}
	if worker.maxDialAttempts != 3 {
		t.Errorf("expected max retries 3, got %d", worker.maxDialAttempts)
	}
	if worker.initialRetryDelay != 100*time.Millisecond {
		t.Errorf("expected retry interval 100ms, got %v", worker.initialRetryDelay)
	}
}

func TestNewExternalWorker_BackwardCompat(t *testing.T) {
	worker := NewExternalWorker("/tmp/compat.sock", 3*time.Second)
	if worker.maxDialAttempts != 1 {
		t.Errorf("expected maxRetries=1 for backward compat, got %d", worker.maxDialAttempts)
	}
	if worker.dialTimeout != 3*time.Second {
		t.Errorf("expected connectTimeout 3s, got %v", worker.dialTimeout)
	}
}

func TestExternalWorker_Start_RetrySuccess(t *testing.T) {
	placeholder, err := os.CreateTemp("/tmp", "pyproc-retry-*.sock")
	if err != nil {
		t.Fatal(err)
	}
	socketPath := placeholder.Name()
	_ = placeholder.Close()
	_ = os.Remove(socketPath)
	t.Cleanup(func() { _ = os.Remove(socketPath) })

	// Start listener after a short delay to simulate slow sidecar startup
	readyListener := make(chan net.Listener, 1)
	go func() {
		time.Sleep(300 * time.Millisecond)
		listener, listenErr := net.Listen("unix", socketPath)
		if listenErr != nil {
			return
		}
		readyListener <- listener
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		select {
		case listener := <-readyListener:
			_ = listener.Close()
		default:
		}
	})

	worker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
		SocketPath:     socketPath,
		ConnectTimeout: 100 * time.Millisecond,
		MaxRetries:     5,
		RetryInterval:  100 * time.Millisecond,
	})
	err = worker.Start(context.Background())
	if err != nil {
		t.Fatalf("expected Start with retry to succeed, got: %v", err)
	}
	if ExternalWorkerState(worker.state.Load()) != ExternalWorkerRunning {
		t.Error("expected Running state")
	}
}

func TestExternalWorker_Start_AllRetriesFail(t *testing.T) {
	worker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
		SocketPath:     "/tmp/pyproc-noexist-retry.sock",
		ConnectTimeout: 50 * time.Millisecond,
		MaxRetries:     3,
		RetryInterval:  50 * time.Millisecond,
	})
	err := worker.Start(context.Background())
	if err == nil {
		t.Fatal("expected Start to fail after all retries")
	}
}

func TestExternalWorker_Start_ContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	worker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
		SocketPath:     "/tmp/pyproc-cancel-retry.sock",
		ConnectTimeout: 50 * time.Millisecond,
		MaxRetries:     10,
		RetryInterval:  200 * time.Millisecond,
	})
	err := worker.Start(ctx)
	if err == nil {
		t.Fatal("expected Start to fail when context cancelled")
	}
}
