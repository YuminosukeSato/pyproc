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
	for _, workers := range []int{1, 2, 4, 8} {
		b.Run(fmt.Sprintf("Workers-%d", workers), func(b *testing.B) {
			benchmarkPredictions(b, workers, 10)
		})
	}
}

// BenchmarkConcurrentRequests measures fixed numbers of concurrent callers.
func BenchmarkConcurrentRequests(b *testing.B) {
	for _, concurrency := range []int{10, 50, 100} {
		b.Run(fmt.Sprintf("Concurrency-%d", concurrency), func(b *testing.B) {
			pool := benchmarkPool(b, 4, 10)
			call := predictionCall(pool)
			var wg sync.WaitGroup
			b.ResetTimer()
			for caller := range min(concurrency, b.N) {
				wg.Go(func() {
					for i := caller; i < b.N; i += concurrency {
						if err := call(); err != nil {
							b.Error(err)
							return
						}
					}
				})
			}
			wg.Wait()
			b.StopTimer()
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
		})
	}
}

// BenchmarkPayloadSize measures round trips of integer arrays.
func BenchmarkPayloadSize(b *testing.B) {
	for _, size := range []int{100, 1000, 10000, 100000} {
		b.Run(fmt.Sprintf("Size-%d", size), func(b *testing.B) {
			pool := benchmarkPool(b, 2, 10)
			data := generateNumbers(size)
			req := map[string]any{"data": data}
			ctx := context.Background()

			b.ResetTimer()
			for range b.N {
				var resp struct {
					Echo struct {
						Data []int `json:"data"`
					} `json:"echo"`
				}
				if err := pool.Call(ctx, "echo_worker_id", req, &resp); err != nil {
					b.Fatalf("echo_worker_id: %v", err)
				}
				if !slices.Equal(resp.Echo.Data, data) {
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
			req := map[string]int{"value": 42}
			for b.Loop() {
				data, err := codec.Marshal(req)
				if err != nil {
					b.Fatal(err)
				}
				var resp map[string]int
				if err := codec.Unmarshal(data, &resp); err != nil {
					b.Fatal(err)
				}
				if resp["value"] != req["value"] {
					b.Fatalf("decoded value = %v, want 42", resp["value"])
				}
			}
		})
	}
}

// BenchmarkTypedAPI benchmarks the generic typed API.
func BenchmarkTypedAPI(b *testing.B) {
	type Request struct {
		Value int `json:"value"`
	}
	type Response struct {
		Result int `json:"result"`
	}

	pool := benchmarkPool(b, 2, 10)
	ctx := context.Background()
	req := Request{Value: 42}
	for b.Loop() {
		resp, err := pyproc.CallTyped[Request, Response](ctx, pool, "predict", req)
		if err != nil {
			b.Fatal(err)
		}
		if resp.Result != req.Value*2 {
			b.Fatalf("predict result = %d, want %d", resp.Result, req.Value*2)
		}
	}
}

// BenchmarkLatencyPercentiles reports end-to-end call latency for CI.
func BenchmarkLatencyPercentiles(b *testing.B) {
	benchmarkLatency(b)
}

func benchmarkLatency(b *testing.B) {
	pool := benchmarkPool(b, 4, 10)
	call := predictionCall(pool)
	latencies := make([]time.Duration, b.N)

	b.ResetTimer()
	for i := range b.N {
		start := time.Now()
		if err := call(); err != nil {
			b.Fatal(err)
		}
		latencies[i] = time.Since(start)
	}
	b.StopTimer()

	b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "req/s")
	for _, p := range []int{50, 95, 99} {
		latency := calculatePercentile(latencies, float64(p))
		b.ReportMetric(float64(latency)/float64(time.Microsecond), fmt.Sprintf("p%d_us", p))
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

func benchmarkPool(b *testing.B, workers, maxInFlight int) *pyproc.Pool {
	b.Helper()
	// Keep the full path below Darwin's 104-byte sockaddr_un limit even
	// when TMPDIR and the test name are long. MkdirTemp creates a private directory.
	dir, err := os.MkdirTemp("/tmp", "pp-")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			b.Errorf("remove socket directory: %v", err)
		}
	})
	pool := startPool(b, workers, maxInFlight, filepath.Join(dir, "pool"))
	b.Cleanup(func() {
		if err := pool.Shutdown(context.Background()); err != nil {
			b.Errorf("shut down benchmark pool: %v", err)
		}
	})
	return pool
}

func createTestPool(b *testing.B, numWorkers int, socketPrefix string) *pyproc.Pool {
	b.Helper()
	return startPool(b, numWorkers, 10, socketPrefix)
}

func startPool(b *testing.B, numWorkers, maxInFlight int, socketPrefix string) *pyproc.Pool {
	b.Helper()

	opts := pyproc.PoolOptions{
		Config: pyproc.PoolConfig{
			Workers:        numWorkers,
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
	pool, err := pyproc.NewPool(opts, logger)
	if err != nil {
		b.Fatal(err)
	}

	if err := pool.Start(context.Background()); err != nil {
		b.Fatal(err)
	}

	return pool
}
