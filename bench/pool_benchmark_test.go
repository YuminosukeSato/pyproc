package bench

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

// BenchmarkSingleWorker measures a pool with one worker and one in-flight call.
func BenchmarkSingleWorker(b *testing.B) {
	benchmarkPredictions(b, 1, 1)
}

// BenchmarkPool benchmarks the pool with multiple workers.
func BenchmarkPool(b *testing.B) {
	for _, workerCount := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("workers=%d", workerCount), func(b *testing.B) {
			benchmarkPredictions(b, workerCount, 10)
		})
	}
}

func benchmarkPredictions(b *testing.B, workerCount, maxInFlight int) {
	predict := newPredictionCall(benchmarkPool(b, workerCount, maxInFlight))
	for b.Loop() {
		if err := predict(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
}

// BenchmarkPoolParallel benchmarks parallel requests to the pool.
func BenchmarkPoolParallel(b *testing.B) {
	for _, workerCount := range []int{2, 4, 8} {
		b.Run(fmt.Sprintf("workers=%d", workerCount), func(b *testing.B) {
			pool := benchmarkPool(b, workerCount, 20)
			benchmarkParallelCalls(b, newPredictionCall(pool))
		})
	}
}

// BenchmarkPoolThroughput measures throughput with various payloads.
func BenchmarkPoolThroughput(b *testing.B) {
	for _, workload := range []struct {
		name    string
		newCall func(*pyproc.Pool) func() error
	}{
		{"small_payload", newPredictionCall},
		{"medium_payload", newBatchCall},
		{"large_payload", newStatsCall},
	} {
		b.Run(workload.name, func(b *testing.B) {
			pool := benchmarkPool(b, 4, 10)
			benchmarkParallelCalls(b, workload.newCall(pool))
		})
	}
}

func benchmarkParallelCalls(b *testing.B, callWorker func() error) {
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := callWorker(); err != nil {
				// FailNow may only run in the benchmark's own goroutine.
				b.Error(err)
				return
			}
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
}

// BenchmarkPoolLatency reports percentiles for the same workload as CI.
func BenchmarkPoolLatency(b *testing.B) {
	benchmarkPredictionLatency(b)
}

// Each call gets a fresh response so a missing result cannot reuse a prior one.
func newPredictionCall(pool *pyproc.Pool) func() error {
	predictionRequest := map[string]any{"value": 42}
	return func() error {
		var predictionResponse map[string]any
		if err := pool.Call(context.Background(), "predict", predictionRequest, &predictionResponse); err != nil {
			return fmt.Errorf("predict: %w", err)
		}
		if predictionResponse["result"] != float64(84) {
			return fmt.Errorf("predict result = %v, want 84", predictionResponse["result"])
		}
		return nil
	}
}

func newBatchCall(pool *pyproc.Pool) func() error {
	batchRequest := map[string]any{"values": makeBenchmarkNumbers(10)}
	doubledValues := []int{2, 4, 6, 8, 10, 12, 14, 16, 18, 20}
	return func() error {
		var batchResponse struct {
			Results []int `json:"results"`
			Count   int   `json:"count"`
			Sum     int   `json:"sum"`
		}
		if err := pool.Call(context.Background(), "process_batch", batchRequest, &batchResponse); err != nil {
			return fmt.Errorf("process_batch: %w", err)
		}
		if !slices.Equal(batchResponse.Results, doubledValues) || batchResponse.Count != len(doubledValues) || batchResponse.Sum != 110 {
			return fmt.Errorf("process_batch returned unexpected results: %+v", batchResponse)
		}
		return nil
	}
}

func newStatsCall(pool *pyproc.Pool) func() error {
	statsRequest := map[string]any{"numbers": makeBenchmarkNumbers(100)}
	type stats struct {
		Count int     `json:"count"`
		Mean  float64 `json:"mean"`
		Min   int     `json:"min"`
		Max   int     `json:"max"`
		Sum   int     `json:"sum"`
	}
	wantStats := stats{Count: 100, Mean: 50.5, Min: 1, Max: 100, Sum: 5050}
	return func() error {
		var statsResponse stats
		if err := pool.Call(context.Background(), "compute_stats", statsRequest, &statsResponse); err != nil {
			return fmt.Errorf("compute_stats: %w", err)
		}
		if statsResponse != wantStats {
			return fmt.Errorf("compute_stats returned %+v, want %+v", statsResponse, wantStats)
		}
		return nil
	}
}

func makeBenchmarkNumbers(count int) []int {
	numbers := make([]int, count)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return numbers
}
