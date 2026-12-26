// Command recovery exercises application-managed replacement of a failed pool.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

//go:embed worker.py
var workerScript []byte

const workerCount = 2

type observation struct {
	ElapsedUS int64 `json:"elapsed_us"`
	Healthy   int   `json:"healthy_workers"`
	Readiness int   `json:"readiness_http"`
}

type cleanup struct {
	Reaped       int      `json:"reaped_workers"`
	StaleSockets []string `json:"stale_sockets"`
}

type report struct {
	InitialCleanup     cleanup       `json:"initial_cleanup"`
	ReplacementCleanup cleanup       `json:"replacement_cleanup"`
	Observations       []observation `json:"observations"`
	Failed             int           `json:"failed_workers"`
	Initial            []int         `json:"initial_pids"`
	MaxFaultCallUS     int64         `json:"max_fault_call_us"`
	DetectedUS         int64         `json:"detected_us"`
	Healthy            int           `json:"healthy_after_failure"`
	Readiness          int           `json:"readiness_http"`
	ProbeUS            int64         `json:"probe_us"`
	ProbeOutcome       string        `json:"probe_outcome"`
	RebuildStartedUS   int64         `json:"rebuild_started_us"`
	Replacement        []int         `json:"replacement_pids"`
	WarmedUS           int64         `json:"warmed_us"`
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	for _, workersToFail := range []int{1, workerCount} {
		drillReport, err := drill(ctx, workersToFail)
		if err != nil {
			log.Fatalf("drill with %d failed workers: %v", workersToFail, err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(drillReport); err != nil {
			log.Fatalf("write results: %v", err)
		}
	}
}

func drill(ctx context.Context, workersToFail int) (drillReport report, err error) {
	drillDir, err := os.MkdirTemp("", "recovery-")
	if err != nil {
		return drillReport, fmt.Errorf("create private directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(drillDir)) }()
	if err := os.WriteFile(filepath.Join(drillDir, "worker.py"), workerScript, 0o600); err != nil {
		return drillReport, fmt.Errorf("write fixture: %w", err)
	}

	// Start needs a process lifetime context, separate from individual calls.
	poolCtx, cancelPools := context.WithCancel(ctx)
	defer cancelPools()
	initialPool, err := start(poolCtx, drillDir, "initial")
	if err != nil {
		return drillReport, err
	}

	drillReport.Failed = workersToFail
	faultStartedAt, err := exercise(ctx, initialPool, drillDir, &drillReport)
	// No new calls are admitted while the application replaces the pool.
	if err == nil {
		drillReport.RebuildStartedUS = time.Since(faultStartedAt).Microseconds()
	}
	if err := errors.Join(err, shutdown(initialPool)); err != nil {
		return drillReport, fmt.Errorf("initial pool: %w", err)
	}

	drillReport.InitialCleanup, err = inspectShutdown(drillDir, drillReport.Initial, workersToFail)
	if err != nil {
		return drillReport, fmt.Errorf("initial cleanup: %w", err)
	}
	replacementPool, err := start(poolCtx, drillDir, "replacement")
	if err != nil {
		return drillReport, err
	}
	drillReport.Replacement, err = warm(ctx, replacementPool, "replacement", 10)
	if err == nil {
		drillReport.WarmedUS = time.Since(faultStartedAt).Microseconds()
	}
	if err := errors.Join(err, shutdown(replacementPool)); err != nil {
		return drillReport, fmt.Errorf("replacement pool: %w", err)
	}
	drillReport.ReplacementCleanup, err = inspectShutdown(drillDir, drillReport.Replacement, 0)
	return drillReport, err
}

// Check the warmed workers and their private directory before removing anything.
// Signal zero sends no signal. PID reuse conservatively fails the check.
func inspectShutdown(drillDir string, workerPIDs []int, maxStaleSockets int) (cleanup, error) {
	cleanupResult := cleanup{StaleSockets: []string{}}
	for _, workerPID := range workerPIDs {
		if workerPID <= 0 {
			return cleanupResult, fmt.Errorf("invalid worker PID %d", workerPID)
		}
		err := syscall.Kill(workerPID, 0)
		if err == nil {
			return cleanupResult, fmt.Errorf("worker PID %d still present after shutdown", workerPID)
		}
		if !errors.Is(err, syscall.ESRCH) {
			return cleanupResult, fmt.Errorf("check worker PID %d: %w", workerPID, err)
		}
		cleanupResult.Reaped++
	}
	entries, err := os.ReadDir(drillDir)
	if err != nil {
		return cleanupResult, fmt.Errorf("inspect worker directory: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() == "worker.py" {
			continue
		}
		if entry.Type()&os.ModeSocket == 0 {
			return cleanupResult, fmt.Errorf("unexpected file after shutdown: %s", entry.Name())
		}
		cleanupResult.StaleSockets = append(cleanupResult.StaleSockets, entry.Name())
	}
	if len(cleanupResult.StaleSockets) > maxStaleSockets {
		return cleanupResult, fmt.Errorf("unexpected sockets after shutdown: %v", cleanupResult.StaleSockets)
	}
	// A worker that exited during a call may leave its socket behind.
	for _, socketName := range cleanupResult.StaleSockets {
		if err := os.Remove(filepath.Join(drillDir, socketName)); err != nil {
			return cleanupResult, fmt.Errorf("remove stale socket: %w", err)
		}
	}
	return cleanupResult, nil
}

func start(poolCtx context.Context, drillDir, generation string) (*pyproc.Pool, error) {
	logger := &pyproc.Logger{Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))}
	pool, err := pyproc.NewPool(pyproc.PoolOptions{
		Config: pyproc.PoolConfig{
			Workers: workerCount, MaxInFlight: workerCount, MaxInFlightPerWorker: 1,
			HealthInterval: time.Second,
		},
		WorkerConfig: pyproc.WorkerConfig{
			PythonExec: "python3", WorkerScript: filepath.Join(drillDir, "worker.py"),
			SocketPath: filepath.Join(drillDir, generation),
			Env:        map[string]string{"DRILL_GENERATION": generation, "PYPROC_CODEC_TYPE": "json"},
		},
	}, logger)
	if err != nil {
		return nil, fmt.Errorf("create %s pool: %w", generation, err)
	}
	if err := pool.Start(poolCtx); err != nil {
		return nil, fmt.Errorf("start %s pool: %w", generation, err)
	}
	return pool, nil
}

// Shutdown currently waits for active calls even when its context expires.
// Keep a separate watchdog. On timeout drill returns and cancels the children.
func shutdown(pool *pyproc.Pool) error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	shutdownResult := make(chan error, 1)
	go func() {
		err := pool.Shutdown(shutdownCtx)
		select {
		case shutdownResult <- err:
		case <-shutdownCtx.Done():
		}
	}()
	select {
	case err := <-shutdownResult:
		return err
	case <-shutdownCtx.Done():
		return fmt.Errorf("shutdown watchdog: %w", shutdownCtx.Err())
	}
}

type reply struct {
	ID, Result, PID int
	Generation      string
}

func (response reply) check(wantRequestID int, wantGeneration string) error {
	if response.ID != wantRequestID || response.Result != 2*(100+wantRequestID) ||
		response.Generation != wantGeneration || response.PID <= 0 {
		return fmt.Errorf("unexpected reply for %s request %d: %+v", wantGeneration, wantRequestID, response)
	}
	return nil
}

type expectation int

const (
	wantReply expectation = iota
	wantDisconnect
	wantUnavailable
)

func checkCall(callErr error, wantOutcome expectation) error {
	if callErr == nil {
		if wantOutcome == wantReply {
			return nil
		}
		return errors.New("unexpected successful call")
	}
	if wantOutcome == wantDisconnect && (errors.Is(callErr, io.EOF) || errors.Is(callErr, syscall.ECONNRESET)) {
		return nil
	}
	// This version has no exported sentinel. Keep this exact match local to the drill.
	if wantOutcome == wantUnavailable && callErr.Error() == "no healthy workers available" {
		return nil
	}
	return fmt.Errorf("unexpected call error: %w", callErr)
}

func probe(
	ctx context.Context, pool *pyproc.Pool, wantGeneration string, requestID int, wantOutcome expectation,
) (int, int64, error) {
	request := map[string]int{"id": requestID, "value": 100 + requestID}
	var response reply
	probeCtx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	probeStartedAt := time.Now()
	callErr := pool.Call(probeCtx, "double", request, &response)
	probeDuration := time.Since(probeStartedAt)
	if probeCtx.Err() != nil {
		return 0, 0, fmt.Errorf("probe %d cancelled: %w", requestID, probeCtx.Err())
	}
	if probeDuration > 200*time.Millisecond {
		return 0, 0, fmt.Errorf("probe %d exceeded caller budget: %s", requestID, probeDuration)
	}
	if err := checkCall(callErr, wantOutcome); err != nil {
		return 0, 0, fmt.Errorf("probe %d: %w", requestID, err)
	}
	if wantOutcome != wantReply {
		return 0, probeDuration.Microseconds(), nil
	}
	return response.PID, probeDuration.Microseconds(), response.check(requestID, wantGeneration)
}

func warm(ctx context.Context, pool *pyproc.Pool, generation string, firstRequestID int) ([]int, error) {
	var workerPIDs []int
	for i := range workerCount {
		workerPID, _, err := probe(ctx, pool, generation, firstRequestID+i, wantReply)
		if err != nil {
			return nil, err
		}
		if slices.Contains(workerPIDs, workerPID) {
			return nil, fmt.Errorf("duplicate worker %d during %s warm-up", workerPID, generation)
		}
		workerPIDs = append(workerPIDs, workerPID)
	}
	if pool.Health().HealthyWorkers != workerCount || readiness(pool) != http.StatusOK {
		return nil, fmt.Errorf("%s pool unhealthy after warm-up", generation)
	}
	return workerPIDs, nil
}

func readiness(pool *pyproc.Pool) int {
	recorder := httptest.NewRecorder()
	pyproc.ReadinessHandler(pool).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ready", nil))
	return recorder.Code
}

func exercise(ctx context.Context, initialPool *pyproc.Pool, drillDir string, drillReport *report) (time.Time, error) {
	var err error
	drillReport.Initial, err = warm(ctx, initialPool, "initial", 1)
	if err != nil {
		return time.Time{}, err
	}

	faultMarker := filepath.Join(drillDir, "inject")
	if err := os.WriteFile(faultMarker, nil, 0o600); err != nil {
		return time.Time{}, fmt.Errorf("arm fault: %w", err)
	}
	var faultCalls sync.WaitGroup
	faultDurationsUS := make([]int64, drillReport.Failed)
	faultErrors := make([]error, drillReport.Failed)
	faultStartedAt := time.Now()
	for i := range drillReport.Failed {
		faultCalls.Go(func() {
			_, faultDurationsUS[i], faultErrors[i] = probe(ctx, initialPool, "initial", i+3, wantDisconnect)
		})
	}
	faultCalls.Wait()
	if err := errors.Join(errors.Join(faultErrors...), os.Remove(faultMarker)); err != nil {
		return faultStartedAt, fmt.Errorf("inject fault: %w", err)
	}
	drillReport.MaxFaultCallUS = slices.Max(faultDurationsUS)

	if err := observeLoss(ctx, initialPool, faultStartedAt, drillReport); err != nil {
		return faultStartedAt, err
	}
	wantOutcome := wantReply
	if drillReport.Healthy == 0 {
		wantOutcome = wantUnavailable
	}
	survivorPID, probeDurationUS, err := probe(ctx, initialPool, "initial", 5, wantOutcome)
	if err != nil {
		return faultStartedAt, err
	}
	drillReport.ProbeUS = probeDurationUS
	if wantOutcome == wantUnavailable {
		drillReport.ProbeOutcome = "no_healthy_workers"
		if drillReport.Readiness != http.StatusServiceUnavailable {
			return faultStartedAt, fmt.Errorf("expected readiness 503, got %d", drillReport.Readiness)
		}
	} else {
		drillReport.ProbeOutcome = "verified"
		if drillReport.Readiness != http.StatusOK || !slices.Contains(drillReport.Initial, survivorPID) {
			return faultStartedAt, fmt.Errorf("unexpected survivor pid=%d readiness=%d", survivorPID, drillReport.Readiness)
		}
	}
	return faultStartedAt, nil
}

// Call errors alone do not prove a worker exited. Observe the public health signal.
func observeLoss(ctx context.Context, initialPool *pyproc.Pool, faultStartedAt time.Time, drillReport *report) error {
	wantHealthyWorkers := workerCount - drillReport.Failed
	observationCtx, cancel := context.WithDeadline(ctx, faultStartedAt.Add(3*time.Second))
	defer cancel()
	healthTicker := time.NewTicker(250 * time.Millisecond)
	defer healthTicker.Stop()
	for {
		select {
		case <-observationCtx.Done():
		case <-healthTicker.C:
		}
		if err := observationCtx.Err(); err != nil {
			return fmt.Errorf("expected %d healthy workers, saw %d: %w", wantHealthyWorkers, drillReport.Healthy, err)
		}
		drillReport.Healthy = initialPool.Health().HealthyWorkers
		drillReport.Readiness = readiness(initialPool)
		sinceFaultUS := time.Since(faultStartedAt).Microseconds()
		drillReport.Observations = append(drillReport.Observations,
			observation{sinceFaultUS, drillReport.Healthy, drillReport.Readiness})
		if drillReport.Healthy == wantHealthyWorkers {
			drillReport.DetectedUS = sinceFaultUS
			return nil
		}
	}
}
