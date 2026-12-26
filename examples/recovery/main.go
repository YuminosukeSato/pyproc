// Command recovery exercises application-managed replacement of a failed pool.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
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

const workers = 2

type observation struct {
	ElapsedUS int64 `json:"elapsed_us"`
	Healthy   int   `json:"healthy_workers"`
	Readiness int   `json:"readiness_http"`
}

type report struct {
	Observations     []observation `json:"observations"`
	Failed           int           `json:"failed_workers"`
	Initial          []int         `json:"initial_pids"`
	MaxFaultCallUS   int64         `json:"max_fault_call_us"`
	DetectedUS       int64         `json:"detected_us"`
	Healthy          int           `json:"healthy_after_failure"`
	Readiness        int           `json:"readiness_http"`
	ProbeUS          int64         `json:"probe_us"`
	ProbeOutcome     string        `json:"probe_outcome"`
	RebuildStartedUS int64         `json:"rebuild_started_us"`
	Replacement      []int         `json:"replacement_pids"`
	WarmedUS         int64         `json:"warmed_us"`
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	for _, failures := range []int{1, workers} {
		result, err := drill(ctx, failures)
		if err != nil {
			log.Fatalf("drill with %d failed workers: %v", failures, err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			log.Fatalf("write results: %v", err)
		}
	}
}

func drill(ctx context.Context, failures int) (result report, err error) {
	dir, err := os.MkdirTemp("", "recovery-")
	if err != nil {
		return result, fmt.Errorf("create private directory: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(dir)) }()
	if err := os.WriteFile(filepath.Join(dir, "worker.py"), workerScript, 0o600); err != nil {
		return result, fmt.Errorf("write fixture: %w", err)
	}

	// Start needs a process lifetime context, separate from individual calls.
	lifetime, cancel := context.WithCancel(ctx)
	defer cancel()
	initial, err := start(lifetime, dir, "initial")
	if err != nil {
		return result, err
	}

	result.Failed = failures
	origin, err := exercise(ctx, initial, dir, &result)
	// No new calls are admitted while the application replaces the pool.
	if err == nil {
		result.RebuildStartedUS = time.Since(origin).Microseconds()
	}
	if err := errors.Join(err, shutdown(initial)); err != nil {
		return result, fmt.Errorf("initial pool: %w", err)
	}

	replacement, err := start(lifetime, dir, "replacement")
	if err != nil {
		return result, err
	}
	result.Replacement, err = warm(ctx, replacement, "replacement", 10)
	if err == nil {
		result.WarmedUS = time.Since(origin).Microseconds()
	}
	return result, errors.Join(err, shutdown(replacement))
}

func start(ctx context.Context, dir, generation string) (*pyproc.Pool, error) {
	logger := &pyproc.Logger{Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))}
	pool, err := pyproc.NewPool(pyproc.PoolOptions{
		Config: pyproc.PoolConfig{
			Workers: workers, MaxInFlight: workers, MaxInFlightPerWorker: 1,
			HealthInterval: time.Second,
		},
		WorkerConfig: pyproc.WorkerConfig{
			PythonExec: "python3", WorkerScript: filepath.Join(dir, "worker.py"),
			SocketPath: filepath.Join(dir, generation),
			Env:        map[string]string{"DRILL_GENERATION": generation, "PYPROC_CODEC_TYPE": "json"},
		},
	}, logger)
	if err != nil {
		return nil, fmt.Errorf("create %s pool: %w", generation, err)
	}
	if err := pool.Start(ctx); err != nil {
		return nil, fmt.Errorf("start %s pool: %w", generation, err)
	}
	return pool, nil
}

// Shutdown currently waits for active calls even when its context expires.
// Keep a separate watchdog. On timeout drill returns and cancels the children.
func shutdown(pool *pyproc.Pool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := pool.Shutdown(ctx)
		select {
		case done <- err:
		case <-ctx.Done():
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("shutdown watchdog: %w", ctx.Err())
	}
}

type reply struct {
	ID, Result, PID int
	Generation      string
}

func (r reply) check(id int, generation string) error {
	if r.ID != id || r.Result != 2*(100+id) || r.Generation != generation || r.PID <= 0 {
		return fmt.Errorf("unexpected reply for %s request %d: %+v", generation, id, r)
	}
	return nil
}

func probe(ctx context.Context, pool *pyproc.Pool, generation string, id int, wantFailure bool) (int, int64, error) {
	input := map[string]int{"id": id, "value": 100 + id}
	var output reply
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	begin := time.Now()
	err := pool.Call(ctx, "double", input, &output)
	elapsed := time.Since(begin)
	if ctx.Err() != nil {
		return 0, 0, fmt.Errorf("probe %d cancelled: %w", id, ctx.Err())
	}
	if elapsed > 200*time.Millisecond {
		return 0, 0, fmt.Errorf("probe %d exceeded caller budget: %s", id, elapsed)
	}
	if wantFailure {
		if err == nil {
			return 0, 0, fmt.Errorf("probe %d unexpectedly succeeded", id)
		}
		return 0, elapsed.Microseconds(), nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("probe %d: %w", id, err)
	}
	return output.PID, elapsed.Microseconds(), output.check(id, generation)
}

func warm(ctx context.Context, pool *pyproc.Pool, generation string, firstID int) ([]int, error) {
	var pids []int
	for i := range workers {
		pid, _, err := probe(ctx, pool, generation, firstID+i, false)
		if err != nil {
			return nil, err
		}
		if slices.Contains(pids, pid) {
			return nil, fmt.Errorf("duplicate worker %d during %s warm-up", pid, generation)
		}
		pids = append(pids, pid)
	}
	if pool.Health().HealthyWorkers != workers || readiness(pool) != http.StatusOK {
		return nil, fmt.Errorf("%s pool unhealthy after warm-up", generation)
	}
	return pids, nil
}

func readiness(pool *pyproc.Pool) int {
	recorder := httptest.NewRecorder()
	pyproc.ReadinessHandler(pool).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/ready", nil))
	return recorder.Code
}

func exercise(ctx context.Context, pool *pyproc.Pool, dir string, result *report) (time.Time, error) {
	var err error
	result.Initial, err = warm(ctx, pool, "initial", 1)
	if err != nil {
		return time.Time{}, err
	}

	marker := filepath.Join(dir, "inject")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return time.Time{}, fmt.Errorf("arm fault: %w", err)
	}
	var group sync.WaitGroup
	durations := make([]int64, result.Failed)
	errs := make([]error, result.Failed)
	origin := time.Now()
	for i := range result.Failed {
		group.Go(func() {
			_, durations[i], errs[i] = probe(ctx, pool, "initial", i+3, true)
		})
	}
	group.Wait()
	if err := errors.Join(errors.Join(errs...), os.Remove(marker)); err != nil {
		return origin, fmt.Errorf("inject fault: %w", err)
	}
	result.MaxFaultCallUS = slices.Max(durations)

	if err := observeLoss(ctx, pool, origin, result); err != nil {
		return origin, err
	}
	noWorkers := result.Healthy == 0
	pid, duration, err := probe(ctx, pool, "initial", 5, noWorkers)
	if err != nil {
		return origin, err
	}
	result.ProbeUS = duration
	if noWorkers {
		result.ProbeOutcome = "explicit_error"
		if result.Readiness != http.StatusServiceUnavailable {
			return origin, fmt.Errorf("expected readiness 503, got %d", result.Readiness)
		}
	} else {
		result.ProbeOutcome = "verified"
		if result.Readiness != http.StatusOK || !slices.Contains(result.Initial, pid) {
			return origin, fmt.Errorf("unexpected survivor pid=%d readiness=%d", pid, result.Readiness)
		}
	}
	return origin, nil
}

// Call errors alone do not prove a worker exited. Observe the public health signal.
func observeLoss(ctx context.Context, pool *pyproc.Pool, origin time.Time, result *report) error {
	want := workers - result.Failed
	timeout, cancel := context.WithDeadline(ctx, origin.Add(3*time.Second))
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-timeout.Done():
		case <-ticker.C:
		}
		if err := timeout.Err(); err != nil {
			return fmt.Errorf("expected %d healthy workers, saw %d: %w", want, result.Healthy, err)
		}
		result.Healthy = pool.Health().HealthyWorkers
		result.Readiness = readiness(pool)
		elapsed := time.Since(origin).Microseconds()
		result.Observations = append(result.Observations, observation{elapsed, result.Healthy, result.Readiness})
		if result.Healthy == want {
			result.DetectedUS = elapsed
			return nil
		}
	}
}
