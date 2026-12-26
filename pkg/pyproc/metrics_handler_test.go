package pyproc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMetricsHandler(t *testing.T) {
	instrumentedPool := &PoolWithMetrics{
		Pool:    &Pool{workers: make([]*poolWorker, 2)},
		metrics: NewPoolMetrics(),
	}
	// Populate some metrics
	instrumentedPool.metrics.RequestsTotal.Store(10)
	instrumentedPool.metrics.RequestsSucceeded.Store(8)
	instrumentedPool.metrics.RequestsFailed.Store(1)
	instrumentedPool.metrics.RequestsTimeout.Store(1)
	instrumentedPool.metrics.WorkerRestarts.Store(2)
	instrumentedPool.metrics.QueueDepth.Store(3)
	instrumentedPool.metrics.RecordLatency(50 * time.Millisecond)
	instrumentedPool.metrics.RecordLatency(100 * time.Millisecond)
	instrumentedPool.metrics.RecordLatency(200 * time.Millisecond)

	handler := MetricsHandler(instrumentedPool)
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	contentType := recorder.Header().Get("Content-Type")
	if contentType != "text/plain; version=0.0.4; charset=utf-8" {
		t.Fatalf("unexpected Content-Type: %s", contentType)
	}

	metricsText := recorder.Body.String()

	// Check required metrics are present
	requiredMetrics := []string{
		"pyproc_requests_total",
		"pyproc_request_duration_seconds",
		"pyproc_workers_total",
		"pyproc_workers_healthy",
		"pyproc_inflight_requests",
		"pyproc_worker_restarts_total",
	}
	for _, metric := range requiredMetrics {
		if !strings.Contains(metricsText, metric) {
			t.Errorf("missing metric: %s", metric)
		}
	}

	// Check specific values
	if !strings.Contains(metricsText, `pyproc_requests_total{status="success"} 8`) {
		t.Error("expected success count 8")
	}
	if !strings.Contains(metricsText, `pyproc_requests_total{status="failed"} 1`) {
		t.Error("expected failed count 1")
	}
	if !strings.Contains(metricsText, "pyproc_inflight_requests 3") {
		t.Error("expected inflight 3")
	}
	if !strings.Contains(metricsText, "pyproc_worker_restarts_total 2") {
		t.Error("expected restarts 2")
	}
}

func TestMetricsHandlerEmpty(t *testing.T) {
	instrumentedPool := &PoolWithMetrics{
		Pool:    &Pool{workers: make([]*poolWorker, 0)},
		metrics: NewPoolMetrics(),
	}

	handler := MetricsHandler(instrumentedPool)
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}
}

func TestGetLatencyPercentileSorted(t *testing.T) {
	metrics := NewPoolMetrics()
	// Insert in reverse order to verify sorting
	metrics.RecordLatency(300 * time.Millisecond)
	metrics.RecordLatency(100 * time.Millisecond)
	metrics.RecordLatency(200 * time.Millisecond)

	p50 := metrics.GetLatencyPercentile(50)
	// With 3 items sorted [100ms, 200ms, 300ms], index = (3-1)*50/100 = 1 → 200ms
	if p50 != 200*time.Millisecond {
		t.Fatalf("expected p50=200ms after sort, got %v", p50)
	}

	p0 := metrics.GetLatencyPercentile(0)
	if p0 != 100*time.Millisecond {
		t.Fatalf("expected p0=100ms, got %v", p0)
	}

	p100 := metrics.GetLatencyPercentile(100)
	if p100 != 300*time.Millisecond {
		t.Fatalf("expected p100=300ms, got %v", p100)
	}
}
