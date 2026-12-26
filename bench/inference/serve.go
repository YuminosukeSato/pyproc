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
func closeReader(c io.Closer) {
	if err := c.Close(); err != nil {
		log.Printf("close descriptor: %v", err)
	}
}

func newClient(size int) *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableCompression: true, MaxIdleConnsPerHost: size, MaxIdleConns: size},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// startHTTP gives each Uvicorn process an already bound loopback socket.
// The child runs one event loop, and the caller leases one URL per call.
func startHTTP(ctx context.Context, python string, env []string, urls chan string, wg *sync.WaitGroup) error {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return fmt.Errorf("bind worker: %w", err)
	}
	defer closeReader(listener)
	fd, err := listener.File()
	if err != nil {
		return fmt.Errorf("copy socket: %w", err)
	}
	defer closeReader(fd)
	cmd := exec.CommandContext(ctx, python, "worker.py")
	cmd.ExtraFiles = []*os.File{fd}
	cmd.Env = append(os.Environ(), env...)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start FastAPI: %w", err)
	}
	wg.Go(func() {
		if err := cmd.Wait(); err != nil && ctx.Err() == nil {
			log.Printf("HTTP worker exited: %v", err)
		}
	})
	select {
	case urls <- "http://" + listener.Addr().String() + "/":
		return nil
	case <-ctx.Done():
		return fmt.Errorf("start worker: %w", ctx.Err())
	}
}

func httpAdapter(urls chan string, client *http.Client) invoke {
	return func(ctx context.Context, q call, p *prediction) error {
		var url string
		select {
		case url = <-urls:
			defer func() { urls <- url }()
		case <-ctx.Done():
			return fmt.Errorf("wait for HTTP worker: %w", ctx.Err())
		}
		b, err := json.Marshal(q)
		if err != nil {
			return fmt.Errorf("marshal call: %w", err)
		}
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("build call: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("HTTP worker: %w", err)
		}
		defer closeReader(res.Body)
		if res.StatusCode != 200 {
			return fmt.Errorf("HTTP worker status %d", res.StatusCode)
		}
		if err := json.NewDecoder(res.Body).Decode(p); err != nil {
			return fmt.Errorf("decode prediction: %w", err)
		}
		return nil
	}
}

func serve(args []string) (result error) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	adapter := fs.String("adapter", "P", "P (pyproc) or H (FastAPI)")
	data := fs.String("data", "", "fixture directory")
	listen := fs.String("listen", "127.0.0.1:8080", "API address")
	python := fs.String("python", "python", "worker interpreter")
	workers := fs.Int("workers", 2, "Python processes")
	models := fs.Int("models", 2, "number of models (1 or 2)")
	batchAfter := fs.Duration("batch-after", 2*time.Minute, "delay from first API request to batch start")
	batchFor := fs.Duration("batch-for", 0, "history processing duration (disabled by default)")
	limit := fs.Int("limit", 256, "maximum admitted HTTP requests")
	_ = fs.Parse(args)
	if *models != 1 && *models != 2 {
		return errors.New("models must be 1 or 2")
	}
	if *batchAfter < 0 || *batchFor < 0 || (*batchFor > 0 && *workers < 4) {
		return errors.New("batch needs at least four workers and nonnegative durations")
	}
	if *workers < 1 || *limit < 1 {
		return errors.New("workers and limit must be positive")
	}
	rows, err := readFixtures(*data)
	if err != nil {
		return err
	}
	f := rows[0]
	a := api{version: f.Version, models: *models, active: make(chan struct{}, *limit)}
	lifetime, stop := context.WithCancel(context.Background())
	defer stop()
	signals, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	path := filepath.Join(*data, "model.joblib")
	start := time.Now()
	switch *adapter {
	case "P":
		dir, err := os.MkdirTemp("", "inference-*")
		if err != nil {
			return fmt.Errorf("create socket directory: %w", err)
		}
		defer func() { result = errors.Join(result, os.RemoveAll(dir)) }()
		pool, err := pyproc.NewPool(pyproc.PoolOptions{
			Config: pyproc.PoolConfig{Workers: *workers, MaxInFlight: *workers, MaxInFlightPerWorker: 1, HealthInterval: time.Second},
			WorkerConfig: pyproc.WorkerConfig{PythonExec: *python, WorkerScript: "worker.py", SocketPath: filepath.Join(dir, "worker"), StartTimeout: 30 * time.Second,
				Env: map[string]string{"INFERENCE_MODEL": path, "INFERENCE_ADAPTER": "P", "PYPROC_CODEC_TYPE": "json"}},
		}, nil)
		if err != nil {
			return fmt.Errorf("create pool: %w", err)
		}
		if err := pool.Start(lifetime); err != nil {
			return fmt.Errorf("start pool: %w", err)
		}
		defer func() {
			if err := pool.Shutdown(context.Background()); err != nil {
				log.Printf("shutdown: %v", err)
			}
		}()
		a.predict = func(ctx context.Context, q call, p *prediction) error {
			if err := pool.Call(ctx, "predict", q, p); err != nil {
				return fmt.Errorf("pyproc: %w", err)
			}
			return nil
		}
	case "H":
		urls := make(chan string, *workers)
		client := newClient(*workers)
		var wg sync.WaitGroup
		defer func() { client.CloseIdleConnections(); stop(); wg.Wait() }()
		for range *workers {
			if err := startHTTP(lifetime, *python, []string{"INFERENCE_MODEL=" + path, "INFERENCE_ADAPTER=H"}, urls, &wg); err != nil {
				return err
			}
		}
		a.predict = httpAdapter(urls, client)
	default:
		return errors.New("adapter must be P or H")
	}
	probes, cancel := context.WithTimeout(signals, 60*time.Second)
	defer cancel()
	if err := verifyWorkers(probes, a, *workers, f); err != nil {
		return fmt.Errorf("startup validation: %w", err)
	}
	elapsed := time.Since(start)
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	log.Printf("ready adapter=%s workers=%d version=%s startup=%s addr=%s", *adapter, *workers, f.Version, elapsed, listener.Addr())
	server := http.Server{Handler: a, ReadTimeout: time.Second, WriteTimeout: time.Second, IdleTimeout: 90 * time.Second}
	finished := make(chan error, 2)
	if *batchFor > 0 {
		var once sync.Once
		var wg sync.WaitGroup
		batchCtx, endBatch := context.WithCancel(signals)
		defer func() { endBatch(); wg.Wait() }()
		server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			once.Do(func() {
				wg.Go(func() {
					select {
					case <-batchCtx.Done():
						return
					case <-time.After(*batchAfter):
					}
					if err := runBatch(batchCtx, a, rows, *workers/4, *batchFor); err != nil {
						select {
						case finished <- err:
						case <-batchCtx.Done():
						}
					}
				})
			})
			a.ServeHTTP(w, r)
		})
	}
	go func() { finished <- server.Serve(listener) }()
	select {
	case err := <-finished:
		_ = server.Close()
		return fmt.Errorf("HTTP server: %w", err)
	case <-signals.Done():
		drain, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(drain); err != nil {
			return fmt.Errorf("drain: %w", err)
		}
		return nil
	}
}

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: inference serve|run [flags]")
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "run":
		err = run(os.Args[2:])
	default:
		err = errors.New("unknown command")
	}
	if err != nil {
		log.Fatal(err)
	}
}
