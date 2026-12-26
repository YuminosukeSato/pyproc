package pyproc

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

type stubWorker struct {
	socketPath     string
	startErr       error
	stopErr        error
	reportsHealthy atomic.Bool
	startCalls     atomic.Int32
	stopCalls      atomic.Int32
}

func newStubWorker(socketPath string, reportsHealthy bool) *stubWorker {
	worker := &stubWorker{socketPath: socketPath}
	worker.reportsHealthy.Store(reportsHealthy)
	return worker
}

func (s *stubWorker) Start(_ context.Context) error {
	s.startCalls.Add(1)
	return s.startErr
}

func (s *stubWorker) Stop() error {
	s.stopCalls.Add(1)
	return s.stopErr
}

func (s *stubWorker) IsHealthy(_ context.Context) bool {
	return s.reportsHealthy.Load()
}

func (s *stubWorker) GetSocketPath() string {
	return s.socketPath
}

func newPoolWithWorkers(poolConfig PoolConfig, workers []workerHandle) *Pool {
	if poolConfig.Workers == 0 {
		poolConfig.Workers = len(workers)
	}
	if poolConfig.MaxInFlight == 0 {
		poolConfig.MaxInFlight = 1
	}
	if poolConfig.MaxInFlightPerWorker == 0 {
		poolConfig.MaxInFlightPerWorker = 1
	}
	pool := &Pool{
		opts:            PoolOptions{Config: poolConfig},
		logger:          NewLogger(LoggingConfig{Level: "error", Format: "json"}),
		workers:         make([]*poolWorker, len(workers)),
		poolSlots:       make(chan struct{}, poolConfig.MaxInFlight),
		workerSlotFreed: make(chan struct{}, poolConfig.Workers*poolConfig.MaxInFlightPerWorker),
		shutdownCh:      make(chan struct{}),
		activeRequests:  make(map[uint64]*activeRequest),
	}
	for workerIndex, worker := range workers {
		pool.workers[workerIndex] = &poolWorker{
			handle:    worker,
			idleConns: make(chan net.Conn, poolConfig.MaxInFlightPerWorker),
			callSlots: make(chan struct{}, poolConfig.MaxInFlightPerWorker),
		}
	}
	return pool
}

func newPipeConn(t *testing.T, handler func(protocol.Request) *protocol.Response) (net.Conn, func()) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	serverDone := make(chan struct{})
	go func() {
		framer := framing.NewFramer(serverConn)
		for {
			encodedRequest, err := framer.ReadMessage()
			if err != nil {
				close(serverDone)
				return
			}
			var request protocol.Request
			if err := request.Unmarshal(encodedRequest); err != nil {
				close(serverDone)
				return
			}
			if handler == nil {
				continue
			}
			response := handler(request)
			if response == nil {
				continue
			}
			encodedResponse, _ := response.Marshal()
			if err := framer.WriteMessage(encodedResponse); err != nil {
				close(serverDone)
				return
			}
		}
	}()
	cleanup := func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
		<-serverDone
	}
	return clientConn, cleanup
}

func startUnixServer(t *testing.T, socketPath string, handler func(protocol.Request) *protocol.Response) func() {
	t.Helper()
	_ = os.Remove(socketPath)
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatalf("failed to start unix server: %v", err)
	}
	acceptLoopDone := make(chan struct{})
	go func() {
		defer close(acceptLoopDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(clientConn net.Conn) {
				framer := framing.NewFramer(clientConn)
				for {
					encodedRequest, err := framer.ReadMessage()
					if err != nil {
						_ = clientConn.Close()
						return
					}
					var request protocol.Request
					if err := request.Unmarshal(encodedRequest); err != nil {
						_ = clientConn.Close()
						return
					}
					if handler == nil {
						continue
					}
					response := handler(request)
					if response == nil {
						continue
					}
					encodedResponse, _ := response.Marshal()
					if err := framer.WriteMessage(encodedResponse); err != nil {
						_ = clientConn.Close()
						return
					}
				}
			}(conn)
		}
	}()
	return func() {
		_ = listener.Close()
		<-acceptLoopDone
		_ = os.Remove(socketPath)
	}
}

func TestNewPoolDefaultsAndInvalidWorkers(t *testing.T) {
	_, err := NewPool(PoolOptions{Config: PoolConfig{Workers: 0}}, nil)
	if err == nil {
		t.Fatal("expected error for zero workers")
	}

	pool, err := NewPool(PoolOptions{Config: PoolConfig{Workers: 1, MaxInFlight: 0, HealthInterval: 0}, WorkerConfig: WorkerConfig{}}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pool.opts.Config.MaxInFlight != 10 {
		t.Fatalf("MaxInFlight default mismatch: %d", pool.opts.Config.MaxInFlight)
	}
	if pool.opts.Config.HealthInterval != 30*time.Second {
		t.Fatalf("HealthInterval default mismatch: %v", pool.opts.Config.HealthInterval)
	}
	worker, ok := pool.workers[0].handle.(*Worker)
	if !ok {
		t.Fatalf("worker type mismatch")
	}
	if worker.cfg.StartTimeout != 5*time.Second {
		t.Fatalf("StartTimeout default mismatch: %v", worker.cfg.StartTimeout)
	}
	if pool.logger == nil {
		t.Fatal("logger should be set")
	}
}

func TestPoolStartPrepopulateAndHealth(t *testing.T) {
	socketPaths := []string{tempSocketPath(t, "prepop-w0"), tempSocketPath(t, "prepop-w1")}
	stopServers := []func(){
		startUnixServer(t, socketPaths[0], func(request protocol.Request) *protocol.Response {
			response, _ := protocol.NewResponse(request.ID, map[string]string{"ok": "yes"})
			return response
		}),
		startUnixServer(t, socketPaths[1], func(request protocol.Request) *protocol.Response {
			response, _ := protocol.NewResponse(request.ID, map[string]string{"ok": "yes"})
			return response
		}),
	}
	for _, stopServer := range stopServers {
		t.Cleanup(stopServer)
	}
	workers := []*stubWorker{newStubWorker(socketPaths[0], true), newStubWorker(socketPaths[1], true)}
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1, HealthInterval: 10 * time.Millisecond}, []workerHandle{workers[0], workers[1]})
	existingClient, existingServer := net.Pipe()
	t.Cleanup(func() {
		_ = existingClient.Close()
		_ = existingServer.Close()
	})
	pool.workers[0].idleConns <- existingClient
	for _, pooledWorker := range pool.workers {
		pooledWorker.passedHealthCheck.Store(true)
	}
	if err := pool.Start(context.Background()); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("prepopulated connection should remain")
	}
	if len(pool.workers[1].idleConns) != 1 {
		t.Fatalf("connection not prepopulated")
	}
	health := pool.Health()
	if health.HealthyWorkers != 2 {
		t.Fatalf("unexpected healthy workers: %d", health.HealthyWorkers)
	}
	if err := pool.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}
}

func TestPoolStartWorkerErrorStopsPrevious(t *testing.T) {
	workers := []*stubWorker{newStubWorker("", true), newStubWorker("", true)}
	workers[1].startErr = errors.New("boom")
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1}, []workerHandle{workers[0], workers[1]})
	if err := pool.Start(context.Background()); err == nil {
		t.Fatal("expected start error")
	}
	if workers[0].stopCalls.Load() != 1 {
		t.Fatalf("previous worker not stopped")
	}
}

func TestPoolCallSuccessReturnsConnection(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	conn, cleanup := newPipeConn(t, func(request protocol.Request) *protocol.Response {
		response, _ := protocol.NewResponse(request.ID, map[string]bool{"ok": true})
		return response
	})
	t.Cleanup(cleanup)
	pool.workers[0].idleConns <- conn
	var echoOutput map[string]bool
	if err := pool.Call(context.Background(), "echo", map[string]string{"msg": "hi"}, &echoOutput); err != nil {
		t.Fatalf("call failed: %v", err)
	}
	if !echoOutput["ok"] {
		t.Fatalf("unexpected response: %v", echoOutput)
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("connection not returned to pool")
	}
	if len(pool.activeRequests) != 0 {
		t.Fatalf("active requests not cleaned")
	}
}

func TestPoolCallRoundRobinAndFallback(t *testing.T) {
	workers := []*stubWorker{newStubWorker("", true), newStubWorker("", true)}
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1}, []workerHandle{workers[0], workers[1]})
	for _, pooledWorker := range pool.workers {
		pooledWorker.passedHealthCheck.Store(true)
	}
	for workerIndex := range pool.workers {
		conn, cleanup := newPipeConn(t, func(request protocol.Request) *protocol.Response {
			response, _ := protocol.NewResponse(request.ID, map[string]string{"msg": "ok"})
			return response
		})
		t.Cleanup(cleanup)
		pool.workers[workerIndex].idleConns <- conn
	}
	workerIDs := make([]int, 3)
	for callIndex := 0; callIndex < 3; callIndex++ {
		echoOutput := make(map[string]any)
		if err := pool.Call(context.Background(), "echo_worker_id", map[string]string{"msg": "x"}, &echoOutput); err != nil {
			t.Fatalf("call failed: %v", err)
		}
		workerID, ok := echoOutput["worker_id"].(float64)
		if !ok {
			t.Fatalf("worker_id missing: %v", echoOutput)
		}
		workerIDs[callIndex] = int(workerID)
	}
	if workerIDs[0] != 0 || workerIDs[1] != 1 || workerIDs[2] != 0 {
		t.Fatalf("unexpected round robin order: %v", workerIDs)
	}
	pool.workers[0].passedHealthCheck.Store(false)
	fallbackOutput := make(map[string]any)
	if err := pool.Call(context.Background(), "echo_worker_id", map[string]string{"msg": "x"}, &fallbackOutput); err != nil {
		t.Fatalf("fallback call failed: %v", err)
	}
	if int(fallbackOutput["worker_id"].(float64)) != 1 {
		t.Fatalf("fallback did not choose healthy worker: %v", fallbackOutput)
	}
}

func TestPoolCallNoHealthyWorkers(t *testing.T) {
	workers := []*stubWorker{newStubWorker("", false), newStubWorker("", false)}
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1}, []workerHandle{workers[0], workers[1]})
	for _, pooledWorker := range pool.workers {
		pooledWorker.passedHealthCheck.Store(false)
	}
	echoOutput := make(map[string]any)
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &echoOutput)
	if err == nil || err.Error() != "no healthy workers available" {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPoolCallConnectError(t *testing.T) {
	worker := newStubWorker(filepath.Join(t.TempDir(), "missing.sock"), true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &map[string]any{})
	if err == nil {
		t.Fatal("expected connect error")
	}
}

func TestPoolCallCreatesConnectionAndReturns(t *testing.T) {
	socketPath := tempSocketPath(t, "pool-create-conn")
	stopServer := startUnixServer(t, socketPath, func(request protocol.Request) *protocol.Response {
		response, _ := protocol.NewResponse(request.ID, map[string]string{"ok": "yes"})
		return response
	})
	t.Cleanup(stopServer)
	worker := newStubWorker(socketPath, true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	echoOutput := make(map[string]string)
	if err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &echoOutput); err != nil {
		t.Fatalf("call failed: %v", err)
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("connection not returned after new dial")
	}
}

func TestPoolCallWriteMessageError(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	clientConn, serverConn := net.Pipe()
	_ = serverConn.Close()
	pool.workers[0].idleConns <- clientConn
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &map[string]any{})
	if err == nil {
		t.Fatal("expected write error")
	}
	if len(pool.workers[0].idleConns) != 0 {
		t.Fatalf("broken connection should not return to pool")
	}
}

func TestPoolCallReadCancelled(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	clientConn, serverConn := net.Pipe()
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		framer := framing.NewFramer(serverConn)
		_, _ = framer.ReadMessage()
		time.Sleep(100 * time.Millisecond)
		_ = serverConn.Close()
	}()
	pool.workers[0].idleConns <- clientConn
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := pool.Call(ctx, "echo", map[string]string{"msg": "x"}, &map[string]any{})
	<-serverDone
	_ = clientConn.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
}

func TestPoolCallErrorResponse(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	conn, cleanup := newPipeConn(t, func(request protocol.Request) *protocol.Response {
		return protocol.NewErrorResponse(request.ID, errors.New("bad"))
	})
	t.Cleanup(cleanup)
	pool.workers[0].idleConns <- conn
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &map[string]any{})
	if err == nil || err.Error() != "bad" {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("error response should return connection")
	}
}

func TestPoolCallRequestMarshalError(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	conn, cleanup := newPipeConn(t, func(request protocol.Request) *protocol.Response {
		response, _ := protocol.NewResponse(request.ID, map[string]string{"ok": "yes"})
		return response
	})
	t.Cleanup(cleanup)
	pool.workers[0].idleConns <- conn
	err := pool.Call(context.Background(), "echo", func() {}, &map[string]any{})
	if err == nil {
		t.Fatal("expected marshal error")
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("connection not returned on marshal error")
	}
}

func TestPoolCallResponseUnmarshalError(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.workers[0].passedHealthCheck.Store(true)
	clientConn, serverConn := net.Pipe()
	serverDone := make(chan struct{})
	go func() {
		framer := framing.NewFramer(serverConn)
		encodedRequest, _ := framer.ReadMessage()
		var request protocol.Request
		_ = request.Unmarshal(encodedRequest)
		_ = framer.WriteMessage([]byte("{invalid}"))
		close(serverDone)
	}()
	pool.workers[0].idleConns <- clientConn
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &map[string]any{})
	<-serverDone
	if err == nil {
		t.Fatal("expected unmarshal error")
	}
	if len(pool.workers[0].idleConns) != 1 {
		t.Fatalf("connection should return on unmarshal error")
	}
}

func TestPoolShutdownHandlesErrorsAndIsIdempotent(t *testing.T) {
	workers := []*stubWorker{newStubWorker("", true), newStubWorker("", true)}
	workers[0].stopErr = errors.New("stop failed")
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1}, []workerHandle{workers[0], workers[1]})
	_, cancel := context.WithCancel(context.Background())
	pool.stopHealthMonitor = cancel
	firstClient, firstServer := net.Pipe()
	secondClient, secondServer := net.Pipe()
	t.Cleanup(func() {
		_ = firstClient.Close()
		_ = firstServer.Close()
		_ = secondClient.Close()
		_ = secondServer.Close()
	})
	pool.workers[0].idleConns <- firstClient
	pool.workers[1].idleConns <- secondClient
	if err := pool.Shutdown(context.Background()); err == nil {
		t.Fatal("expected shutdown error")
	}
	if workers[0].stopCalls.Load() != 1 || workers[1].stopCalls.Load() != 1 {
		t.Fatalf("stop not called on workers")
	}
	if err := pool.Shutdown(context.Background()); err != nil {
		t.Fatalf("second shutdown should be nil, got %v", err)
	}
}

func TestPool_RefreshWorkerHealth(t *testing.T) {
	workers := []*stubWorker{newStubWorker("", true), newStubWorker("", false)}
	pool := newPoolWithWorkers(PoolConfig{Workers: 2, MaxInFlight: 1}, []workerHandle{workers[0], workers[1]})
	pool.refreshWorkerHealth()
	if pool.Health().HealthyWorkers != 1 {
		t.Fatalf("health count mismatch: %d", pool.Health().HealthyWorkers)
	}
	if !pool.workers[0].passedHealthCheck.Load() || pool.workers[1].passedHealthCheck.Load() {
		t.Fatalf("worker health flags not updated")
	}
}

func TestPool_MonitorWorkerHealth(t *testing.T) {
	t.Helper()
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1, HealthInterval: 5 * time.Millisecond}, []workerHandle{newStubWorker("", true)})
	pool.healthMonitorWG.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	monitorDone := make(chan struct{})
	go func() {
		pool.monitorWorkerHealth(ctx)
		close(monitorDone)
	}()
	time.Sleep(15 * time.Millisecond)
	cancel()
	<-monitorDone
}

func TestMonitorCancellationPaths(t *testing.T) {
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{newStubWorker("", true)})
	clientConn, serverConn := net.Pipe()
	cancellationRead := make(chan struct{})
	go func() {
		framer := framing.NewFramer(serverConn)
		_, _ = framer.ReadMessage()
		close(cancellationRead)
	}()
	canceledRequest := &activeRequest{id: 1, conn: clientConn, callDone: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pool.monitorCancellation(ctx, canceledRequest)
	<-cancellationRead
	if err := clientConn.Close(); err != nil {
		t.Fatalf("client close failed: %v", err)
	}
	completedRequest := &activeRequest{id: 2, conn: clientConn, callDone: make(chan struct{})}
	close(completedRequest.callDone)
	pool.monitorCancellation(context.Background(), completedRequest)
}

func TestSendCancellationWriteError(t *testing.T) {
	t.Helper()
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{newStubWorker("", true)})
	clientConn, serverConn := net.Pipe()
	_ = serverConn.Close()
	request := &activeRequest{id: 3, conn: clientConn, callDone: make(chan struct{})}
	pool.sendCancellation(request)
}

func TestWorkerIsHealthyStates(t *testing.T) {
	worker := &Worker{}
	worker.state.Store(int32(WorkerStateRunning))
	if !worker.IsHealthy(context.Background()) {
		t.Fatal("running worker should be healthy")
	}
	worker.state.Store(int32(WorkerStateStopped))
	if worker.IsHealthy(context.Background()) {
		t.Fatal("stopped worker should be unhealthy")
	}
}

func TestPoolConnect(t *testing.T) {
	socketPath := tempSocketPath(t, "connect")
	stopServer := startUnixServer(t, socketPath, func(request protocol.Request) *protocol.Response {
		response, _ := protocol.NewResponse(request.ID, map[string]string{"ok": "yes"})
		return response
	})
	t.Cleanup(stopServer)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{newStubWorker(socketPath, true)})
	conn, err := pool.dialSocket(socketPath)
	if err != nil {
		t.Fatalf("connect failed: %v", err)
	}
	_ = conn.Close()
	if _, err := pool.dialSocket(filepath.Join(t.TempDir(), "missing.sock")); err == nil {
		t.Fatal("expected connect error")
	}
}

func TestPoolCallAfterShutdown(t *testing.T) {
	worker := newStubWorker("", true)
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{worker})
	pool.hasShutdownStarted.Store(true)
	err := pool.Call(context.Background(), "echo", map[string]string{"msg": "x"}, &map[string]any{})
	if err == nil {
		t.Fatal("expected shutdown error")
	}
}

func TestMonitorCancellationDoesNotCancelCompleted(t *testing.T) {
	t.Helper()
	pool := newPoolWithWorkers(PoolConfig{Workers: 1, MaxInFlight: 1}, []workerHandle{newStubWorker("", true)})
	completedRequest := &activeRequest{id: 4, callDone: make(chan struct{})}
	close(completedRequest.callDone)
	pool.monitorCancellation(context.Background(), completedRequest)
}
