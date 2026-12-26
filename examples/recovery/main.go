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

type healthObservation struct {
	ElapsedUS      int64 `json:"elapsed_us"`
	HealthyWorkers int   `json:"healthy_workers"`
	ReadinessHTTP  int   `json:"readiness_http"`
}

type shutdownReport struct {
	ReapedWorkers int      `json:"reaped_workers"`
	StaleSockets  []string `json:"stale_sockets"`
}

type recoveryReport struct {
	InitialCleanup     shutdownReport      `json:"initial_cleanup"`
	ReplacementCleanup shutdownReport      `json:"replacement_cleanup"`
	Observations       []healthObservation `json:"observations"`
	FailedWorkers      int                 `json:"failed_workers"`
	InitialPIDs        []int               `json:"initial_pids"`
	MaxFaultCallUS     int64               `json:"max_fault_call_us"`
	DetectedUS         int64               `json:"detected_us"`
	HealthyWorkers     int                 `json:"healthy_after_failure"`
	ReadinessHTTP      int                 `json:"readiness_http"`
	ProbeUS            int64               `json:"probe_us"`
	ProbeOutcome       string              `json:"probe_outcome"`
	RebuildStartedUS   int64               `json:"rebuild_started_us"`
	ReplacementPIDs    []int               `json:"replacement_pids"`
	WarmedUS           int64               `json:"warmed_us"`
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	for _, workersToFail := range []int{1, workerCount} {
		drillReport, err := runRecoveryDrill(ctx, workersToFail)
		if err != nil {
			log.Fatalf("drill with %d failed workers: %v", workersToFail, err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(drillReport); err != nil {
			log.Fatalf("write results: %v", err)
		}
	}
}

func runRecoveryDrill(ctx context.Context, workersToFail int) (drillReport recoveryReport, err error) {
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
	initialPool, err := startManagedPool(poolCtx, drillDir, "initial")
	if err != nil {
		return drillReport, err
	}

	drillReport.FailedWorkers = workersToFail
	faultStartedAt, err := injectWorkerFailures(ctx, initialPool, drillDir, &drillReport)
	// No new calls are admitted while the application replaces the pool.
	if err == nil {
		drillReport.RebuildStartedUS = time.Since(faultStartedAt).Microseconds()
	}
	if err := errors.Join(err, shutdownWithWatchdog(initialPool)); err != nil {
		return drillReport, fmt.Errorf("initial pool: %w", err)
	}

	drillReport.InitialCleanup, err = inspectShutdown(drillDir, drillReport.InitialPIDs, workersToFail)
	if err != nil {
		return drillReport, fmt.Errorf("initial cleanup: %w", err)
	}
	replacementPool, err := startManagedPool(poolCtx, drillDir, "replacement")
	if err != nil {
		return drillReport, err
	}
	drillReport.ReplacementPIDs, err = warmAllWorkers(ctx, replacementPool, "replacement", 10)
	if err == nil {
		drillReport.WarmedUS = time.Since(faultStartedAt).Microseconds()
	}
	if err := errors.Join(err, shutdownWithWatchdog(replacementPool)); err != nil {
		return drillReport, fmt.Errorf("replacement pool: %w", err)
	}
	drillReport.ReplacementCleanup, err = inspectShutdown(drillDir, drillReport.ReplacementPIDs, 0)
	return drillReport, err
}

// Check the warmed workers and their private directory before removing anything.
// Signal zero sends no signal. PID reuse conservatively fails the check.
func inspectShutdown(drillDir string, workerPIDs []int, maxStaleSockets int) (shutdownReport, error) {
	cleanupResult := shutdownReport{StaleSockets: []string{}}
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
		cleanupResult.ReapedWorkers++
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

func startManagedPool(poolCtx context.Context, drillDir, generation string) (*pyproc.Pool, error) {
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
func shutdownWithWatchdog(pool *pyproc.Pool) error {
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

type probeReply struct {
	ID, Result, PID int
	Generation      string
}

func (response probeReply) verifyReply(wantRequestID int, wantGeneration string) error {
	if response.ID != wantRequestID || response.Result != 2*(100+wantRequestID) ||
		response.Generation != wantGeneration || response.PID <= 0 {
		return fmt.Errorf("unexpected reply for %s request %d: %+v", wantGeneration, wantRequestID, response)
	}
	return nil
}

type expectedCallOutcome int

const (
	wantReply expectedCallOutcome = iota
	wantDisconnect
	wantUnavailable
)

func verifyCallOutcome(callErr error, wantOutcome expectedCallOutcome) error {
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

func probeWorker(
	ctx context.Context, pool *pyproc.Pool, wantGeneration string, requestID int, wantOutcome expectedCallOutcome,
) (int, int64, error) {
	request := map[string]int{"id": requestID, "value": 100 + requestID}
	var response probeReply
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
	if err := verifyCallOutcome(callErr, wantOutcome); err != nil {
		return 0, 0, fmt.Errorf("probe %d: %w", requestID, err)
	}
	if wantOutcome != wantReply {
		return 0, probeDuration.Microseconds(), nil
	}
	return response.PID, probeDuration.Microseconds(), response.verifyReply(requestID, wantGeneration)
}

func warmAllWorkers(ctx context.Context, pool *pyproc.Pool, generation string, firstRequestID int) ([]int, error) {
	var workerPIDs []int
	for i := range workerCount {
		workerPID, _, err := probeWorker(ctx, pool, generation, firstRequestID+i, wantReply)
		if err != nil {
			return nil, err
		}
		if slices.Contains(workerPIDs, workerPID) {
			return nil, fmt.Errorf("duplicate worker %d during %s warm-up", workerPID, generation)
		}
		workerPIDs = append(workerPIDs, workerPID)
	}
	if pool.Health().HealthyWorkers != workerCount || readinessStatus(pool) != http.StatusOK {
		return nil, fmt.Errorf("%s pool unhealthy after warm-up", generation)
	}
	return workerPIDs, nil
}

func readinessStatus(pool *pyproc.Pool) int {
	recorder := httptest.NewRecorder()
	pyproc.ReadinessHandler(pool).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ready", nil))
	return recorder.Code
}

func injectWorkerFailures(ctx context.Context, initialPool *pyproc.Pool, drillDir string, drillReport *recoveryReport) (time.Time, error) {
	var err error
	drillReport.InitialPIDs, err = warmAllWorkers(ctx, initialPool, "initial", 1)
	if err != nil {
		return time.Time{}, err
	}

	faultMarker := filepath.Join(drillDir, "inject")
	if err := os.WriteFile(faultMarker, nil, 0o600); err != nil {
		return time.Time{}, fmt.Errorf("arm fault: %w", err)
	}
	var faultCalls sync.WaitGroup
	faultDurationsUS := make([]int64, drillReport.FailedWorkers)
	faultErrors := make([]error, drillReport.FailedWorkers)
	faultStartedAt := time.Now()
	for i := range drillReport.FailedWorkers {
		faultCalls.Go(func() {
			_, faultDurationsUS[i], faultErrors[i] = probeWorker(ctx, initialPool, "initial", i+3, wantDisconnect)
		})
	}
	faultCalls.Wait()
	if err := errors.Join(errors.Join(faultErrors...), os.Remove(faultMarker)); err != nil {
		return faultStartedAt, fmt.Errorf("inject fault: %w", err)
	}
	drillReport.MaxFaultCallUS = slices.Max(faultDurationsUS)

	if err := waitForWorkerLoss(ctx, initialPool, faultStartedAt, drillReport); err != nil {
		return faultStartedAt, err
	}
	wantOutcome := wantReply
	if drillReport.HealthyWorkers == 0 {
		wantOutcome = wantUnavailable
	}
	survivorPID, probeDurationUS, err := probeWorker(ctx, initialPool, "initial", 5, wantOutcome)
	if err != nil {
		return faultStartedAt, err
	}
	drillReport.ProbeUS = probeDurationUS
	if wantOutcome == wantUnavailable {
		drillReport.ProbeOutcome = "no_healthy_workers"
		if drillReport.ReadinessHTTP != http.StatusServiceUnavailable {
			return faultStartedAt, fmt.Errorf("expected readiness 503, got %d", drillReport.ReadinessHTTP)
		}
	} else {
		drillReport.ProbeOutcome = "verified"
		if drillReport.ReadinessHTTP != http.StatusOK || !slices.Contains(drillReport.InitialPIDs, survivorPID) {
			return faultStartedAt, fmt.Errorf("unexpected survivor pid=%d readiness=%d", survivorPID, drillReport.ReadinessHTTP)
		}
	}
	return faultStartedAt, nil
}

// Call errors alone do not prove a worker exited. Observe the public health signal.
func waitForWorkerLoss(ctx context.Context, initialPool *pyproc.Pool, faultStartedAt time.Time, drillReport *recoveryReport) error {
	wantHealthyWorkers := workerCount - drillReport.FailedWorkers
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
			return fmt.Errorf("expected %d healthy workers, saw %d: %w", wantHealthyWorkers, drillReport.HealthyWorkers, err)
		}
		drillReport.HealthyWorkers = initialPool.Health().HealthyWorkers
		drillReport.ReadinessHTTP = readinessStatus(initialPool)
		sinceFaultUS := time.Since(faultStartedAt).Microseconds()
		drillReport.Observations = append(drillReport.Observations,
			healthObservation{sinceFaultUS, drillReport.HealthyWorkers, drillReport.ReadinessHTTP})
		if drillReport.HealthyWorkers == wantHealthyWorkers {
			drillReport.DetectedUS = sinceFaultUS
			return nil
		}
	}
}
