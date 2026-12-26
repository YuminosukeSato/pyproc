package pyproc

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

func TestMultiplexedTransport(t *testing.T) {
	requireUnixSocket(t)
	t.Run("Concurrent Requests", func(t *testing.T) {
		// Start a test worker
		socketDir := filepath.Join("/tmp", "pyproc")
		_ = os.MkdirAll(socketDir, 0o755)
		socketPath := filepath.Join(socketDir, fmt.Sprintf("mux-%d.sock", time.Now().UnixNano()))
		workerConfig := WorkerConfig{
			ID:           "test-worker",
			SocketPath:   socketPath,
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		}

		logger := NewLogger(LoggingConfig{Level: "debug"})
		worker := NewWorker(workerConfig, logger)

		workerCtx := context.Background()
		if err := worker.Start(workerCtx); err != nil {
			t.Fatalf("Failed to start worker: %v", err)
		}
		defer func() { _ = worker.Stop() }()

		// Create multiplexed transport
		transportConfig := TransportConfig{
			Type:    "multiplexed",
			Address: workerConfig.SocketPath,
			Options: map[string]interface{}{
				"timeout": 5 * time.Second,
			},
		}

		transport := newMultiplexedTransportWithRetry(t, transportConfig, logger, 2*time.Second)
		defer func() { _ = transport.Close() }()

		// Send multiple concurrent requests
		const numRequests = 10
		var calls sync.WaitGroup
		callErrors := make(chan error, numRequests)
		callsReady := make(chan struct{}, numRequests)
		startCalls := make(chan struct{})

		for i := 0; i < numRequests; i++ {
			calls.Add(1)
			go func(inputValue int) {
				defer calls.Done()

				// Create request
				request, err := protocol.NewRequest(0, "predict", map[string]interface{}{
					"value": inputValue,
				})
				if err != nil {
					callErrors <- err
					return
				}

				callsReady <- struct{}{}
				<-startCalls

				// Send request
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()

				response, err := transport.Call(ctx, request)
				if err != nil {
					callErrors <- err
					return
				}

				// Verify response
				if !response.OK {
					callErrors <- response.Error()
					return
				}

				var prediction map[string]interface{}
				if err := response.UnmarshalBody(&prediction); err != nil {
					callErrors <- err
					return
				}

				// Check result
				expectedPrediction := float64(inputValue * 2) // predict doubles the value
				if prediction["result"] != expectedPrediction {
					callErrors <- fmt.Errorf("unexpected result: got %v, want %v", prediction["result"], expectedPrediction)
				}
			}(i)
		}

		for i := 0; i < numRequests; i++ {
			<-callsReady
		}
		close(startCalls)

		// Wait for all requests to complete
		calls.Wait()
		close(callErrors)

		// Check for errors
		for err := range callErrors {
			if err != nil {
				t.Errorf("Request failed: %v", err)
			}
		}
	})

	t.Run("Request Timeout", func(t *testing.T) {
		// Create transport with non-existent socket
		transportConfig := TransportConfig{
			Type:    "multiplexed",
			Address: "/tmp/nonexistent.sock",
			Options: map[string]interface{}{
				"timeout": 100 * time.Millisecond,
			},
		}

		logger := NewLogger(LoggingConfig{Level: "error"})
		_, err := NewMultiplexedTransport(transportConfig, logger)
		if err == nil {
			t.Error("Expected error for non-existent socket")
		}
	})

	t.Run("Large Payload", func(t *testing.T) {
		// Start a test worker
		workerConfig := WorkerConfig{
			ID:           "test-worker-large",
			SocketPath:   "/tmp/test-multiplex-large.sock",
			PythonExec:   "python3",
			WorkerScript: "../../examples/basic/worker.py",
			StartTimeout: 5 * time.Second,
		}

		logger := NewLogger(LoggingConfig{Level: "error"})
		worker := NewWorker(workerConfig, logger)

		ctx := context.Background()
		if err := worker.Start(ctx); err != nil {
			t.Fatalf("Failed to start worker: %v", err)
		}
		defer func() { _ = worker.Stop() }()

		// Give worker time to stabilize
		time.Sleep(100 * time.Millisecond)

		// Create multiplexed transport
		transportConfig := TransportConfig{
			Type:    "multiplexed",
			Address: workerConfig.SocketPath,
		}

		transport, err := NewMultiplexedTransport(transportConfig, logger)
		if err != nil {
			t.Fatalf("Failed to create transport: %v", err)
		}
		defer func() { _ = transport.Close() }()

		// Create large payload
		textPayload := make([]byte, 1024*1024) // 1MB
		for i := range textPayload {
			textPayload[i] = byte(i % 256)
		}

		request, err := protocol.NewRequest(0, "transform_text", map[string]interface{}{
			"text": string(textPayload),
		})
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		// Send request
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		response, err := transport.Call(ctx, request)
		if err != nil {
			t.Fatalf("Request failed: %v", err)
		}

		if !response.OK {
			t.Fatalf("Response not OK: %v", response.Error())
		}
	})
}

func newMultiplexedTransportWithRetry(t *testing.T, transportConfig TransportConfig, logger *Logger, connectTimeout time.Duration) *MultiplexedTransport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()
	for {
		transport, err := NewMultiplexedTransport(transportConfig, logger)
		if err == nil {
			return transport
		}
		if ctx.Err() != nil {
			t.Fatalf("Failed to create transport: %v", err)
		}
		_ = waitForConnectRetry(ctx, 10*time.Millisecond)
	}
}

func TestNewMultiplexedTransport_EmptyAddress(t *testing.T) {
	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: "",
	}
	logger := NewLogger(LoggingConfig{Level: "error"})

	_, err := NewMultiplexedTransport(transportConfig, logger)
	if err == nil {
		t.Error("expected error for empty address")
	}
}

func TestNewMultiplexedTransport_NonExistentSocket(t *testing.T) {
	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: "/tmp/nonexistent-multiplex-12345.sock",
	}
	logger := NewLogger(LoggingConfig{Level: "error"})

	_, err := NewMultiplexedTransport(transportConfig, logger)
	if err == nil {
		t.Error("expected error for non-existent socket")
	}
}

func TestMultiplexedTransport_CallAfterClose(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "mux-call-close")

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
		time.Sleep(100 * time.Millisecond)
		_ = serverConn.Close()
	}()

	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: socketPath,
	}
	logger := NewLogger(LoggingConfig{Level: "error"})

	transport, err := NewMultiplexedTransport(transportConfig, logger)
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}

	_ = transport.Close()

	request, _ := protocol.NewRequest(1, "test", nil)
	_, err = transport.Call(context.Background(), request)
	if err == nil {
		t.Error("expected error when calling after close")
	}
}

func TestMultiplexedTransport_IsHealthy(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "mux-health")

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
		time.Sleep(200 * time.Millisecond)
		_ = serverConn.Close()
	}()

	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: socketPath,
	}
	logger := NewLogger(LoggingConfig{Level: "error"})

	transport, err := NewMultiplexedTransport(transportConfig, logger)
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}

	if !transport.IsHealthy() {
		t.Error("transport should be healthy initially")
	}

	_ = transport.Close()

	if transport.IsHealthy() {
		t.Error("transport should not be healthy after close")
	}
}

func TestMultiplexedTransport_ReadError(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "mux-read-error")

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to create listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	acceptedConnCh := make(chan net.Conn, 1)
	go func() {
		serverConn, err := listener.Accept()
		if err != nil {
			return
		}
		acceptedConnCh <- serverConn
	}()

	transportConfig := TransportConfig{Type: "multiplexed", Address: socketPath}
	logger := NewLogger(LoggingConfig{Level: "error"})

	transport, err := NewMultiplexedTransport(transportConfig, logger)
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}

	serverConn := <-acceptedConnCh
	_ = serverConn.Close()

	time.Sleep(50 * time.Millisecond)

	request, _ := protocol.NewRequest(1, "test", nil)
	_, err = transport.Call(context.Background(), request)
	if err == nil {
		t.Error("expected error after server closed connection")
	}
}

func TestMultiplexedTransport_DoubleClose(t *testing.T) {
	requireUnixSocket(t)
	socketPath := tempSocketPath(t, "mux-dclose")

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

	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: socketPath,
	}
	logger := NewLogger(LoggingConfig{Level: "error"})

	transport, err := NewMultiplexedTransport(transportConfig, logger)
	if err != nil {
		t.Fatalf("failed to create transport: %v", err)
	}

	firstCloseErr := transport.Close()
	secondCloseErr := transport.Close()

	if firstCloseErr != nil {
		t.Errorf("first close should succeed: %v", firstCloseErr)
	}
	if secondCloseErr != nil {
		t.Errorf("second close should succeed (no-op): %v", secondCloseErr)
	}
}

func BenchmarkMultiplexedTransport(b *testing.B) {
	// Start a test worker
	workerConfig := WorkerConfig{
		ID:           "bench-worker",
		SocketPath:   "/tmp/bench-multiplex.sock",
		PythonExec:   "python3",
		WorkerScript: "../../examples/basic/worker.py",
		StartTimeout: 5 * time.Second,
	}

	logger := NewLogger(LoggingConfig{Level: "error"})
	worker := NewWorker(workerConfig, logger)

	workerCtx := context.Background()
	if err := worker.Start(workerCtx); err != nil {
		b.Fatalf("Failed to start worker: %v", err)
	}
	defer func() { _ = worker.Stop() }()

	// Give worker time to stabilize
	time.Sleep(100 * time.Millisecond)

	// Create multiplexed transport
	transportConfig := TransportConfig{
		Type:    "multiplexed",
		Address: workerConfig.SocketPath,
	}

	transport, err := NewMultiplexedTransport(transportConfig, logger)
	if err != nil {
		b.Fatalf("Failed to create transport: %v", err)
	}
	defer func() { _ = transport.Close() }()

	// Create request
	request, _ := protocol.NewRequest(0, "predict", map[string]interface{}{
		"value": 42,
	})

	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
			response, err := transport.Call(ctx, request)
			cancel()

			if err != nil {
				b.Errorf("Request failed: %v", err)
			}
			if response != nil && !response.OK {
				b.Errorf("Response not OK: %v", response.Error())
			}
		}
	})
}
