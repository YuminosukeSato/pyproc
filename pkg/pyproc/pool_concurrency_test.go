package pyproc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

func TestPoolCall_SerializesPerWorker(t *testing.T) {
	socketPaths := []string{
		tempSocketPath(t, "serial-w0"),
		tempSocketPath(t, "serial-w1"),
	}
	var overlappingCalls atomic.Int32
	for _, socketPath := range socketPaths {
		workerSocket := socketPath
		var activeCalls atomic.Int32
		stopServer := startUnixServer(t, workerSocket, func(request protocol.Request) *protocol.Response {
			if activeCalls.Add(1) > 1 {
				overlappingCalls.Add(1)
			}
			time.Sleep(120 * time.Millisecond)
			activeCalls.Add(-1)
			response, _ := protocol.NewResponse(request.ID, map[string]bool{"ok": true})
			return response
		})
		t.Cleanup(stopServer)
	}

	workers := []workerHandle{
		newStubWorker(socketPaths[0], true),
		newStubWorker(socketPaths[1], true),
	}
	pool := newPoolWithWorkers(PoolConfig{
		Workers:              2,
		MaxInFlight:          4,
		MaxInFlightPerWorker: 1,
		HealthInterval:       10 * time.Millisecond,
	}, workers)
	for _, pooledWorker := range pool.workers {
		pooledWorker.passedHealthCheck.Store(true)
	}

	var callsWG sync.WaitGroup
	for i := 0; i < 4; i++ {
		callsWG.Add(1)
		go func() {
			defer callsWG.Done()
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := pool.Call(ctx, "echo", map[string]string{"msg": "x"}, &map[string]any{}); err != nil {
				t.Errorf("call failed: %v", err)
			}
		}()
	}
	callsWG.Wait()

	if overlappingCalls.Load() != 0 {
		t.Fatalf("expected no concurrent requests per worker, got %d", overlappingCalls.Load())
	}
}

func TestPoolCall_OversubscribeBlocksWithContext(t *testing.T) {
	socketPath := tempSocketPath(t, "oversub")
	firstCallStarted := make(chan struct{})
	var requestCount atomic.Int32
	stopServer := startUnixServer(t, socketPath, func(request protocol.Request) *protocol.Response {
		if requestCount.Add(1) == 1 {
			close(firstCallStarted)
			time.Sleep(200 * time.Millisecond)
		}
		response, _ := protocol.NewResponse(request.ID, map[string]bool{"ok": true})
		return response
	})
	t.Cleanup(stopServer)

	workers := []workerHandle{newStubWorker(socketPath, true)}
	pool := newPoolWithWorkers(PoolConfig{
		Workers:              1,
		MaxInFlight:          2,
		MaxInFlightPerWorker: 1,
	}, workers)
	pool.workers[0].passedHealthCheck.Store(true)

	firstCallErrCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		firstCallErrCh <- pool.Call(ctx, "echo", map[string]string{"msg": "first"}, &map[string]any{})
	}()

	<-firstCallStarted

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	secondCallErr := pool.Call(ctx, "echo", map[string]string{"msg": "second"}, &map[string]any{})
	if secondCallErr == nil {
		t.Fatal("expected deadline exceeded for oversubscribed call")
	}
	if !errors.Is(secondCallErr, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", secondCallErr)
	}

	if firstCallErr := <-firstCallErrCh; firstCallErr != nil {
		t.Fatalf("first call failed: %v", firstCallErr)
	}
}

func TestPoolCall_ShutdownConcurrent(t *testing.T) {
	socketPath := tempSocketPath(t, "shutdown")
	callStarted := make(chan struct{})
	stopServer := startUnixServer(t, socketPath, func(request protocol.Request) *protocol.Response {
		close(callStarted)
		time.Sleep(150 * time.Millisecond)
		response, _ := protocol.NewResponse(request.ID, map[string]bool{"ok": true})
		return response
	})
	t.Cleanup(stopServer)

	workers := []workerHandle{newStubWorker(socketPath, true)}
	pool := newPoolWithWorkers(PoolConfig{
		Workers:              1,
		MaxInFlight:          1,
		MaxInFlightPerWorker: 1,
	}, workers)
	pool.workers[0].passedHealthCheck.Store(true)

	callErrCh := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		callErrCh <- pool.Call(ctx, "echo", map[string]string{"msg": "x"}, &map[string]any{})
	}()

	<-callStarted

	if err := pool.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}

	if callErr := <-callErrCh; callErr != nil {
		t.Fatalf("call failed during shutdown: %v", callErr)
	}
}
