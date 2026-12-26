// Package main provides a basic example of using pyproc.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

func main() {
	// Create logger
	logger := pyproc.NewLogger(pyproc.LoggingConfig{
		Level:        "info",
		Format:       "text",
		TraceEnabled: true,
	})

	// Get the worker script path relative to the repo root
	workerScript, err := filepath.Abs(filepath.Join("examples", "basic", "worker.py"))
	if err != nil {
		log.Fatal(err)
	}

	// Socket path
	socketPath := "/tmp/pyproc-example.sock"

	// Create worker configuration
	workerConfig := pyproc.WorkerConfig{
		ID:           "example-worker",
		SocketPath:   socketPath,
		PythonExec:   "python3",
		WorkerScript: workerScript,
		StartTimeout: 10 * time.Second,
	}

	// Create and start worker
	ctx := context.Background()
	worker := pyproc.NewWorker(workerConfig, logger)

	fmt.Println("Starting Python worker...")
	if err := worker.Start(ctx); err != nil {
		log.Fatalf("Failed to start worker: %v", err)
	}
	defer func() {
		fmt.Println("\nStopping worker...")
		_ = worker.Stop()
	}()

	fmt.Printf("Worker started (PID: %d)\n\n", worker.GetPID())

	// Connect to the worker
	workerConn, err := pyproc.ConnectToWorker(socketPath, 5*time.Second)
	if err != nil {
		log.Fatalf("Failed to connect to worker: %v", err)
	}
	defer func() { _ = workerConn.Close() }()

	framer := framing.NewFramer(workerConn)

	// Example 1: Simple prediction
	fmt.Println("=== Example 1: Simple Prediction ===")
	if err := callPredict(framer, 42); err != nil {
		log.Printf("Predict failed: %v", err)
	}

	// Example 2: Batch processing
	fmt.Println("\n=== Example 2: Batch Processing ===")
	if err := callBatchProcess(framer, []int{1, 2, 3, 4, 5}); err != nil {
		log.Printf("Batch process failed: %v", err)
	}

	// Example 3: Text transformation
	fmt.Println("\n=== Example 3: Text Transformation ===")
	if err := callTextTransform(framer, "Hello PyProc!", "upper"); err != nil {
		log.Printf("Text transform failed: %v", err)
	}
	if err := callTextTransform(framer, "Hello PyProc!", "reverse"); err != nil {
		log.Printf("Text transform failed: %v", err)
	}

	// Example 4: Compute statistics
	fmt.Println("\n=== Example 4: Compute Statistics ===")
	if err := callComputeStats(framer, []float64{1.5, 2.5, 3.5, 4.5, 5.5}); err != nil {
		log.Printf("Compute stats failed: %v", err)
	}

	// Example 5: Health check
	fmt.Println("\n=== Example 5: Health Check ===")
	if err := callHealth(framer); err != nil {
		log.Printf("Health check failed: %v", err)
	}

	fmt.Println("\n✅ All examples completed successfully!")
}

func callPredict(framer *framing.Framer, value int) error {
	request, err := protocol.NewRequest(1, "predict", map[string]interface{}{
		"value": value,
	})
	if err != nil {
		return err
	}

	// Send request
	encodedRequest, _ := request.Marshal()
	if err := framer.WriteMessage(encodedRequest); err != nil {
		return err
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		return err
	}

	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return err
	}

	if !response.OK {
		return fmt.Errorf("error from Python: %s", response.ErrorMsg)
	}

	var prediction map[string]interface{}
	if err := response.UnmarshalBody(&prediction); err != nil {
		return err
	}

	fmt.Printf("Input: %d\n", value)
	fmt.Printf("Result: %.0f (model: %s, confidence: %.2f)\n",
		prediction["result"], prediction["model"], prediction["confidence"])
	return nil
}

func callBatchProcess(framer *framing.Framer, values []int) error {
	request, err := protocol.NewRequest(2, "process_batch", map[string]interface{}{
		"values": values,
	})
	if err != nil {
		return err
	}

	// Send request
	encodedRequest, _ := request.Marshal()
	if err := framer.WriteMessage(encodedRequest); err != nil {
		return err
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		return err
	}

	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return err
	}

	if !response.OK {
		return fmt.Errorf("error from Python: %s", response.ErrorMsg)
	}

	var batchResult map[string]interface{}
	if err := response.UnmarshalBody(&batchResult); err != nil {
		return err
	}

	fmt.Printf("Input values: %v\n", values)
	fmt.Printf("Processed results: %v\n", batchResult["results"])
	fmt.Printf("Count: %.0f, Sum: %.0f\n", batchResult["count"], batchResult["sum"])
	return nil
}

func callTextTransform(framer *framing.Framer, text, operation string) error {
	request, err := protocol.NewRequest(3, "transform_text", map[string]interface{}{
		"text":      text,
		"operation": operation,
	})
	if err != nil {
		return err
	}

	// Send request
	encodedRequest, _ := request.Marshal()
	if err := framer.WriteMessage(encodedRequest); err != nil {
		return err
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		return err
	}

	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return err
	}

	if !response.OK {
		return fmt.Errorf("error from Python: %s", response.ErrorMsg)
	}

	var transformedText map[string]interface{}
	if err := response.UnmarshalBody(&transformedText); err != nil {
		return err
	}

	fmt.Printf("Operation: %s\n", operation)
	fmt.Printf("Original: %s\n", transformedText["original"])
	fmt.Printf("Transformed: %s\n", transformedText["transformed"])
	return nil
}

func callComputeStats(framer *framing.Framer, numbers []float64) error {
	request, err := protocol.NewRequest(4, "compute_stats", map[string]interface{}{
		"numbers": numbers,
	})
	if err != nil {
		return err
	}

	// Send request
	encodedRequest, _ := request.Marshal()
	if err := framer.WriteMessage(encodedRequest); err != nil {
		return err
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		return err
	}

	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return err
	}

	if !response.OK {
		return fmt.Errorf("error from Python: %s", response.ErrorMsg)
	}

	var statistics map[string]interface{}
	if err := response.UnmarshalBody(&statistics); err != nil {
		return err
	}

	fmt.Printf("Numbers: %v\n", numbers)
	fmt.Printf("Statistics:\n")
	fmt.Printf("  Count: %.0f\n", statistics["count"])
	fmt.Printf("  Mean: %.2f\n", statistics["mean"])
	fmt.Printf("  Min: %.2f\n", statistics["min"])
	fmt.Printf("  Max: %.2f\n", statistics["max"])
	fmt.Printf("  Sum: %.2f\n", statistics["sum"])
	return nil
}

func callHealth(framer *framing.Framer) error {
	request, err := protocol.NewRequest(5, "health", map[string]interface{}{})
	if err != nil {
		return err
	}

	// Send request
	encodedRequest, _ := request.Marshal()
	if err := framer.WriteMessage(encodedRequest); err != nil {
		return err
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		return err
	}

	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		return err
	}

	if !response.OK {
		return fmt.Errorf("error from Python: %s", response.ErrorMsg)
	}

	var workerHealth map[string]interface{}
	if err := response.UnmarshalBody(&workerHealth); err != nil {
		return err
	}

	healthJSON, _ := json.MarshalIndent(workerHealth, "", "  ")
	fmt.Printf("Health check response:\n%s\n", healthJSON)
	return nil
}
