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

func workerConfig(t *testing.T, codec string) pyproc.WorkerConfig {
	t.Helper()
	// Keep the full path below Darwin's 104-byte sockaddr_un limit even
	// when TMPDIR and the test name are long. MkdirTemp creates a private directory.
	dir, err := os.MkdirTemp("/tmp", "pp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove socket directory: %v", err)
		}
	})
	return pyproc.WorkerConfig{
		PythonExec:   "python3",
		WorkerScript: "../worker/python/tests/contract_worker.py",
		SocketPath:   filepath.Join(dir, "worker.sock"),
		StartTimeout: 10 * time.Second,
		Env:          map[string]string{"PYPROC_CODEC_TYPE": codec},
	}
}

func startPool(t *testing.T, workers int) *pyproc.Pool {
	t.Helper()
	pool, err := pyproc.NewPool(pyproc.PoolOptions{
		Config:       pyproc.PoolConfig{Workers: workers},
		WorkerConfig: workerConfig(t, "auto"),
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
	if h := pool.Health(); h.HealthyWorkers != workers || h.TotalWorkers != workers {
		t.Fatalf("expected %d healthy workers, got %+v", workers, h)
	}
	return pool
}

// TestPoolCalls checks typed and untyped calls against one Python process.
func TestPoolCalls(t *testing.T) {
	pool := startPool(t, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	type payload struct {
		Text   string             `json:"text"`
		Values map[string][]int64 `json:"values"`
	}
	want := payload{
		Text:   "こんにちは 🌍\n",
		Values: map[string][]int64{"integers": {-1, 0, 1<<53 + 1}, "empty": {}, "null": nil},
	}
	got, err := pyproc.CallTyped[payload, payload](ctx, pool, "echo", want)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("echo returned %#v, %v, want %#v", got, err, want)
	}

	var result int
	err = pool.Call(ctx, "missing_method", 1, &result)
	if err == nil || !strings.Contains(err.Error(), "missing_method") {
		t.Fatalf("expected unknown method error, got %v", err)
	}
	err = pool.Call(ctx, "square", -1, &result)
	if err == nil || !strings.Contains(err.Error(), "negative operand") {
		t.Fatalf("expected Python exception, got %v", err)
	}

	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	_, err = pyproc.CallTyped[int, int](short, pool, "delayed", 999)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	// The same worker must serve a fresh call without returning the late reply.
	if err := pool.Call(ctx, "square", 7, &result); err != nil || result != 49 {
		t.Fatalf("call after deadline returned %d, %v, want 49", result, err)
	}
}

// TestConcurrentCalls verifies that results and exceptions retain input order.
func TestConcurrentCalls(t *testing.T) {
	pool := startPool(t, 2)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	client := pyproc.NewTypedWorkerClient[int, int](pool, "square")
	inputs := []int{19, 5, 1, -1, 4, 12, 7, 6, 10, 8, 13, 11}
	results, errs := client.BatchCall(ctx, inputs)
	if len(results) != len(inputs) || len(errs) != len(inputs) {
		t.Fatalf("%d inputs returned %d results and %d errors", len(inputs), len(results), len(errs))
	}
	for i, input := range inputs {
		if input < 0 {
			if errs[i] == nil || !strings.Contains(errs[i].Error(), "negative operand") {
				t.Errorf("index %d expected Python exception, got %v", i, errs[i])
			}
		} else if errs[i] != nil || results[i] != input*input {
			t.Errorf("index %d returned %d, %v, want %d", i, results[i], errs[i], input*input)
		}
	}
}
