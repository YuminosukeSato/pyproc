package bench

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	rpc_clients "github.com/YuminosukeSato/pyproc/bench/rpc_clients"
)

// Global variables for Python server processes
var (
	rpcServerProcesses map[string]*exec.Cmd
	rpcServersMu       sync.Mutex
)

// TestMain sets up and tears down Python RPC servers
func TestMain(m *testing.M) {
	// Setup Python servers
	if err := startPythonServers(); err != nil {
		fmt.Printf("Failed to start Python servers: %v\n", err)
		os.Exit(1)
	}

	// Run tests
	exitCode := m.Run()

	// Cleanup
	stopPythonServers()

	os.Exit(exitCode)
}

// startPythonServers starts all Python RPC server processes
func startPythonServers() error {
	rpcServerProcesses = make(map[string]*exec.Cmd)

	// Get the project root directory
	projectRoot := getProjectRoot()
	serverScriptsDir := filepath.Join(projectRoot, "bench", "python_servers")

	// Define server configurations
	serverConfigs := []struct {
		protocolName string
		script       string
		socketPath   string
	}{
		{"jsonrpc", "jsonrpc_server.py", "/tmp/bench-jsonrpc.sock"},
		{"xmlrpc", "xmlrpc_server.py", "/tmp/bench-xmlrpc.sock"},
		{"msgpack", "msgpack_server.py", "/tmp/bench-msgpack.sock"},
	}

	// Start each server
	for _, serverConfig := range serverConfigs {
		scriptPath := filepath.Join(serverScriptsDir, serverConfig.script)

		// Check if script exists
		if _, err := os.Stat(scriptPath); os.IsNotExist(err) {
			// Create a simple test script if it doesn't exist
			// This is for testing purposes only
			continue
		}

		serverCmd := exec.Command("python3", scriptPath, serverConfig.socketPath)
		serverCmd.Dir = serverScriptsDir

		// Set Python path to include the servers directory
		serverCmd.Env = append(os.Environ(),
			fmt.Sprintf("PYTHONPATH=%s:%s", serverScriptsDir, os.Getenv("PYTHONPATH")))

		// Start the server
		if err := serverCmd.Start(); err != nil {
			return fmt.Errorf("failed to start %s server: %w", serverConfig.protocolName, err)
		}

		rpcServerProcesses[serverConfig.protocolName] = serverCmd

		// Give server time to start
		time.Sleep(500 * time.Millisecond)
	}

	return nil
}

// stopPythonServers stops all Python RPC server processes
func stopPythonServers() {
	rpcServersMu.Lock()
	defer rpcServersMu.Unlock()

	for protocolName, serverCmd := range rpcServerProcesses {
		if serverCmd != nil && serverCmd.Process != nil {
			// Try graceful shutdown first
			_ = serverCmd.Process.Signal(os.Interrupt)

			// Wait a bit for graceful shutdown
			processExited := make(chan error, 1)
			go func() {
				processExited <- serverCmd.Wait()
			}()

			select {
			case <-processExited:
				// Process exited gracefully
			case <-time.After(2 * time.Second):
				// Force kill if not exited
				_ = serverCmd.Process.Kill()
			}

			fmt.Printf("Stopped %s server\n", protocolName)
		}
	}

	// Clean up socket files
	socketPaths := []string{
		"/tmp/bench-jsonrpc.sock",
		"/tmp/bench-xmlrpc.sock",
		"/tmp/bench-msgpack.sock",
		"/tmp/bench-pyproc.sock",
	}

	for _, socketPath := range socketPaths {
		_ = os.Remove(socketPath)
	}
}

// getProjectRoot returns the project root directory
func getProjectRoot() string {
	// Get the directory of the current file
	_, sourceFile, _, _ := runtime.Caller(0)
	dir := filepath.Dir(sourceFile)

	// Go up to the project root (assuming we're in bench/)
	return filepath.Dir(dir)
}

// BenchmarkRPCProtocols compares different RPC protocols
func BenchmarkRPCProtocols(b *testing.B) {
	// Create clients for each protocol
	protocols := []struct {
		protocolName string
		client       rpc_clients.RPCClient
		socketPath   string
	}{
		{
			protocolName: "pyproc",
			client:       rpc_clients.NewPyprocClient("python3", "../examples/basic/worker.py"),
			socketPath:   "/tmp/bench-pyproc.sock",
		},
		{
			protocolName: "json-rpc",
			client:       rpc_clients.NewJSONRPCClient(),
			socketPath:   "/tmp/bench-jsonrpc.sock",
		},
		{
			protocolName: "xml-rpc",
			client:       rpc_clients.NewXMLRPCClient(),
			socketPath:   "/tmp/bench-xmlrpc.sock",
		},
		{
			protocolName: "msgpack-rpc",
			client:       rpc_clients.NewMsgpackRPCClient(),
			socketPath:   "/tmp/bench-msgpack.sock",
		},
	}

	// Test with different payload sizes
	payloads := []rpc_clients.TestPayload{
		rpc_clients.SmallPayload(),
		rpc_clients.MediumPayload(),
		rpc_clients.LargePayload(),
	}

	// Run benchmarks for each combination
	for _, clientConfig := range protocols {
		for _, payload := range payloads {
			benchmarkName := fmt.Sprintf("%s/%s", clientConfig.protocolName, payload.Size)

			b.Run(benchmarkName, func(b *testing.B) {
				// Connect to server
				err := clientConfig.client.Connect(clientConfig.socketPath)
				if err != nil {
					b.Skipf("Failed to connect to %s: %v", clientConfig.protocolName, err)
					return
				}
				defer func() { _ = clientConfig.client.Close() }()

				// Warmup
				ctx := context.Background()
				for i := 0; i < 100; i++ {
					var rpcResult map[string]interface{}
					_ = clientConfig.client.Call(ctx, payload.Method, payload.Data, &rpcResult)
				}

				// Reset timer after warmup
				b.ResetTimer()

				// Run benchmark
				for i := 0; i < b.N; i++ {
					var rpcResult map[string]interface{}
					if err := clientConfig.client.Call(ctx, payload.Method, payload.Data, &rpcResult); err != nil {
						b.Fatalf("Call failed: %v", err)
					}
				}

				// Report additional metrics
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
			})
		}
	}
}

// BenchmarkRPCLatency measures latency percentiles for each protocol
func BenchmarkRPCLatency(b *testing.B) {
	protocols := []struct {
		protocolName string
		client       rpc_clients.RPCClient
		socketPath   string
	}{
		{
			protocolName: "pyproc",
			client:       rpc_clients.NewPyprocClient("python3", "../examples/basic/worker.py"),
			socketPath:   "/tmp/bench-pyproc.sock",
		},
		{
			protocolName: "json-rpc",
			client:       rpc_clients.NewJSONRPCClient(),
			socketPath:   "/tmp/bench-jsonrpc.sock",
		},
		{
			protocolName: "msgpack-rpc",
			client:       rpc_clients.NewMsgpackRPCClient(),
			socketPath:   "/tmp/bench-msgpack.sock",
		},
	}

	payload := rpc_clients.SmallPayload()

	for _, clientConfig := range protocols {
		b.Run(clientConfig.protocolName, func(b *testing.B) {
			// Connect to server
			err := clientConfig.client.Connect(clientConfig.socketPath)
			if err != nil {
				b.Skipf("Failed to connect to %s: %v", clientConfig.protocolName, err)
				return
			}
			defer func() { _ = clientConfig.client.Close() }()

			// Warmup
			ctx := context.Background()
			for i := 0; i < 100; i++ {
				var rpcResult map[string]interface{}
				_ = clientConfig.client.Call(ctx, payload.Method, payload.Data, &rpcResult)
			}

			// Collect latency measurements
			callLatencies := make([]time.Duration, b.N)
			b.ResetTimer()

			for i := 0; i < b.N; i++ {
				callStart := time.Now()
				var rpcResult map[string]interface{}
				if err := clientConfig.client.Call(ctx, payload.Method, payload.Data, &rpcResult); err != nil {
					b.Fatalf("Call failed: %v", err)
				}
				callLatencies[i] = time.Since(callStart)
			}

			// Calculate percentiles
			sort.Slice(callLatencies, func(i, j int) bool {
				return callLatencies[i] < callLatencies[j]
			})

			p50 := callLatencies[len(callLatencies)*50/100]
			p95 := callLatencies[len(callLatencies)*95/100]
			p99 := callLatencies[len(callLatencies)*99/100]

			// Report metrics
			b.ReportMetric(float64(p50.Microseconds()), "p50_μs")
			b.ReportMetric(float64(p95.Microseconds()), "p95_μs")
			b.ReportMetric(float64(p99.Microseconds()), "p99_μs")
		})
	}
}

// BenchmarkRPCParallel tests parallel request handling
func BenchmarkRPCParallel(b *testing.B) {
	protocols := []struct {
		protocolName string
		client       func() rpc_clients.RPCClient
		socketPath   string
	}{
		{
			protocolName: "pyproc",
			client: func() rpc_clients.RPCClient {
				return rpc_clients.NewPyprocClient("python3", "../examples/basic/worker.py")
			},
			socketPath: "/tmp/bench-pyproc.sock",
		},
		{
			protocolName: "json-rpc",
			client: func() rpc_clients.RPCClient {
				return rpc_clients.NewJSONRPCClient()
			},
			socketPath: "/tmp/bench-jsonrpc.sock",
		},
	}

	payload := rpc_clients.SmallPayload()

	for _, clientConfig := range protocols {
		b.Run(clientConfig.protocolName, func(b *testing.B) {
			// Create a client for testing connection
			probeClient := clientConfig.client()
			if err := probeClient.Connect(clientConfig.socketPath); err != nil {
				b.Skipf("Failed to connect to %s: %v", clientConfig.protocolName, err)
				return
			}
			_ = probeClient.Close()

			b.ResetTimer()

			b.RunParallel(func(pb *testing.PB) {
				// Each goroutine gets its own client
				client := clientConfig.client()
				if err := client.Connect(clientConfig.socketPath); err != nil {
					b.Fatalf("Failed to connect: %v", err)
				}
				defer func() { _ = client.Close() }()

				ctx := context.Background()
				var rpcResult map[string]interface{}

				for pb.Next() {
					if err := client.Call(ctx, payload.Method, payload.Data, &rpcResult); err != nil {
						b.Fatalf("Call failed: %v", err)
					}
				}
			})

			// Report throughput
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
		})
	}
}
