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
	for _, workers := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			benchmarkPredictions(b, workers, 10)
		})
	}
}

func benchmarkPredictions(b *testing.B, workers, maxInFlight int) {
	call := predictionCall(benchmarkPool(b, workers, maxInFlight))
	for b.Loop() {
		if err := call(); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
}

// BenchmarkPoolParallel benchmarks parallel requests to the pool.
func BenchmarkPoolParallel(b *testing.B) {
	for _, workers := range []int{2, 4, 8} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			pool := benchmarkPool(b, workers, 20)
			benchmarkParallelCalls(b, predictionCall(pool))
		})
	}
}

// BenchmarkPoolThroughput measures throughput with various payloads.
func BenchmarkPoolThroughput(b *testing.B) {
	for _, tc := range []struct {
		name    string
		newCall func(*pyproc.Pool) func() error
	}{
		{"small_payload", predictionCall},
		{"medium_payload", batchCall},
		{"large_payload", statsCall},
	} {
		b.Run(tc.name, func(b *testing.B) {
			pool := benchmarkPool(b, 4, 10)
			benchmarkParallelCalls(b, tc.newCall(pool))
		})
	}
}

func benchmarkParallelCalls(b *testing.B, call func() error) {
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if err := call(); err != nil {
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
	benchmarkLatency(b)
}

// Each call gets a fresh response so a missing result cannot reuse a prior one.
func predictionCall(pool *pyproc.Pool) func() error {
	input := map[string]any{"value": 42}
	return func() error {
		var output map[string]any
		if err := pool.Call(context.Background(), "predict", input, &output); err != nil {
			return fmt.Errorf("predict: %w", err)
		}
		if output["result"] != float64(84) {
			return fmt.Errorf("predict result = %v, want 84", output["result"])
		}
		return nil
	}
}

func batchCall(pool *pyproc.Pool) func() error {
	input := map[string]any{"values": generateNumbers(10)}
	want := []int{2, 4, 6, 8, 10, 12, 14, 16, 18, 20}
	return func() error {
		var output struct {
			Results []int `json:"results"`
			Count   int   `json:"count"`
			Sum     int   `json:"sum"`
		}
		if err := pool.Call(context.Background(), "process_batch", input, &output); err != nil {
			return fmt.Errorf("process_batch: %w", err)
		}
		if !slices.Equal(output.Results, want) || output.Count != len(want) || output.Sum != 110 {
			return fmt.Errorf("process_batch returned unexpected results: %+v", output)
		}
		return nil
	}
}

func statsCall(pool *pyproc.Pool) func() error {
	input := map[string]any{"numbers": generateNumbers(100)}
	type stats struct {
		Count int     `json:"count"`
		Mean  float64 `json:"mean"`
		Min   int     `json:"min"`
		Max   int     `json:"max"`
		Sum   int     `json:"sum"`
	}
	want := stats{Count: 100, Mean: 50.5, Min: 1, Max: 100, Sum: 5050}
	return func() error {
		var output stats
		if err := pool.Call(context.Background(), "compute_stats", input, &output); err != nil {
			return fmt.Errorf("compute_stats: %w", err)
		}
		if output != want {
			return fmt.Errorf("compute_stats returned %+v, want %+v", output, want)
		}
		return nil
	}
}

func generateNumbers(n int) []int {
	numbers := make([]int, n)
	for i := range numbers {
		numbers[i] = i + 1
	}
	return numbers
}
