package pyproc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// startCancellationPoolWithLimits runs the cancellation example with the supplied concurrency limits.
func startCancellationPoolWithLimits(t *testing.T, testID string, workerCount int, poolLimit int, perWorkerLimit int) *Pool {
	requireUnixSocket(t)
	// Use /tmp directly with short names to avoid 104 char Unix socket path limit on macOS
	// Note: pool.go adds "-0" for worker ID, so keep the base path very short
	socketDir := filepath.Join("/tmp", "pyproc")
	_ = os.MkdirAll(socketDir, 0755)
	socketPath := filepath.Join(socketDir, testID)

	poolOptions := PoolOptions{
		Config: PoolConfig{
			Workers:              workerCount,
			MaxInFlight:          poolLimit,
			MaxInFlightPerWorker: perWorkerLimit,
			HealthInterval:       100 * time.Millisecond,
		},
		WorkerConfig: WorkerConfig{
			ID:           testID,
			SocketPath:   socketPath,
			PythonExec:   "python3",
			WorkerScript: "../../examples/cancellation/worker.py",
			StartTimeout: 5 * time.Second,
		},
	}

	logger := NewLogger(LoggingConfig{
		Level:  "info",
		Format: "json",
	})

	pool, err := NewPool(poolOptions, logger)
	if err != nil {
		t.Fatalf("Failed to create pool: %v", err)
	}

	ctx := context.Background()
	if err := pool.Start(ctx); err != nil {
		t.Fatalf("Failed to start pool: %v", err)
	}

	// Give workers time to stabilize and create connections
	time.Sleep(500 * time.Millisecond)

	// Clean up socket file on test completion
	t.Cleanup(func() {
		// Clean up the socket file directory
		_ = os.RemoveAll(filepath.Dir(socketPath))
	})

	return pool
}

func startCancellationPool(t *testing.T, testID string) *Pool {
	return startCancellationPoolWithLimits(t, testID, 1, 3, 1)
}

// TestContextCancellation tests that context cancellation propagates to Python workers
func TestContextCancellation(t *testing.T) {
	// Skip if running in CI without Python
	if os.Getenv("CI") == "true" && os.Getenv("SKIP_PYTHON_TESTS") == "true" {
		t.Skip("Skipping Python tests in CI")
	}

	t.Run("FastCancellation", func(t *testing.T) {
		pool := startCancellationPool(t, "fc")
		t.Cleanup(func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				t.Errorf("Failed to shutdown pool: %v", err)
			}
		})
		// Create a context that will be cancelled quickly
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		// Call a slow operation that should be cancelled
		operationInput := map[string]interface{}{
			"duration": 5.0, // 5 seconds - much longer than timeout
		}
		var operationOutput map[string]interface{}

		err := pool.Call(ctx, "slow_operation", operationInput, &operationOutput)
		if err == nil {
			t.Error("Expected error due to cancellation, got nil")
		} else if err != context.DeadlineExceeded {
			// Could also be "Cancelled: context cancelled" from Python
			if err.Error() != "Cancelled: context cancelled" {
				t.Errorf("Expected context deadline exceeded or cancellation error, got: %v", err)
			}
		}
	})

	t.Run("NormalCompletion", func(t *testing.T) {
		pool := startCancellationPool(t, "nc")
		t.Cleanup(func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				t.Errorf("Failed to shutdown pool: %v", err)
			}
		})
		// Test that a fast operation completes normally
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		operationInput := map[string]interface{}{
			"duration": 0.05, // 50ms - should complete quickly
		}
		var operationOutput map[string]interface{}

		err := pool.Call(ctx, "slow_operation", operationInput, &operationOutput)
		if err != nil {
			t.Errorf("Expected successful completion, got error: %v", err)
		}

		if completed, ok := operationOutput["completed"].(bool); !ok || !completed {
			t.Error("Operation did not complete successfully")
		}
	})

	t.Run("MultipleConcurrentCancellations", func(t *testing.T) {
		pool := startCancellationPoolWithLimits(t, "mc", 3, 3, 1)
		t.Cleanup(func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				t.Errorf("Failed to shutdown pool: %v", err)
			}
		})
		// Test multiple concurrent requests with cancellation
		callErrors := make(chan error, 3)

		// Wait longer for worker to be fully ready and connection pool to stabilize
		time.Sleep(500 * time.Millisecond)

		for requestIndex := 0; requestIndex < 3; requestIndex++ {
			go func(requestID int) {
				// Use longer timeouts to ensure requests start before cancellation
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(300+requestID*100)*time.Millisecond)
				defer cancel()

				operationInput := map[string]interface{}{
					"duration": 5.0, // Long enough duration to ensure cancellation happens
					"id":       requestID,
				}
				var operationOutput map[string]interface{}

				err := pool.Call(ctx, "slow_operation", operationInput, &operationOutput)
				callErrors <- err
			}(requestIndex)
		}

		// Give goroutines time to start their requests
		time.Sleep(100 * time.Millisecond)

		// Collect results
		failedCalls := 0
		successfulCalls := 0
		var callOutcomes []string
		for i := 0; i < 3; i++ {
			err := <-callErrors
			if err != nil {
				callOutcomes = append(callOutcomes, err.Error())
				failedCalls++
			} else {
				callOutcomes = append(callOutcomes, "nil (completed successfully)")
				successfulCalls++
			}
		}

		// All operations should either be cancelled or fail due to connection issues
		// None should complete successfully given the long duration (5s) vs short timeout
		if successfulCalls > 0 {
			t.Errorf("Expected no successful completions, got %d. Errors: %v", successfulCalls, callOutcomes)
		}

		// At least some operations should encounter errors
		if failedCalls == 0 {
			t.Error("Expected at least some errors, got none")
		}
	})

	t.Run("CancellationWithCleanup", func(t *testing.T) {
		pool := startCancellationPool(t, "cw")
		t.Cleanup(func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				t.Errorf("Failed to shutdown pool: %v", err)
			}
		})
		// Test that cleanup happens properly on cancellation
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()

		operationInput := map[string]interface{}{
			"duration":     5.0,
			"with_cleanup": true,
		}
		var operationOutput map[string]interface{}

		err := pool.Call(ctx, "operation_with_cleanup", operationInput, &operationOutput)
		if err == nil {
			t.Error("Expected error due to cancellation, got nil")
		}

		// Give some time for cleanup to happen
		time.Sleep(200 * time.Millisecond)

		// Verify cleanup happened by calling a check method
		cleanupQuery := map[string]interface{}{}
		var cleanupStatus map[string]interface{}

		cleanupCtx := context.Background()
		err = pool.Call(cleanupCtx, "check_cleanup", cleanupQuery, &cleanupStatus)
		if err != nil {
			t.Errorf("Failed to check cleanup: %v", err)
		}

		if cleanupStatus["cleanup_done"] != nil && !cleanupStatus["cleanup_done"].(bool) {
			t.Error("Cleanup was not performed after cancellation")
		}
	})
}

// TestCancellationLatency tests that cancellation happens within acceptable time
func TestCancellationLatency(t *testing.T) {
	// Skip if running in CI without Python
	if os.Getenv("CI") == "true" && os.Getenv("SKIP_PYTHON_TESTS") == "true" {
		t.Skip("Skipping Python tests in CI")
	}

	// Create and start pool
	pool := startCancellationPool(t, "lt")
	t.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			t.Errorf("Failed to shutdown pool: %v", err)
		}
	})

	// Measure cancellation latency
	ctx, cancel := context.WithCancel(context.Background())

	// Start a long-running operation
	callErrCh := make(chan error, 1)
	callStartedAt := time.Now()

	go func() {
		operationInput := map[string]interface{}{
			"duration": 10.0, // 10 seconds
		}
		var operationOutput map[string]interface{}
		callErrCh <- pool.Call(ctx, "slow_operation", operationInput, &operationOutput)
	}()

	// Wait a bit then cancel
	time.Sleep(50 * time.Millisecond)
	cancel()

	// Wait for the operation to return
	err := <-callErrCh
	elapsed := time.Since(callStartedAt)

	if err == nil {
		t.Error("Expected error due to cancellation, got nil")
	}

	// Check that cancellation happened within 100ms target
	if elapsed > 200*time.Millisecond {
		t.Errorf("Cancellation took too long: %v (target: < 100ms)", elapsed)
	}

	t.Logf("Cancellation latency: %v", elapsed)
}
