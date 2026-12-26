package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRecovery(t *testing.T) {
	for _, scenario := range []struct {
		name                         string
		workersToFail, wantReadiness int
		wantProbeOutcome             string
	}{
		{"single", 1, http.StatusOK, "verified"},
		{"all", workerCount, http.StatusServiceUnavailable, "no_healthy_workers"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			// Use a short root so the UDS path fits, including on macOS.
			tempRoot, err := os.MkdirTemp("", "dr-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(tempRoot); err != nil {
					t.Error(err)
				}
			})
			t.Setenv("TMPDIR", tempRoot)
			observed, err := runRecoveryDrill(t.Context(), scenario.workersToFail)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("observed %+v", observed)
			if observed.HealthyWorkers != workerCount-scenario.workersToFail ||
				observed.ReadinessHTTP != scenario.wantReadiness ||
				observed.ProbeOutcome != scenario.wantProbeOutcome {
				t.Fatalf("unexpected behavior after worker loss: %+v", observed)
			}
			if observed.MaxFaultCallUS > 200_000 || observed.ProbeUS > 200_000 {
				t.Fatalf("caller budget exceeded: %+v", observed)
			}
			for _, workerPIDs := range [][]int{observed.InitialPIDs, observed.ReplacementPIDs} {
				if len(workerPIDs) != workerCount || workerPIDs[0] <= 0 || workerPIDs[1] <= 0 || workerPIDs[0] == workerPIDs[1] {
					t.Fatalf("expected two distinct worker PIDs, got %v", workerPIDs)
				}
			}
			if len(observed.Observations) == 0 ||
				observed.Observations[len(observed.Observations)-1].ElapsedUS != observed.DetectedUS ||
				observed.DetectedUS <= 0 || observed.DetectedUS > 3_000_000 ||
				observed.RebuildStartedUS < observed.DetectedUS || observed.WarmedUS <= observed.RebuildStartedUS {
				t.Fatalf("invalid recovery timeline: %+v", observed)
			}
			if observed.InitialCleanup.ReapedWorkers != workerCount || observed.ReplacementCleanup.ReapedWorkers != workerCount ||
				len(observed.InitialCleanup.StaleSockets) != scenario.workersToFail ||
				len(observed.ReplacementCleanup.StaleSockets) != 0 {
				t.Fatalf("unexpected cleanup before removing private directory: %+v", observed)
			}
			remainingEntries, err := os.ReadDir(tempRoot)
			if err != nil || len(remainingEntries) != 0 {
				t.Fatalf("drill cleanup left %v, err=%v", remainingEntries, err)
			}
		})
	}
}

func TestRejectInvalidWarmup(t *testing.T) {
	validReply := probeReply{ID: 10, Result: 220, PID: 123, Generation: "replacement"}
	if err := validReply.verifyReply(10, "replacement"); err != nil {
		t.Fatal(err)
	}
	for _, invalidReply := range []probeReply{
		{11, 220, 123, "replacement"},
		{10, 222, 123, "replacement"},
		{10, 220, 0, "replacement"},
		{10, 220, 123, "initial"},
	} {
		if err := invalidReply.verifyReply(10, "replacement"); err == nil {
			t.Fatalf("accepted invalid warm-up result: %+v", invalidReply)
		}
	}
}

func TestObservationCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitForWorkerLoss(ctx, nil, time.Now(), &recoveryReport{FailedWorkers: workerCount}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled observation, got %v", err)
	}
}

func TestCheckCall(t *testing.T) {
	noHealthyWorkersErr := errors.New("no healthy workers available")
	for _, scenario := range []struct {
		wantOutcome  expectedCallOutcome
		callErr      error
		wantAccepted bool
	}{
		{wantReply, nil, true},
		{wantReply, io.EOF, false},
		{wantDisconnect, nil, false},
		{wantDisconnect, io.EOF, true},
		{wantDisconnect, syscall.ECONNRESET, true},
		{wantDisconnect, noHealthyWorkersErr, false},
		{wantUnavailable, nil, false},
		{wantUnavailable, noHealthyWorkersErr, true},
		{wantUnavailable, io.EOF, false},
		{wantUnavailable, context.DeadlineExceeded, false},
		{wantUnavailable, errors.New("python worker error: no healthy workers available"), false},
		{wantUnavailable, errors.New("pool is shut down"), false},
	} {
		if err := verifyCallOutcome(scenario.callErr, scenario.wantOutcome); (err == nil) != scenario.wantAccepted {
			t.Errorf("checkCall(%v, %v) = %v, want valid=%t",
				scenario.callErr, scenario.wantOutcome, err, scenario.wantAccepted)
		}
	}
}

func TestShutdownRejectsLivePID(t *testing.T) {
	if _, err := inspectShutdown(t.TempDir(), []int{os.Getpid()}, 0); err == nil {
		t.Fatal("accepted a live process as reaped")
	}
}

func TestShutdownRejectsUnexpectedSocket(t *testing.T) {
	drillDir, err := os.MkdirTemp("", "s-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(drillDir); err != nil {
			t.Error(err)
		}
	})
	socketPath := filepath.Join(drillDir, "extra")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	cleanupResult, err := inspectShutdown(drillDir, nil, 0)
	if err == nil || len(cleanupResult.StaleSockets) != 1 || cleanupResult.StaleSockets[0] != "extra" {
		t.Fatalf("unexpected socket went undetected: %+v, err=%v", cleanupResult, err)
	}
}
