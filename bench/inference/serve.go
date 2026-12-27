package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

// Read-side and inherited descriptors have no output left to flush.
func closeAndLogError(descriptor io.Closer) {
	if err := descriptor.Close(); err != nil {
		log.Printf("close descriptor: %v", err)
	}
}

func newHTTPClient(maxIdleConns int) *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: maxIdleConns, MaxIdleConns: maxIdleConns},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// startFastAPIWorker gives each Uvicorn process an already bound loopback socket.
// The child runs one event loop, and the caller leases one URL per call.
func startFastAPIWorker(
	ctx context.Context, pythonExec string, workerEnv []string,
	availableWorkerURLs chan string, workerProcesses *sync.WaitGroup,
) error {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return fmt.Errorf("bind worker: %w", err)
	}
	defer closeAndLogError(listener)
	listenerFile, err := listener.File()
	if err != nil {
		return fmt.Errorf("copy socket: %w", err)
	}
	defer closeAndLogError(listenerFile)
	workerCmd := exec.CommandContext(ctx, pythonExec, "worker.py")
	workerCmd.ExtraFiles = []*os.File{listenerFile}
	workerCmd.Env = append(os.Environ(), workerEnv...)
	workerCmd.Stderr = os.Stderr
	if err := workerCmd.Start(); err != nil {
		return fmt.Errorf("start FastAPI: %w", err)
	}
	workerProcesses.Go(func() {
		if err := workerCmd.Wait(); err != nil && ctx.Err() == nil {
			log.Printf("HTTP worker exited: %v", err)
		}
	})
	select {
	case availableWorkerURLs <- "http://" + listener.Addr().String() + "/":
		return nil
	case <-ctx.Done():
		return fmt.Errorf("start worker: %w", ctx.Err())
	}
}

func fastAPIPredictor(availableWorkerURLs chan string, client *http.Client) predictFunc {
	return func(ctx context.Context, modelCall predictionRequest, predictionResult *prediction) error {
		var workerURL string
		select {
		case workerURL = <-availableWorkerURLs:
			defer func() { availableWorkerURLs <- workerURL }()
		case <-ctx.Done():
			return fmt.Errorf("wait for HTTP worker: %w", ctx.Err())
		}
		requestBody, err := json.Marshal(modelCall)
		if err != nil {
			return fmt.Errorf("marshal call: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", workerURL, bytes.NewReader(requestBody))
		if err != nil {
			return fmt.Errorf("build call: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("HTTP worker: %w", err)
		}
		defer closeAndLogError(resp.Body)
		if resp.StatusCode != 200 {
			return fmt.Errorf("HTTP worker status %d", resp.StatusCode)
		}
		if err := json.NewDecoder(resp.Body).Decode(predictionResult); err != nil {
			return fmt.Errorf("decode prediction: %w", err)
		}
		return nil
	}
}

func serveInference(args []string) (serveErr error) {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	adapter := flags.String("adapter", "P", "P (pyproc) or H (FastAPI)")
	fixtureDir := flags.String("data", "", "fixture directory")
	listenAddr := flags.String("listen", "127.0.0.1:8080", "API address")
	pythonExec := flags.String("python", "python", "worker interpreter")
	workerCount := flags.Int("workers", 2, "Python processes")
	modelCount := flags.Int("models", 2, "number of models (1 or 2)")
	batchDelay := flags.Duration("batch-after", 2*time.Minute, "delay from first API request to batch start")
	batchDuration := flags.Duration("batch-for", 0, "history processing duration (disabled by default)")
	tracePath := flags.String("trace", "", "new file for per-ID server events (optional)")
	maxInFlight := flags.Int("limit", 256, "maximum admitted HTTP requests")
	_ = flags.Parse(args)
	if *modelCount != 1 && *modelCount != 2 {
		return errors.New("models must be 1 or 2")
	}
	if *batchDelay < 0 || *batchDuration < 0 || (*batchDuration > 0 && *workerCount < 4) {
		return errors.New("batch needs at least four workers and nonnegative durations")
	}
	if *workerCount < 1 || *maxInFlight < 1 {
		return errors.New("workers and limit must be positive")
	}
	references, err := readReferenceCases(*fixtureDir)
	if err != nil {
		return err
	}
	probeFixture := references[0]
	handler := inferenceHandler{
		modelVersion: probeFixture.Version, modelCount: *modelCount,
		admissionSlots: make(chan struct{}, *maxInFlight),
	}
	if *tracePath != "" {
		file, err := os.OpenFile(*tracePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return fmt.Errorf("create server trace: %w", err)
		}
		handler.trace = &traceLog{encoder: json.NewEncoder(file)}
		defer func() {
			handler.trace.mu.Lock()
			defer handler.trace.mu.Unlock()
			serveErr = errors.Join(serveErr, handler.trace.err, file.Close())
		}()
	}
	workerCtx, stopWorkers := context.WithCancel(context.Background())
	defer stopWorkers()
	shutdownCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	modelPath := filepath.Join(*fixtureDir, "model.joblib")
	startupStartedAt := time.Now()
	switch *adapter {
	case "P":
		socketDir, err := os.MkdirTemp("", "inference-*")
		if err != nil {
			return fmt.Errorf("create socket directory: %w", err)
		}
		defer func() { serveErr = errors.Join(serveErr, os.RemoveAll(socketDir)) }()
		pool, err := pyproc.NewPool(pyproc.PoolOptions{
			Config: pyproc.PoolConfig{
				Workers: *workerCount, MaxInFlight: *workerCount,
				MaxInFlightPerWorker: 1, HealthInterval: time.Second,
			},
			WorkerConfig: pyproc.WorkerConfig{
				PythonExec: *pythonExec, WorkerScript: "worker.py",
				SocketPath: filepath.Join(socketDir, "worker"), StartTimeout: 30 * time.Second,
				Env: map[string]string{"INFERENCE_MODEL": modelPath, "INFERENCE_ADAPTER": "P", "PYPROC_CODEC_TYPE": "json"},
			},
		}, nil)
		if err != nil {
			return fmt.Errorf("create pool: %w", err)
		}
		if err := pool.Start(workerCtx); err != nil {
			return fmt.Errorf("start pool: %w", err)
		}
		defer func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				log.Printf("shutdown: %v", err)
			}
		}()
		handler.predict = func(ctx context.Context, modelCall predictionRequest, predictionResult *prediction) error {
			if err := pool.Call(ctx, "predict", modelCall, predictionResult); err != nil {
				return fmt.Errorf("pyproc: %w", err)
			}
			return nil
		}
	case "H":
		availableWorkerURLs := make(chan string, *workerCount)
		client := newHTTPClient(*workerCount)
		var workerProcesses sync.WaitGroup
		defer func() { client.CloseIdleConnections(); stopWorkers(); workerProcesses.Wait() }()
		for range *workerCount {
			if err := startFastAPIWorker(
				workerCtx, *pythonExec, []string{"INFERENCE_MODEL=" + modelPath, "INFERENCE_ADAPTER=H"},
				availableWorkerURLs, &workerProcesses,
			); err != nil {
				return err
			}
		}
		handler.predict = fastAPIPredictor(availableWorkerURLs, client)
	default:
		return errors.New("adapter must be P or H")
	}
	probeCtx, cancelProbes := context.WithTimeout(shutdownCtx, 60*time.Second)
	defer cancelProbes()
	if err := verifyWorkerPredictions(probeCtx, handler, *workerCount, probeFixture); err != nil {
		return fmt.Errorf("startup validation: %w", err)
	}
	startupDuration := time.Since(startupStartedAt)
	listener, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	log.Printf("ready adapter=%s workers=%d version=%s startup=%s addr=%s",
		*adapter, *workerCount, probeFixture.Version, startupDuration, listener.Addr())
	server := http.Server{Handler: handler, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: 90 * time.Second}
	serverErrors := make(chan error, 2)
	if *batchDuration > 0 {
		var startBatchOnce sync.Once
		var batchTasks sync.WaitGroup
		batchCtx, cancelBatch := context.WithCancel(shutdownCtx)
		defer func() { cancelBatch(); batchTasks.Wait() }()
		server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			startBatchOnce.Do(func() {
				batchTasks.Go(func() {
					select {
					case <-batchCtx.Done():
						return
					case <-time.After(*batchDelay):
					}
					if err := replayHistory(batchCtx, handler, references, *workerCount/4, *batchDuration); err != nil {
						select {
						case serverErrors <- err:
						case <-batchCtx.Done():
						}
					}
				})
			})
			handler.ServeHTTP(w, r)
		})
	}
	go func() { serverErrors <- server.Serve(listener) }()
	select {
	case err := <-serverErrors:
		_ = server.Close()
		return fmt.Errorf("HTTP server: %w", err)
	case <-shutdownCtx.Done():
		drainCtx, cancelDrain := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancelDrain()
		if err := server.Shutdown(drainCtx); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
		return nil
	}
}

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: inference serve|run|reconcile [flags]")
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serveInference(os.Args[2:])
	case "run":
		err = runLoadTest(os.Args[2:])
	case "reconcile":
		err = reconcileReplay(os.Args[2:], os.Stdout)
	default:
		err = errors.New("unknown command")
	}
	if err != nil {
		log.Fatal(err)
	}
}
