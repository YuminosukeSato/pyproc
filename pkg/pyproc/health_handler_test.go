package pyproc

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLivenessHandler_AlwaysReturns200(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}

	handler := LivenessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	var healthResponse map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &healthResponse); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if healthResponse["status"] != "ok" {
		t.Errorf("expected status=ok, got %q", healthResponse["status"])
	}
}

func TestLivenessHandler_ContentType(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}

	handler := LivenessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	contentType := recorder.Header().Get("Content-Type")
	if contentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", contentType)
	}
}

func TestLivenessHandler_ShutdownPool(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}
	pool.hasShutdownStarted.Store(true)

	handler := LivenessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	// Liveness should always return 200, even when shutting down
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 even during shutdown, got %d", recorder.Code)
	}
}

func TestReadinessHandler_HealthyWorkers(t *testing.T) {
	pool := &Pool{
		workers: make([]*poolWorker, 2),
	}
	pool.healthMu.Lock()
	pool.healthStatus = HealthStatus{
		TotalWorkers:   2,
		HealthyWorkers: 2,
	}
	pool.healthMu.Unlock()

	handler := ReadinessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", recorder.Code)
	}

	var healthResponse map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &healthResponse); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if healthResponse["status"] != "ready" {
		t.Errorf("expected status=ready, got %v", healthResponse["status"])
	}
}

func TestReadinessHandler_NoHealthyWorkers(t *testing.T) {
	pool := &Pool{
		workers: make([]*poolWorker, 2),
	}
	pool.healthMu.Lock()
	pool.healthStatus = HealthStatus{
		TotalWorkers:   2,
		HealthyWorkers: 0,
	}
	pool.healthMu.Unlock()

	handler := ReadinessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d", recorder.Code)
	}

	var healthResponse map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &healthResponse); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if healthResponse["status"] != "not_ready" {
		t.Errorf("expected status=not_ready, got %v", healthResponse["status"])
	}
}

func TestReadinessHandler_ShutdownPool(t *testing.T) {
	pool := &Pool{
		workers: make([]*poolWorker, 2),
	}
	pool.healthMu.Lock()
	pool.healthStatus = HealthStatus{
		TotalWorkers:   2,
		HealthyWorkers: 2,
	}
	pool.healthMu.Unlock()
	pool.hasShutdownStarted.Store(true)

	handler := ReadinessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503 during shutdown, got %d", recorder.Code)
	}
}

func TestStartupHandler_NotStarted(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}

	handler := StartupHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/startupz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503 before start, got %d", recorder.Code)
	}

	var healthResponse map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &healthResponse); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if healthResponse["status"] != "not_started" {
		t.Errorf("expected status=not_started, got %q", healthResponse["status"])
	}
}

func TestStartupHandler_Started(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}
	pool.hasStarted.Store(true)

	handler := StartupHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/startupz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 after start, got %d", recorder.Code)
	}

	var healthResponse map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &healthResponse); err != nil {
		t.Fatalf("failed to unmarshal response: %v", err)
	}
	if healthResponse["status"] != "started" {
		t.Errorf("expected status=started, got %q", healthResponse["status"])
	}
}

func TestReadinessHandler_ContentType(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}

	handler := ReadinessHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	contentType := recorder.Header().Get("Content-Type")
	if contentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", contentType)
	}
}

func TestStartupHandler_ContentType(t *testing.T) {
	pool := &Pool{workers: make([]*poolWorker, 0)}

	handler := StartupHandler(pool)
	request := httptest.NewRequest(http.MethodGet, "/startupz", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	contentType := recorder.Header().Get("Content-Type")
	if contentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got %q", contentType)
	}
}
