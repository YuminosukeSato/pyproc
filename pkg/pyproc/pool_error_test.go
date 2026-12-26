package pyproc

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNewPool_ZeroWorkers(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers: 0,
		},
	}

	_, err := NewPool(poolOptions, nil)
	if err == nil {
		t.Error("expected error for zero workers")
	}
}

func TestNewPool_NegativeWorkers(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers: -1,
		},
	}

	_, err := NewPool(poolOptions, nil)
	if err == nil {
		t.Error("expected error for negative workers")
	}
}

func TestPoolCall_AfterShutdown(t *testing.T) {
	requireUnixSocket(t)
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:     1,
			MaxInFlight: 5,
		},
		WorkerConfig: WorkerConfig{
			SocketPath:   "/tmp/test-pool-shutdown-call.sock",
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}

	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start failed: %v", err)
	}

	_ = pool.Shutdown(ctx)

	predictInput := map[string]int{"value": 42}
	var predictOutput map[string]int
	err = pool.Call(ctx, "predict", predictInput, &predictOutput)
	if err == nil {
		t.Error("expected error when calling after shutdown")
	}
}

func TestPoolCall_ContextCanceled(t *testing.T) {
	requireUnixSocket(t)
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:     1,
			MaxInFlight: 1,
		},
		WorkerConfig: WorkerConfig{
			SocketPath:   "/tmp/test-pool-cancel.sock",
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}
	defer func() { _ = pool.Shutdown(context.Background()) }()

	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start failed: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	predictInput := map[string]int{"value": 42}
	var predictOutput map[string]int
	err = pool.Call(canceledCtx, "predict", predictInput, &predictOutput)
	if err == nil {
		t.Error("expected error with canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Logf("got error: %v (may be acceptable)", err)
	}
}

func TestPoolShutdown_Double(t *testing.T) {
	requireUnixSocket(t)
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:     1,
			MaxInFlight: 5,
		},
		WorkerConfig: WorkerConfig{
			SocketPath:   "/tmp/test-pool-double-shutdown.sock",
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}

	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool.Start failed: %v", err)
	}

	firstShutdownErr := pool.Shutdown(ctx)
	secondShutdownErr := pool.Shutdown(ctx)

	if firstShutdownErr != nil {
		t.Errorf("first shutdown should succeed: %v", firstShutdownErr)
	}
	if secondShutdownErr != nil {
		t.Errorf("second shutdown should succeed (no-op): %v", secondShutdownErr)
	}
}

func TestPool_DefaultMaxInFlight(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:     1,
			MaxInFlight: 0,
		},
		WorkerConfig: WorkerConfig{
			SocketPath: "/tmp/test.sock",
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}

	if pool.opts.Config.MaxInFlight != 10 {
		t.Errorf("expected default MaxInFlight 10, got %d", pool.opts.Config.MaxInFlight)
	}
}

func TestPool_DefaultMaxInFlightPerWorker(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:              1,
			MaxInFlight:          1,
			MaxInFlightPerWorker: 0,
		},
		WorkerConfig: WorkerConfig{
			SocketPath: "/tmp/test.sock",
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}

	if pool.opts.Config.MaxInFlightPerWorker != 1 {
		t.Errorf("expected default MaxInFlightPerWorker 1, got %d", pool.opts.Config.MaxInFlightPerWorker)
	}
}

func TestPool_DefaultHealthInterval(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:        1,
			HealthInterval: 0,
		},
		WorkerConfig: WorkerConfig{
			SocketPath: "/tmp/test.sock",
		},
	}

	pool, err := NewPool(poolOptions, nil)
	if err != nil {
		t.Fatalf("NewPool failed: %v", err)
	}

	expectedInterval := 30 * time.Second
	if pool.opts.Config.HealthInterval != expectedInterval {
		t.Errorf("expected default HealthInterval %v, got %v", expectedInterval, pool.opts.Config.HealthInterval)
	}
}
