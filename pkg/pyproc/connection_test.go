package pyproc

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestConnectToWorker_Success(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "connect-ok")

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			return
		}
		_ = serverConn.Close()
	}()

	clientConn, err := ConnectToWorker(socketPath, 5*time.Second)
	if err != nil {
		t.Fatalf("ConnectToWorker failed: %v", err)
	}
	defer func() { _ = clientConn.Close() }()
}

func TestConnectToWorker_Timeout(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "connect-timeout")

	connectStart := time.Now()
	_, err := ConnectToWorker(socketPath, 200*time.Millisecond)
	connectDuration := time.Since(connectStart)

	if err == nil {
		t.Error("expected error for non-existent socket")
	}

	if connectDuration < 200*time.Millisecond {
		t.Errorf("expected to wait at least 200ms, waited %v", connectDuration)
	}

	if connectDuration > 500*time.Millisecond {
		t.Errorf("expected to timeout around 200ms, waited %v", connectDuration)
	}
}

func TestWaitForConnectRetry_NormalCompletion(t *testing.T) {
	ctx := context.Background()
	waitStart := time.Now()

	err := waitForConnectRetry(ctx, 50*time.Millisecond)

	waitDuration := time.Since(waitStart)
	if err != nil {
		t.Errorf("expected no error, got %v", err)
	}
	if waitDuration < 50*time.Millisecond {
		t.Errorf("expected to sleep at least 50ms, slept %v", waitDuration)
	}
}

func TestWaitForConnectRetry_ContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()

	waitStart := time.Now()
	err := waitForConnectRetry(ctx, 1*time.Second)
	waitDuration := time.Since(waitStart)

	if err == nil {
		t.Error("expected context canceled error")
	}

	if waitDuration > 100*time.Millisecond {
		t.Errorf("expected early exit on cancel, waited %v", waitDuration)
	}
}

func TestWaitForConnectRetry_ContextAlreadyCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := waitForConnectRetry(ctx, 1*time.Second)
	if err == nil {
		t.Error("expected context canceled error")
	}
}

func TestConnectToWorker_TimeoutDuringSleep(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "connect-timeout-sleep")

	// Use very short timeout to ensure timeout occurs during sleep
	// The timeout must be shorter than connectRetryInterval (100ms) but long enough
	// for the first dial attempt to complete. Testing multiple times increases
	// the likelihood of hitting the sleep-during-timeout code path.
	for i := 0; i < 5; i++ {
		connectStart := time.Now()
		_, err := ConnectToWorker(socketPath, 10*time.Millisecond)
		connectDuration := time.Since(connectStart)

		if err == nil {
			t.Error("expected error for non-existent socket")
		}

		// Should timeout quickly
		if connectDuration > 150*time.Millisecond {
			t.Errorf("expected to timeout quickly, waited %v", connectDuration)
		}
	}
}

func TestConnectToWorker_TimeoutAfterSleep(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "connect-timeout-after")

	// Use timeout longer than one sleep cycle (100ms) to ensure at least one
	// sleep completes successfully. Try multiple times to increase likelihood
	// of hitting the select case <-ctx.Done() path (line 20-21 in connection.go)
	for i := 0; i < 10; i++ {
		connectStart := time.Now()
		_, err := ConnectToWorker(socketPath, 120*time.Millisecond)
		connectDuration := time.Since(connectStart)

		if err == nil {
			t.Error("expected error for non-existent socket")
		}

		// Should wait for at least one sleep cycle
		if connectDuration < 80*time.Millisecond {
			t.Errorf("iteration %d: expected to wait at least 80ms, waited %v", i, connectDuration)
		}

		if connectDuration > 200*time.Millisecond {
			t.Errorf("iteration %d: expected to timeout around 120ms, waited %v", i, connectDuration)
		}
	}
}
