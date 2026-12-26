package pyproc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func newShortSocketPath(t *testing.T, socketName string) string {
	t.Helper()
	socketDir := filepath.Join("/tmp", "pyproc")
	if err := os.MkdirAll(socketDir, 0o755); err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	return filepath.Join(socketDir, socketName)
}

func newTypedCallTestPool(t *testing.T, socketName string) *Pool {
	t.Helper()
	requireUnixSocket(t)

	poolOptions := PoolOptions{
		Config: PoolConfig{Workers: 1, MaxInFlight: 2},
		WorkerConfig: WorkerConfig{
			SocketPath:   newShortSocketPath(t, socketName),
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		},
	}

	logger := NewLogger(LoggingConfig{Level: "error"})
	pool, err := NewPool(poolOptions, logger)
	if err != nil {
		t.Fatalf("failed to create pool: %v", err)
	}
	return pool
}

func TestCallTypedErrorOnUnstartedPool(t *testing.T) {
	pool := newTypedCallTestPool(t, "typed-no-start")
	predictInput := PredictRequest{Value: 1}
	_, err := CallTyped[PredictRequest, PredictResponse](context.Background(), pool, "predict", predictInput)
	if err == nil {
		t.Fatal("expected error from CallTyped on unstarted pool")
	}
}

func TestCallTypedWithTransportErrorOnUnstartedPool(t *testing.T) {
	requireUnixSocket(t)

	poolOptions := PoolOptions{
		Config: PoolConfig{Workers: 1, MaxInFlight: 1},
		WorkerConfig: WorkerConfig{
			SocketPath:   newShortSocketPath(t, "typed-transport-no-start"),
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
		},
	}
	logger := NewLogger(LoggingConfig{Level: "error"})
	pool, err := NewPoolWithTransport(poolOptions, logger)
	if err != nil {
		t.Fatalf("failed to create pool with transport: %v", err)
	}
	// Avoid nil transport pool panic by providing an empty pool.
	pool.transportPool = &TransportPool{logger: logger}

	_, err = CallTypedWithTransport[PredictRequest, PredictResponse](context.Background(), pool, "predict", PredictRequest{Value: 1})
	if err == nil {
		t.Fatal("expected error from CallTypedWithTransport on unstarted pool")
	}
}

func TestTypedPoolLifecycleAndHealth(t *testing.T) {
	pool := newTypedCallTestPool(t, "typed-pool-lifecycle")
	typedPool := NewTypedPool[PredictRequest, PredictResponse](pool)

	ctx := context.Background()
	if err := typedPool.Start(ctx); err != nil {
		t.Fatalf("typed pool start failed: %v", err)
	}
	t.Cleanup(func() { _ = typedPool.Shutdown(ctx) })

	health := typedPool.Health()
	if health.TotalWorkers == 0 {
		t.Fatal("expected total workers to be > 0")
	}

	predictOutput, err := typedPool.Call(ctx, "predict", PredictRequest{Value: 2})
	if err != nil {
		t.Fatalf("typed pool call failed: %v", err)
	}
	if predictOutput.Result != 4 {
		t.Fatalf("unexpected result: %v", predictOutput.Result)
	}
}

func TestTypedWorkerClientBatchCallEmpty(t *testing.T) {
	predictClient := NewTypedWorkerClient[PredictRequest, PredictResponse](nil, "predict")
	batchResults, callErrors := predictClient.BatchCall(context.Background(), nil)
	if len(batchResults) != 0 || len(callErrors) != 0 {
		t.Fatalf("expected empty results, got %d results and %d errors", len(batchResults), len(callErrors))
	}
}

func TestTypedWorkerClientBatchCallSuccess(t *testing.T) {
	pool := newTypedCallTestPool(t, "typed-batch-success")
	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("pool start failed: %v", err)
	}
	t.Cleanup(func() { _ = pool.Shutdown(ctx) })

	predictClient := NewTypedWorkerClient[PredictRequest, PredictResponse](pool, "predict")
	batchInputs := []PredictRequest{{Value: 1}}
	batchResults, callErrors := predictClient.BatchCall(ctx, batchInputs)

	if len(batchResults) != len(batchInputs) || len(callErrors) != len(batchInputs) {
		t.Fatalf("unexpected batch sizes: results=%d errors=%d", len(batchResults), len(callErrors))
	}
	for inputIndex := range batchInputs {
		if callErrors[inputIndex] != nil {
			t.Fatalf("unexpected error at index %d: %v", inputIndex, callErrors[inputIndex])
		}
	}
	if batchResults[0].Result != 2 {
		t.Fatalf("unexpected results: %+v", batchResults)
	}
}

func TestTimeoutErrorIsWrapped(t *testing.T) {
	err := newTimeoutError(TimeoutKindTransport, time.Second, context.DeadlineExceeded)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("expected TimeoutError to unwrap to context.DeadlineExceeded")
	}
}
