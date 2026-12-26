package pyproc

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// startExternalPoolListener creates a temporary Unix socket listener for external pool tests.
func startExternalPoolListener(t *testing.T) (net.Listener, string) {
	t.Helper()
	socketDir := filepath.Join(os.TempDir(), "pyproc")
	if err := os.MkdirAll(socketDir, 0755); err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	placeholder, err := os.CreateTemp(socketDir, "pyproc-ext-pool-*.sock")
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
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener, socketPath
}

func TestNewPool_ExternalMode(t *testing.T) {
	_, firstSocketPath := startExternalPoolListener(t)
	_, secondSocketPath := startExternalPoolListener(t)

	pool, err := NewPool(PoolOptions{
		ExternalMode:        true,
		ExternalSocketPaths: []string{firstSocketPath, secondSocketPath},
	}, nil)
	if err != nil {
		t.Fatalf("NewPool with ExternalMode failed: %v", err)
	}
	if len(pool.workers) != 2 {
		t.Errorf("expected 2 workers, got %d", len(pool.workers))
	}

	// Verify workers are ExternalWorker instances
	for workerIndex, pooledWorker := range pool.workers {
		externalWorker, ok := pooledWorker.handle.(*ExternalWorker)
		if !ok {
			t.Fatalf("worker %d is not ExternalWorker", workerIndex)
		}
		if externalWorker.GetSocketPath() != pool.opts.ExternalSocketPaths[workerIndex] {
			t.Errorf("worker %d socket mismatch: got %q", workerIndex, externalWorker.GetSocketPath())
		}
	}
}

func TestNewPool_ExternalMode_EmptyPaths(t *testing.T) {
	_, err := NewPool(PoolOptions{
		ExternalMode:        true,
		ExternalSocketPaths: []string{},
	}, nil)
	if err == nil {
		t.Fatal("expected error for empty ExternalSocketPaths")
	}
}

func TestNewPool_ExternalMode_NilPaths(t *testing.T) {
	_, err := NewPool(PoolOptions{
		ExternalMode: true,
	}, nil)
	if err == nil {
		t.Fatal("expected error for nil ExternalSocketPaths")
	}
}

func TestNewPool_ExternalMode_DefaultMaxInFlight(t *testing.T) {
	_, socketPath := startExternalPoolListener(t)

	pool, err := NewPool(PoolOptions{
		ExternalMode:        true,
		ExternalSocketPaths: []string{socketPath},
	}, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}
	if pool.opts.Config.MaxInFlight != 10 {
		t.Errorf("expected default MaxInFlight=10, got %d", pool.opts.Config.MaxInFlight)
	}
}

func TestNewPool_ExternalMode_DefaultHealthInterval(t *testing.T) {
	_, socketPath := startExternalPoolListener(t)

	pool, err := NewPool(PoolOptions{
		ExternalMode:        true,
		ExternalSocketPaths: []string{socketPath},
	}, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}
	if pool.opts.Config.HealthInterval != 30*time.Second {
		t.Errorf("expected default HealthInterval=30s, got %v", pool.opts.Config.HealthInterval)
	}
}

func TestNewPool_ExternalMode_WorkersCountMatchesPaths(t *testing.T) {
	_, firstSocketPath := startExternalPoolListener(t)
	_, secondSocketPath := startExternalPoolListener(t)
	_, thirdSocketPath := startExternalPoolListener(t)

	pool, err := NewPool(PoolOptions{
		ExternalMode:        true,
		ExternalSocketPaths: []string{firstSocketPath, secondSocketPath, thirdSocketPath},
	}, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}
	if pool.opts.Config.Workers != 3 {
		t.Errorf("expected Workers=3, got %d", pool.opts.Config.Workers)
	}
}

func TestNewPool_NonExternalMode_Unchanged(t *testing.T) {
	// Verify that the normal path still requires Workers > 0
	_, err := NewPool(PoolOptions{
		Config: PoolConfig{Workers: 0},
	}, nil)
	if err == nil {
		t.Fatal("expected error for Workers=0 in normal mode")
	}
}
