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
	for _, tc := range []struct {
		name              string
		failed, readiness int
		outcome           string
	}{
		{"single", 1, http.StatusOK, "verified"},
		{"all", workers, http.StatusServiceUnavailable, "no_healthy_workers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Use a short root so the UDS path fits, including on macOS.
			root, err := os.MkdirTemp("", "dr-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(root); err != nil {
					t.Error(err)
				}
			})
			t.Setenv("TMPDIR", root)
			r, err := drill(t.Context(), tc.failed)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("observed %+v", r)
			if r.Healthy != workers-tc.failed || r.Readiness != tc.readiness || r.ProbeOutcome != tc.outcome {
				t.Fatalf("unexpected behavior after worker loss: %+v", r)
			}
			if r.MaxFaultCallUS > 200_000 || r.ProbeUS > 200_000 {
				t.Fatalf("caller budget exceeded: %+v", r)
			}
			for _, pids := range [][]int{r.Initial, r.Replacement} {
				if len(pids) != workers || pids[0] <= 0 || pids[1] <= 0 || pids[0] == pids[1] {
					t.Fatalf("expected two distinct worker PIDs, got %v", pids)
				}
			}
			if len(r.Observations) == 0 || r.Observations[len(r.Observations)-1].ElapsedUS != r.DetectedUS ||
				r.DetectedUS <= 0 || r.DetectedUS > 3_000_000 ||
				r.RebuildStartedUS < r.DetectedUS || r.WarmedUS <= r.RebuildStartedUS {
				t.Fatalf("invalid recovery timeline: %+v", r)
			}
			if r.InitialCleanup.Reaped != workers || r.ReplacementCleanup.Reaped != workers ||
				len(r.InitialCleanup.StaleSockets) != tc.failed || len(r.ReplacementCleanup.StaleSockets) != 0 {
				t.Fatalf("unexpected cleanup before removing private directory: %+v", r)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 0 {
				t.Fatalf("drill cleanup left %v, err=%v", entries, err)
			}
		})
	}
}

func TestRejectInvalidWarmup(t *testing.T) {
	valid := reply{ID: 10, Result: 220, PID: 123, Generation: "replacement"}
	if err := valid.check(10, "replacement"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []reply{
		{11, 220, 123, "replacement"},
		{10, 222, 123, "replacement"},
		{10, 220, 0, "replacement"},
		{10, 220, 123, "initial"},
	} {
		if err := invalid.check(10, "replacement"); err == nil {
			t.Fatalf("accepted invalid warm-up result: %+v", invalid)
		}
	}
}

func TestObservationCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := observeLoss(ctx, nil, time.Now(), &report{Failed: workers}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancelled observation, got %v", err)
	}
}

func TestCheckCall(t *testing.T) {
	unavailable := errors.New("no healthy workers available")
	for _, tc := range []struct {
		want  expectation
		err   error
		valid bool
	}{
		{wantReply, nil, true},
		{wantReply, io.EOF, false},
		{wantDisconnect, nil, false},
		{wantDisconnect, io.EOF, true},
		{wantDisconnect, syscall.ECONNRESET, true},
		{wantDisconnect, unavailable, false},
		{wantUnavailable, nil, false},
		{wantUnavailable, unavailable, true},
		{wantUnavailable, io.EOF, false},
		{wantUnavailable, context.DeadlineExceeded, false},
		{wantUnavailable, errors.New("python worker error: no healthy workers available"), false},
		{wantUnavailable, errors.New("pool is shut down"), false},
	} {
		if err := checkCall(tc.err, tc.want); (err == nil) != tc.valid {
			t.Errorf("checkCall(%v, %v) = %v, want valid=%t", tc.err, tc.want, err, tc.valid)
		}
	}
}

func TestShutdownRejectsLivePID(t *testing.T) {
	if _, err := inspectShutdown(t.TempDir(), []int{os.Getpid()}, 0); err == nil {
		t.Fatal("accepted a live process as reaped")
	}
}

func TestShutdownRejectsUnexpectedSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "s-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	name := filepath.Join(dir, "extra")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: name, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	c, err := inspectShutdown(dir, nil, 0)
	if err == nil || len(c.StaleSockets) != 1 || c.StaleSockets[0] != "extra" {
		t.Fatalf("unexpected socket went undetected: %+v, err=%v", c, err)
	}
}
