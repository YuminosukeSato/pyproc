package pyproc

import (
	"fmt"
	"io"
	"net/http"
)

// MetricsHandler returns an http.Handler that serves Prometheus text exposition
// format metrics from the given PoolWithMetrics.
// No external dependencies; hand-written text format.
func MetricsHandler(pool *PoolWithMetrics) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		snapshot := pool.GetMetrics()
		poolHealth := pool.Health()

		writer.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

		writeMetrics(writer, snapshot, poolHealth)
	})
}

func writeMetrics(writer io.Writer, snapshot MetricsSnapshot, poolHealth HealthStatus) {
	// Request counters
	fmt.Fprintf(writer, "# HELP pyproc_requests_total Total number of requests.\n")                   //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_requests_total counter\n")                                     //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_requests_total{status=\"success\"} %d\n", snapshot.RequestsSucceeded) //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_requests_total{status=\"failed\"} %d\n", snapshot.RequestsFailed)     //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_requests_total{status=\"timeout\"} %d\n", snapshot.RequestsTimeout)   //nolint:errcheck

	// Latency percentiles
	fmt.Fprintf(writer, "# HELP pyproc_request_duration_seconds Request latency percentiles in seconds.\n")       //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_request_duration_seconds gauge\n")                                         //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_request_duration_seconds{quantile=\"0.5\"} %f\n", snapshot.LatencyP50.Seconds())  //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_request_duration_seconds{quantile=\"0.95\"} %f\n", snapshot.LatencyP95.Seconds()) //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_request_duration_seconds{quantile=\"0.99\"} %f\n", snapshot.LatencyP99.Seconds()) //nolint:errcheck

	// Worker gauges
	fmt.Fprintf(writer, "# HELP pyproc_workers_total Total number of workers.\n") //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_workers_total gauge\n")                    //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_workers_total %d\n", poolHealth.TotalWorkers)     //nolint:errcheck

	fmt.Fprintf(writer, "# HELP pyproc_workers_healthy Number of healthy workers.\n") //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_workers_healthy gauge\n")                      //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_workers_healthy %d\n", poolHealth.HealthyWorkers)     //nolint:errcheck

	// Inflight
	fmt.Fprintf(writer, "# HELP pyproc_inflight_requests Number of in-flight requests.\n") //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_inflight_requests gauge\n")                         //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_inflight_requests %d\n", snapshot.QueueDepth)              //nolint:errcheck

	// Worker restarts
	fmt.Fprintf(writer, "# HELP pyproc_worker_restarts_total Total worker restarts.\n") //nolint:errcheck
	fmt.Fprintf(writer, "# TYPE pyproc_worker_restarts_total counter\n")                //nolint:errcheck
	fmt.Fprintf(writer, "pyproc_worker_restarts_total %d\n", snapshot.WorkerRestarts)   //nolint:errcheck
}
