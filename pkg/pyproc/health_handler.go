package pyproc

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// LivenessHandler returns an http.Handler for Kubernetes liveness probes.
// It always returns HTTP 200 with {"status":"ok"} as long as the process is alive.
func LivenessHandler(_ *Pool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"status":"ok"}`) //nolint:errcheck
	})
}

// ReadinessHandler returns an http.Handler for Kubernetes readiness probes.
// It returns HTTP 200 when at least one worker is healthy and the pool is not
// shutting down; otherwise it returns HTTP 503.
func ReadinessHandler(pool *Pool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		poolHealth := pool.Health()
		if poolHealth.HealthyWorkers > 0 && !pool.hasShutdownStarted.Load() {
			w.WriteHeader(http.StatusOK)
			readinessResponse, _ := json.Marshal(map[string]interface{}{
				"status":          "ready",
				"healthy_workers": poolHealth.HealthyWorkers,
				"total_workers":   poolHealth.TotalWorkers,
			})
			w.Write(readinessResponse) //nolint:errcheck
			return
		}

		w.WriteHeader(http.StatusServiceUnavailable)
		readinessResponse, _ := json.Marshal(map[string]interface{}{
			"status":          "not_ready",
			"healthy_workers": poolHealth.HealthyWorkers,
			"total_workers":   poolHealth.TotalWorkers,
		})
		w.Write(readinessResponse) //nolint:errcheck
	})
}

// StartupHandler returns an http.Handler for Kubernetes startup probes.
// It returns HTTP 200 once the pool has completed its Start() sequence;
// otherwise it returns HTTP 503.
func StartupHandler(pool *Pool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		if pool.hasStarted.Load() {
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, `{"status":"started"}`) //nolint:errcheck
			return
		}

		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintf(w, `{"status":"not_started"}`) //nolint:errcheck
	})
}
