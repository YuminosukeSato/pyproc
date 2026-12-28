package integration_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

func contractWorkerConfig(t *testing.T, codecType string) pyproc.WorkerConfig {
	t.Helper()
	// Keep the full path below Darwin's 104-byte sockaddr_un limit even
	// when TMPDIR and the test name are long. MkdirTemp creates a private directory.
	socketDir, err := os.MkdirTemp("/tmp", "pp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(socketDir); err != nil {
			t.Errorf("remove socket directory: %v", err)
		}
	})
	return pyproc.WorkerConfig{
		PythonExec:   "python3",
		WorkerScript: "../worker/python/tests/contract_worker.py",
		SocketPath:   filepath.Join(socketDir, "worker.sock"),
		StartTimeout: 10 * time.Second,
		Env:          map[string]string{"PYPROC_CODEC_TYPE": codecType},
	}
}

func startContractPool(t *testing.T, workerCount int) *pyproc.Pool {
	t.Helper()
	pool, err := pyproc.NewPool(pyproc.PoolOptions{
		Config:       pyproc.PoolConfig{Workers: workerCount},
		WorkerConfig: contractWorkerConfig(t, "auto"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Start binds the child processes to this context until Shutdown.
	if err := pool.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if health := pool.Health(); health.HealthyWorkers != workerCount || health.TotalWorkers != workerCount {
		t.Fatalf("expected %d healthy workers, got %+v", workerCount, health)
	}
	return pool
}

// TestPoolCalls checks typed and untyped calls against one Python process.
func TestPoolCalls(t *testing.T) {
	pool := startContractPool(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	type payload struct {
		Text   string             `json:"text"`
		Values map[string][]int64 `json:"values"`
	}
	echoRequest := payload{
		Text:   "こんにちは 🌍\n",
		Values: map[string][]int64{"integers": {-1, 0, 1<<53 + 1}, "empty": {}, "null": nil},
	}
	echoResponse, err := pyproc.CallTyped[payload, payload](ctx, pool, "echo", echoRequest)
	if err != nil || !reflect.DeepEqual(echoResponse, echoRequest) {
		t.Fatalf("echo returned %#v, %v, want %#v", echoResponse, err, echoRequest)
	}

	var integerReply int
	err = pool.Call(ctx, "missing_method", 1, &integerReply)
	if err == nil || !strings.Contains(err.Error(), "missing_method") {
		t.Fatalf("expected unknown method error, got %v", err)
	}
	err = pool.Call(ctx, "square", -1, &integerReply)
	if err == nil || !strings.Contains(err.Error(), "negative operand") {
		t.Fatalf("expected Python exception, got %v", err)
	}

	delayedCallCtx, cancelDelayedCall := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancelDelayedCall()
	_, err = pyproc.CallTyped[int, int](delayedCallCtx, pool, "delayed", 999)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	// The same worker must serve a fresh call without returning the late reply.
	if err := pool.Call(ctx, "square", 7, &integerReply); err != nil || integerReply != 49 {
		t.Fatalf("call after deadline returned %d, %v, want 49", integerReply, err)
	}
}

// TestConcurrentCalls verifies that results and exceptions retain input order.
func TestConcurrentCalls(t *testing.T) {
	pool := startContractPool(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	squareClient := pyproc.NewTypedWorkerClient[int, int](pool, "square")
	operands := []int{19, 5, 1, -1, 4, 12, 7, 6, 10, 8, 13, 11}
	squares, callErrors := squareClient.BatchCall(ctx, operands)
	if len(squares) != len(operands) || len(callErrors) != len(operands) {
		t.Fatalf("%d inputs returned %d results and %d errors", len(operands), len(squares), len(callErrors))
	}
	for i, operand := range operands {
		if operand < 0 {
			if callErrors[i] == nil || !strings.Contains(callErrors[i].Error(), "negative operand") {
				t.Errorf("index %d expected Python exception, got %v", i, callErrors[i])
			}
		} else if callErrors[i] != nil || squares[i] != operand*operand {
			t.Errorf("index %d returned %d, %v, want %d", i, squares[i], callErrors[i], operand*operand)
		}
	}
}
