package bench

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

// BenchmarkWorker measures a real call through a single-worker pool.
func BenchmarkWorker(b *testing.B) {
	BenchmarkSingleWorker(b)
}

// BenchmarkPoolOld retains the original worker-count benchmark names.
func BenchmarkPoolOld(b *testing.B) {
	for _, workerCount := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("Workers-%d", workerCount), func(b *testing.B) {
			benchmarkPredictions(b, workerCount, 10)
		})
	}
}

// BenchmarkConcurrentRequests measures fixed numbers of concurrent callers.
func BenchmarkConcurrentRequests(b *testing.B) {
	for _, callerCount := range []int{10, 50, 100} {
		b.Run(fmt.Sprintf("Concurrency-%d", callerCount), func(b *testing.B) {
			pool := benchmarkPool(b, 4, 10)
			predict := newPredictionCall(pool)
			var callers sync.WaitGroup
			b.ResetTimer()
			for callerIndex := range min(callerCount, b.N) {
				callers.Go(func() {
					for requestIndex := callerIndex; requestIndex < b.N; requestIndex += callerCount {
						if err := predict(); err != nil {
							b.Error(err)
							return
						}
					}
				})
			}
			callers.Wait()
			b.StopTimer()
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
		})
	}
}

// BenchmarkPayloadSize measures round trips of integer arrays.
func BenchmarkPayloadSize(b *testing.B) {
	for _, elementCount := range []int{100, 1000, 10000, 100000} {
		b.Run(fmt.Sprintf("Size-%d", elementCount), func(b *testing.B) {
			pool := benchmarkPool(b, 2, 10)
			numbers := makeBenchmarkNumbers(elementCount)
			echoRequest := map[string]any{"data": numbers}
			ctx := context.Background()

			b.ResetTimer()
			for range b.N {
				var echoResponse struct {
					Echo struct {
						Data []int `json:"data"`
					} `json:"echo"`
				}
				if err := pool.Call(ctx, "echo_worker_id", echoRequest, &echoResponse); err != nil {
					b.Fatalf("echo_worker_id: %v", err)
				}
				if !slices.Equal(echoResponse.Echo.Data, numbers) {
					b.Fatal("echo_worker_id returned a different payload")
				}
			}
			b.StopTimer()
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
		})
	}
}

// BenchmarkCodecs measures local serialization round trips. Pool.Call always
// uses JSON, so routing both cases through a pool would compare the same codec.
func BenchmarkCodecs(b *testing.B) {
	for _, codecType := range []pyproc.CodecType{pyproc.CodecJSON, pyproc.CodecMessagePack} {
		b.Run(string(codecType), func(b *testing.B) {
			codec, err := pyproc.NewCodec(codecType)
			if err != nil {
				b.Fatal(err)
			}
			originalPayload := map[string]int{"value": 42}
			for b.Loop() {
				encodedPayload, err := codec.Marshal(originalPayload)
				if err != nil {
					b.Fatal(err)
				}
				var decodedPayload map[string]int
				if err := codec.Unmarshal(encodedPayload, &decodedPayload); err != nil {
					b.Fatal(err)
				}
				if decodedPayload["value"] != originalPayload["value"] {
					b.Fatalf("decoded value = %v, want 42", decodedPayload["value"])
				}
			}
		})
	}
}

// BenchmarkTypedAPI benchmarks the generic typed API.
func BenchmarkTypedAPI(b *testing.B) {
	type PredictInput struct {
		Value int `json:"value"`
	}
	type PredictOutput struct {
		Result int `json:"result"`
	}

	pool := benchmarkPool(b, 2, 10)
	ctx := context.Background()
	predictionRequest := PredictInput{Value: 42}
	for b.Loop() {
		predictionResponse, err := pyproc.CallTyped[PredictInput, PredictOutput](ctx, pool, "predict", predictionRequest)
		if err != nil {
			b.Fatal(err)
		}
		if predictionResponse.Result != predictionRequest.Value*2 {
			b.Fatalf("predict result = %d, want %d", predictionResponse.Result, predictionRequest.Value*2)
		}
	}
}

// BenchmarkLatencyPercentiles reports end-to-end call latency for CI.
func BenchmarkLatencyPercentiles(b *testing.B) {
	benchmarkPredictionLatency(b)
}

func benchmarkPredictionLatency(b *testing.B) {
	pool := benchmarkPool(b, 4, 10)
	predict := newPredictionCall(pool)
	latencies := make([]time.Duration, b.N)

	b.ResetTimer()
	for i := range b.N {
		callStart := time.Now()
		if err := predict(); err != nil {
			b.Fatal(err)
		}
		latencies[i] = time.Since(callStart)
	}
	b.StopTimer()

	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
	for _, percentile := range []int{50, 95, 99} {
		latency := calculatePercentile(latencies, float64(percentile))
		b.ReportMetric(float64(latency)/float64(time.Microsecond), fmt.Sprintf("p%d_us", percentile))
	}
}

// calculatePercentile sorts the samples in place and returns the nearest rank.
func calculatePercentile(latencies []time.Duration, percentile float64) time.Duration {
	if len(latencies) == 0 {
		return 0
	}
	slices.Sort(latencies)
	rank := int(math.Ceil(float64(len(latencies)) * percentile / 100))
	return latencies[max(1, min(rank, len(latencies)))-1]
}

func benchmarkPool(b *testing.B, workerCount, maxInFlight int) *pyproc.Pool {
	b.Helper()
	// Keep the full path below Darwin's 104-byte sockaddr_un limit even
	// when TMPDIR and the test name are long. MkdirTemp creates a private directory.
	socketDir, err := os.MkdirTemp("/tmp", "pp-")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := os.RemoveAll(socketDir); err != nil {
			b.Errorf("remove socket directory: %v", err)
		}
	})
	pool := startBenchmarkPool(b, workerCount, maxInFlight, filepath.Join(socketDir, "pool"))
	b.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			b.Errorf("shut down benchmark pool: %v", err)
		}
	})
	return pool
}

func createTestPool(b *testing.B, workerCount int, socketPrefix string) *pyproc.Pool {
	b.Helper()
	return startBenchmarkPool(b, workerCount, 10, socketPrefix)
}

func startBenchmarkPool(b *testing.B, workerCount, maxInFlight int, socketPrefix string) *pyproc.Pool {
	b.Helper()

	poolOptions := pyproc.PoolOptions{
		Config: pyproc.PoolConfig{
			Workers:        workerCount,
			MaxInFlight:    maxInFlight,
			StartTimeout:   10 * time.Second,
			HealthInterval: 30 * time.Second,
		},
		WorkerConfig: pyproc.WorkerConfig{
			PythonExec:   "python3",
			WorkerScript: "../examples/basic/worker.py",
			SocketPath:   socketPrefix,
			StartTimeout: 5 * time.Second,
		},
	}

	logger := pyproc.NewLogger(pyproc.LoggingConfig{Level: "error"})
	pool, err := pyproc.NewPool(poolOptions, logger)
	if err != nil {
		b.Fatal(err)
	}

	if err := pool.Start(context.Background()); err != nil {
		b.Fatal(err)
	}

	return pool
}
