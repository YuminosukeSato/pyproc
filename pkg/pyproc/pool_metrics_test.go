package pyproc

import (
	"context"
	"testing"
	"time"
)

func TestPoolMetricsLatency(t *testing.T) {
	metrics := NewPoolMetrics()
	metrics.RecordLatency(10 * time.Millisecond)
	metrics.RecordLatency(20 * time.Millisecond)
	metrics.RecordLatency(30 * time.Millisecond)

	p50 := metrics.GetLatencyPercentile(50)
	if p50 <= 0 {
		t.Fatalf("expected latency percentile > 0, got %v", p50)
	}
}

func TestMetricsSnapshot(t *testing.T) {
	metrics := NewPoolMetrics()
	metrics.ConnectionsCreated.Store(2)
	metrics.ConnectionsDestroyed.Store(1)
	metrics.ConnectionsActive.Store(1)
	metrics.ConnectionsIdle.Store(1)
	metrics.RequestsTotal.Store(3)
	metrics.RequestsSucceeded.Store(2)
	metrics.RequestsFailed.Store(1)
	metrics.RequestsTimeout.Store(0)
	metrics.WorkerRestarts.Store(1)
	metrics.WorkerFailures.Store(0)
	metrics.RecordLatency(5 * time.Millisecond)
	metrics.PoolUtilization.Store(75)
	metrics.QueueDepth.Store(2)

	snapshot := metrics.GetMetricsSnapshot()
	if snapshot.ConnectionsCreated != 2 || snapshot.RequestsTotal != 3 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	if snapshot.PoolUtilization != 0.75 {
		t.Fatalf("expected utilization 0.75, got %f", snapshot.PoolUtilization)
	}
}

func TestPoolWithMetricsReset(t *testing.T) {
	metricsPool := &PoolWithMetrics{Pool: &Pool{}, metrics: NewPoolMetrics()}
	metricsPool.metrics.RequestsTotal.Store(5)
	metricsPool.ResetMetrics()
	if metricsPool.metrics.RequestsTotal.Load() != 0 {
		t.Fatalf("metrics were not reset")
	}
	snapshot := metricsPool.GetMetrics()
	if snapshot.Timestamp.IsZero() {
		t.Fatalf("timestamp should be set in snapshot")
	}
}

func TestNewPoolWithMetrics_InvalidConfig(t *testing.T) {
	poolOptions := PoolOptions{
		Config: PoolConfig{Workers: 0},
	}
	_, err := NewPoolWithMetrics(poolOptions, nil)
	if err == nil {
		t.Error("expected error for zero workers")
	}
}

func TestNewPoolWithMetrics_Valid(t *testing.T) {
	poolOptions := PoolOptions{
		Config:       PoolConfig{Workers: 1},
		WorkerConfig: WorkerConfig{SocketPath: "/tmp/test.sock"},
	}
	metricsPool, err := NewPoolWithMetrics(poolOptions, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if metricsPool.Pool == nil || metricsPool.metrics == nil {
		t.Error("pool or metrics is nil")
	}
}

func TestPoolWithMetrics_Call(t *testing.T) {
	requireUnixSocket(t)

	poolOptions := PoolOptions{
		Config: PoolConfig{Workers: 1, MaxInFlight: 5},
		WorkerConfig: WorkerConfig{
			SocketPath:   "/tmp/test-pool-metrics-call.sock",
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
		},
	}

	metricsPool, err := NewPoolWithMetrics(poolOptions, nil)
	if err != nil {
		t.Fatalf("failed to create pool: %v", err)
	}

	ctx := context.Background()
	if err := metricsPool.Start(ctx); err != nil {
		t.Fatalf("failed to start pool: %v", err)
	}
	defer func() { _ = metricsPool.Shutdown(ctx) }()

	time.Sleep(100 * time.Millisecond)

	var predictOutput map[string]interface{}
	err = metricsPool.Call(ctx, "predict", map[string]interface{}{"value": 10}, &predictOutput)
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	snapshot := metricsPool.GetMetrics()
	if snapshot.RequestsTotal != 1 {
		t.Errorf("expected 1 total request, got %d", snapshot.RequestsTotal)
	}
	if snapshot.RequestsSucceeded != 1 {
		t.Errorf("expected 1 succeeded request, got %d", snapshot.RequestsSucceeded)
	}
}
