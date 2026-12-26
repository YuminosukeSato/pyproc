package framing_test

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

// TestGoToPythonCommunication tests actual communication between Go and Python
func TestGoToPythonCommunication(t *testing.T) {
	requireUnixSocket(t)
	// Create a temporary Python worker script
	workerDir := t.TempDir()
	workerScriptPath := filepath.Join(workerDir, "test_worker.py")
	socketPath := filepath.Join(workerDir, "test.sock")

	// Write the test worker script
	workerSource := `
import sys
import os
# Get the absolute path to the worker/python directory
base_dir = os.path.dirname(os.path.abspath(__file__))
for _ in range(5):  # Go up several levels to find the worker directory
    worker_path = os.path.join(base_dir, 'worker', 'python')
    if os.path.exists(worker_path):
        sys.path.insert(0, worker_path)
        break
    base_dir = os.path.dirname(base_dir)

from pyproc_worker import expose, run_worker

@expose
def echo(req):
    """Echo function for testing."""
    return {"message": req.get("message", ""), "echoed": True}

@expose
def add(req):
    """Add two numbers."""
    a = req.get("a", 0)
    b = req.get("b", 0)
    return {"result": a + b}

if __name__ == "__main__":
    run_worker("` + socketPath + `")
`

	if err := os.WriteFile(workerScriptPath, []byte(workerSource), 0644); err != nil {
		t.Fatalf("Failed to write worker script: %v", err)
	}

	// Start the Python worker
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Get the project root
	projectRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("Failed to get project root: %v", err)
	}

	workerCmd := exec.CommandContext(ctx, "python3", workerScriptPath)
	workerCmd.Stdout = os.Stdout
	workerCmd.Stderr = os.Stderr
	workerCmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(projectRoot, "worker/python"))

	if err := workerCmd.Start(); err != nil {
		t.Fatalf("Failed to start Python worker: %v", err)
	}
	defer func() {
		_ = workerCmd.Process.Kill()
		_ = workerCmd.Wait()
	}()

	// Wait for the socket to be available
	for i := 0; i < 50; i++ {
		if _, err := os.Stat(socketPath); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	// Connect to the Python worker
	workerConn, err := net.Dial("unix", socketPath)
	if err != nil {
		t.Fatalf("Failed to connect to worker: %v", err)
	}
	defer func() { _ = workerConn.Close() }()

	framer := framing.NewFramer(workerConn)

	// Test 1: Echo function
	t.Run("Echo", func(t *testing.T) {
		request, err := protocol.NewRequest(1, "echo", map[string]interface{}{
			"message": "Hello from Go!",
		})
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		// Send request
		encodedRequest, err := request.Marshal()
		if err != nil {
			t.Fatalf("Failed to marshal request: %v", err)
		}

		if err := framer.WriteMessage(encodedRequest); err != nil {
			t.Fatalf("Failed to write message: %v", err)
		}

		// Read response
		encodedResponse, err := framer.ReadMessage()
		if err != nil {
			t.Fatalf("Failed to read response: %v", err)
		}

		var response protocol.Response
		if err := response.Unmarshal(encodedResponse); err != nil {
			t.Fatalf("Failed to unmarshal response: %v", err)
		}

		if !response.OK {
			t.Errorf("Response not OK: %s", response.ErrorMsg)
		}

		var responseBody map[string]interface{}
		if err := response.UnmarshalBody(&responseBody); err != nil {
			t.Fatalf("Failed to unmarshal body: %v", err)
		}

		if responseBody["message"] != "Hello from Go!" {
			t.Errorf("Unexpected message: %v", responseBody["message"])
		}
		if responseBody["echoed"] != true {
			t.Errorf("Expected echoed=true")
		}
	})

	// Test 2: Add function
	t.Run("Add", func(t *testing.T) {
		request, err := protocol.NewRequest(2, "add", map[string]interface{}{
			"a": 10,
			"b": 32,
		})
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		// Send request
		encodedRequest, err := request.Marshal()
		if err != nil {
			t.Fatalf("Failed to marshal request: %v", err)
		}

		if err := framer.WriteMessage(encodedRequest); err != nil {
			t.Fatalf("Failed to write message: %v", err)
		}

		// Read response
		encodedResponse, err := framer.ReadMessage()
		if err != nil {
			t.Fatalf("Failed to read response: %v", err)
		}

		var response protocol.Response
		if err := response.Unmarshal(encodedResponse); err != nil {
			t.Fatalf("Failed to unmarshal response: %v", err)
		}

		if !response.OK {
			t.Errorf("Response not OK: %s", response.ErrorMsg)
		}

		var responseBody map[string]interface{}
		if err := response.UnmarshalBody(&responseBody); err != nil {
			t.Fatalf("Failed to unmarshal body: %v", err)
		}

		// JSON unmarshals numbers as float64
		if responseBody["result"].(float64) != 42 {
			t.Errorf("Expected 42, got %v", responseBody["result"])
		}
	})

	// Test 3: Non-existent method
	t.Run("NonExistentMethod", func(t *testing.T) {
		request, err := protocol.NewRequest(3, "nonexistent", map[string]interface{}{})
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		// Send request
		encodedRequest, err := request.Marshal()
		if err != nil {
			t.Fatalf("Failed to marshal request: %v", err)
		}

		if err := framer.WriteMessage(encodedRequest); err != nil {
			t.Fatalf("Failed to write message: %v", err)
		}

		// Read response
		encodedResponse, err := framer.ReadMessage()
		if err != nil {
			t.Fatalf("Failed to read response: %v", err)
		}

		var response protocol.Response
		if err := response.Unmarshal(encodedResponse); err != nil {
			t.Fatalf("Failed to unmarshal response: %v", err)
		}

		if response.OK {
			t.Error("Expected error response for non-existent method")
		}
		if response.ErrorMsg == "" {
			t.Error("Expected error message")
		}
	})

	// Test 4: Health check (built-in method)
	t.Run("Health", func(t *testing.T) {
		request, err := protocol.NewRequest(4, "health", map[string]interface{}{})
		if err != nil {
			t.Fatalf("Failed to create request: %v", err)
		}

		// Send request
		encodedRequest, err := request.Marshal()
		if err != nil {
			t.Fatalf("Failed to marshal request: %v", err)
		}

		if err := framer.WriteMessage(encodedRequest); err != nil {
			t.Fatalf("Failed to write message: %v", err)
		}

		// Read response
		encodedResponse, err := framer.ReadMessage()
		if err != nil {
			t.Fatalf("Failed to read response: %v", err)
		}

		var response protocol.Response
		if err := response.Unmarshal(encodedResponse); err != nil {
			t.Fatalf("Failed to unmarshal response: %v", err)
		}

		if !response.OK {
			t.Errorf("Health check failed: %s", response.ErrorMsg)
		}

		var responseBody map[string]interface{}
		if err := response.UnmarshalBody(&responseBody); err != nil {
			t.Fatalf("Failed to unmarshal body: %v", err)
		}

		if responseBody["status"] != "healthy" {
			t.Errorf("Expected healthy status, got %v", responseBody["status"])
		}
		if _, ok := responseBody["pid"]; !ok {
			t.Error("Expected pid in health response")
		}
	})
}

// TestMultipleRequests tests sending multiple requests over the same connection
func TestMultipleRequests(t *testing.T) {
	requireUnixSocket(t)
	// Skip if Python is not available
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("Python3 not available")
	}

	// Setup similar to TestGoToPythonCommunication
	workerDir := t.TempDir()
	workerScriptPath := filepath.Join(workerDir, "test_worker.py")
	socketPath := filepath.Join(workerDir, "test.sock")

	workerSource := `
import sys
import os
sys.path.insert(0, os.path.join(os.path.dirname(__file__), '../../worker/python'))

from pyproc_worker import expose, run_worker

@expose
def counter(req):
    """Increment a counter."""
    return {"value": req.get("value", 0) + 1}

if __name__ == "__main__":
    run_worker("` + socketPath + `")
`

	if err := os.WriteFile(workerScriptPath, []byte(workerSource), 0644); err != nil {
		t.Fatalf("Failed to write worker script: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Get the project root
	projectRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("Failed to get project root: %v", err)
	}

	workerCmd := exec.CommandContext(ctx, "python3", workerScriptPath)
	workerCmd.Stdout = os.Stdout
	workerCmd.Stderr = os.Stderr
	workerCmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(projectRoot, "worker/python"))

	if err := workerCmd.Start(); err != nil {
		t.Fatalf("Failed to start Python worker: %v", err)
	}
	defer func() {
		_ = workerCmd.Process.Kill()
		_ = workerCmd.Wait()
	}()

	// Wait for socket with shorter interval and longer timeout
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(socketPath); err == nil {
			// Give it a bit more time to fully initialize
			time.Sleep(100 * time.Millisecond)
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Retry connection to handle timing issues in CI
	var workerConn net.Conn
	for dialAttempt := 0; dialAttempt < 10; dialAttempt++ {
		workerConn, err = net.Dial("unix", socketPath)
		if err == nil {
			break
		}
		if dialAttempt < 9 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if err != nil {
		t.Fatalf("Failed to connect to worker after retries: %v", err)
	}
	defer func() { _ = workerConn.Close() }()

	framer := framing.NewFramer(workerConn)

	// Send multiple requests
	for requestIndex := 0; requestIndex < 10; requestIndex++ {
		request, err := protocol.NewRequest(uint64(requestIndex), "counter", map[string]interface{}{
			"value": requestIndex,
		})
		if err != nil {
			t.Fatalf("Failed to create request %d: %v", requestIndex, err)
		}

		// Send request
		encodedRequest, err := request.Marshal()
		if err != nil {
			t.Fatalf("Failed to marshal request %d: %v", requestIndex, err)
		}

		if err := framer.WriteMessage(encodedRequest); err != nil {
			t.Fatalf("Failed to write message %d: %v", requestIndex, err)
		}

		// Read response
		encodedResponse, err := framer.ReadMessage()
		if err != nil {
			t.Fatalf("Failed to read response %d: %v", requestIndex, err)
		}

		var response protocol.Response
		if err := response.Unmarshal(encodedResponse); err != nil {
			t.Fatalf("Failed to unmarshal response %d: %v", requestIndex, err)
		}

		if !response.OK {
			t.Errorf("Response %d not OK: %s", requestIndex, response.ErrorMsg)
		}

		var responseBody map[string]interface{}
		if err := response.UnmarshalBody(&responseBody); err != nil {
			t.Fatalf("Failed to unmarshal body %d: %v", requestIndex, err)
		}

		expectedCounter := float64(requestIndex + 1)
		if responseBody["value"].(float64) != expectedCounter {
			t.Errorf("Request %d: expected value %v, got %v", requestIndex, expectedCounter, responseBody["value"])
		}

		// Verify response ID matches request ID
		if response.ID != uint64(requestIndex) {
			t.Errorf("Request %d: response ID mismatch, got %d", requestIndex, response.ID)
		}
	}
}
