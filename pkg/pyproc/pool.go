package pyproc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/framing"
	"github.com/YuminosukeSato/pyproc/internal/protocol"
	"github.com/YuminosukeSato/pyproc/pkg/pyproc/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// PoolOptions provides additional options for creating a pool
type PoolOptions struct {
	Config       PoolConfig   // Base pool configuration
	WorkerConfig WorkerConfig // Configuration for each worker

	// ExternalMode, when true, tells the pool to connect to pre-existing
	// worker processes (e.g. Kubernetes sidecar containers) instead of
	// spawning child processes. ExternalSocketPaths must list the UDS paths.
	ExternalMode        bool
	ExternalSocketPaths []string

	// ExternalMaxRetries controls the number of connection retry attempts
	// for external workers. If zero, defaults to 10.
	ExternalMaxRetries int
	// ExternalRetryInterval is the initial retry interval for external
	// workers. Each retry doubles the interval. If zero, defaults to 500ms.
	ExternalRetryInterval time.Duration
}

type workerHandle interface {
	Start(context.Context) error
	Stop() error
	IsHealthy(context.Context) bool
	GetSocketPath() string
}

// Pool manages multiple Python workers with load balancing
type Pool struct {
	opts               PoolOptions
	logger             *Logger
	workers            []*poolWorker
	nextWorkerIndex    atomic.Uint64
	hasShutdownStarted atomic.Bool
	hasStarted         atomic.Bool
	activeCallsWG      sync.WaitGroup
	callAdmissionMu    sync.Mutex
	healthMonitorWG    sync.WaitGroup

	// Backpressure control
	poolSlots       chan struct{}
	workerSlotFreed chan struct{}
	shutdownCh      chan struct{}

	// Health monitoring
	healthMu          sync.RWMutex
	healthStatus      HealthStatus
	stopHealthMonitor context.CancelFunc

	// Request tracking for cancellation
	activeRequests   map[uint64]*activeRequest
	activeRequestsMu sync.RWMutex

	// Observability
	tracer trace.Tracer
}

// activeRequest tracks an in-flight request for cancellation support
type activeRequest struct {
	id          uint64
	workerIndex int
	conn        net.Conn
	finishOnce  sync.Once
	callDone    chan struct{}
}

// claimCompletion marks the request as completed and reports whether it won against
// cancellation. When it returns false the connection has been closed and must
// not be reused.
func (r *activeRequest) claimCompletion() bool {
	completedBeforeCancel := false
	r.finishOnce.Do(func() { completedBeforeCancel = true })
	return completedBeforeCancel
}

// cancelWriteTimeout bounds the best-effort cancellation message.
const cancelWriteTimeout = 100 * time.Millisecond

// poolWorker wraps a Worker with connection pooling
type poolWorker struct {
	handle            workerHandle
	idleConns         chan net.Conn
	callSlots         chan struct{}
	requestSequence   atomic.Uint64
	passedHealthCheck atomic.Bool
}

// HealthStatus represents the health of the pool
type HealthStatus struct {
	TotalWorkers   int
	HealthyWorkers int
	LastCheck      time.Time
}

// NewPool creates a new worker pool. When opts.ExternalMode is true the pool
// connects to pre-existing worker processes at the paths given in
// opts.ExternalSocketPaths instead of spawning child processes.
func NewPool(opts PoolOptions, logger *Logger) (*Pool, error) {
	if opts.ExternalMode {
		return newExternalPool(opts, logger)
	}

	if opts.Config.Workers <= 0 {
		return nil, errors.New("workers must be > 0")
	}
	if opts.Config.MaxInFlight <= 0 {
		opts.Config.MaxInFlight = 10
	}
	if opts.Config.MaxInFlightPerWorker <= 0 {
		opts.Config.MaxInFlightPerWorker = 1
	}
	if opts.Config.HealthInterval <= 0 {
		opts.Config.HealthInterval = 30 * time.Second
	}

	if logger == nil {
		logger = NewLogger(LoggingConfig{Level: "info", Format: "json"})
	}

	pool := &Pool{
		opts:            opts,
		logger:          logger,
		workers:         make([]*poolWorker, opts.Config.Workers),
		poolSlots:       make(chan struct{}, opts.Config.MaxInFlight),
		workerSlotFreed: make(chan struct{}, opts.Config.Workers*opts.Config.MaxInFlightPerWorker),
		shutdownCh:      make(chan struct{}),
		activeRequests:  make(map[uint64]*activeRequest),
	}

	// Create workers
	for workerIndex := 0; workerIndex < opts.Config.Workers; workerIndex++ {
		workerConfig := opts.WorkerConfig
		workerConfig.ID = fmt.Sprintf("worker-%d", workerIndex)
		workerConfig.SocketPath = fmt.Sprintf("%s-%d", opts.WorkerConfig.SocketPath, workerIndex)
		if workerConfig.StartTimeout == 0 {
			workerConfig.StartTimeout = 5 * time.Second
		}

		managedWorker := NewWorker(workerConfig, logger)
		pool.workers[workerIndex] = &poolWorker{
			handle:    managedWorker,
			idleConns: make(chan net.Conn, opts.Config.MaxInFlightPerWorker),
			callSlots: make(chan struct{}, opts.Config.MaxInFlightPerWorker),
		}
	}

	return pool, nil
}

// newExternalPool creates a pool that uses ExternalWorker instances.
func newExternalPool(opts PoolOptions, logger *Logger) (*Pool, error) {
	if len(opts.ExternalSocketPaths) == 0 {
		return nil, errors.New("ExternalSocketPaths must not be empty in ExternalMode")
	}

	workerCount := len(opts.ExternalSocketPaths)
	opts.Config.Workers = workerCount

	if opts.Config.MaxInFlight <= 0 {
		opts.Config.MaxInFlight = 10
	}
	if opts.Config.MaxInFlightPerWorker <= 0 {
		opts.Config.MaxInFlightPerWorker = 1
	}
	if opts.Config.HealthInterval <= 0 {
		opts.Config.HealthInterval = 30 * time.Second
	}

	if logger == nil {
		logger = NewLogger(LoggingConfig{Level: "info", Format: "json"})
	}

	pool := &Pool{
		opts:            opts,
		logger:          logger,
		workers:         make([]*poolWorker, workerCount),
		poolSlots:       make(chan struct{}, opts.Config.MaxInFlight),
		workerSlotFreed: make(chan struct{}, workerCount*opts.Config.MaxInFlightPerWorker),
		shutdownCh:      make(chan struct{}),
		activeRequests:  make(map[uint64]*activeRequest),
	}

	for workerIndex, socketPath := range opts.ExternalSocketPaths {
		externalWorker := NewExternalWorkerWithOptions(ExternalWorkerOptions{
			SocketPath:     socketPath,
			ConnectTimeout: opts.WorkerConfig.StartTimeout,
			MaxRetries:     opts.ExternalMaxRetries,
			RetryInterval:  opts.ExternalRetryInterval,
		})
		pool.workers[workerIndex] = &poolWorker{
			handle:    externalWorker,
			idleConns: make(chan net.Conn, opts.Config.MaxInFlightPerWorker),
			callSlots: make(chan struct{}, opts.Config.MaxInFlightPerWorker),
		}
	}

	return pool, nil
}

// WithTracer sets the OpenTelemetry tracer for the pool.
// This enables distributed tracing for all Pool.Call() operations.
// If not set, no tracing will be performed (zero overhead).
func (p *Pool) WithTracer(tracer trace.Tracer) *Pool {
	p.tracer = tracer
	return p
}

// Start starts all workers in the pool
func (p *Pool) Start(ctx context.Context) error {
	p.logger.Info("starting worker pool", "workers", p.opts.Config.Workers)

	// Start all workers
	for workerIndex, worker := range p.workers {
		if err := worker.handle.Start(ctx); err != nil {
			// Stop already started workers
			for startedIndex := 0; startedIndex < workerIndex; startedIndex++ {
				_ = p.workers[startedIndex].handle.Stop()
			}
			return fmt.Errorf("failed to start worker %d: %w", workerIndex, err)
		}
		// The first health check marks workers healthy.
	}

	// Pre-populate connection pools (synchronous to avoid race conditions)
	// We do minimal pre-population to reduce startup latency while avoiding complexity
	for _, worker := range p.workers {
		// Pre-populate just one connection per worker for faster first call
		initialConn, err := p.connectWorker(worker.handle)
		if err != nil {
			p.logger.Debug("failed to pre-populate connection", "error", err)
			continue
		}

		select {
		case worker.idleConns <- initialConn:
		default:
			// Pool is full (shouldn't happen with MaxInFlightPerWorker=1), close connection
			if closeErr := initialConn.Close(); closeErr != nil {
				p.logger.Error("failed to close connection", "error", closeErr)
			}
		}
	}

	// Give workers time to stabilize before health check
	time.Sleep(100 * time.Millisecond)

	// Start health monitoring
	healthCtx, stopMonitor := context.WithCancel(context.Background())
	p.stopHealthMonitor = stopMonitor
	p.healthMonitorWG.Add(1)
	go p.monitorWorkerHealth(healthCtx)

	// Initial health check
	p.refreshWorkerHealth()

	p.hasStarted.Store(true)
	p.logger.Info("worker pool started successfully")
	return nil
}

// Call invokes a method on one of the workers using round-robin
func (p *Pool) Call(ctx context.Context, method string, input interface{}, output interface{}) error {
	// Start tracing span if tracer is configured
	var span trace.Span
	if p.tracer != nil {
		ctx, span = p.tracer.Start(ctx, "pyproc.Pool.Call",
			trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(
				attribute.String("pyproc.method", method),
			),
		)
		defer func() {
			// Span will be ended here, status is set in error paths
			span.End()
		}()
	}

	p.callAdmissionMu.Lock()
	if p.hasShutdownStarted.Load() {
		p.callAdmissionMu.Unlock()
		err := errors.New("pool is shut down")
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return err
	}
	p.activeCallsWG.Add(1)
	p.callAdmissionMu.Unlock()
	defer p.activeCallsWG.Done()

	// Reserve a pool-wide call slot.
	select {
	case p.poolSlots <- struct{}{}:
		defer func() { <-p.poolSlots }()
	case <-ctx.Done():
		err := ctx.Err()
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return err
	case <-p.shutdownCh:
		err := errors.New("pool is shut down")
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return err
	}

	selectedWorker, workerIndex, err := p.acquireWorkerSlot(ctx)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		return err
	}
	defer func() {
		<-selectedWorker.callSlots
		p.signalWorkerSlotFreed()
	}()

	// Add worker ID to span attributes
	if span != nil {
		span.SetAttributes(attribute.Int("pyproc.worker_id", workerIndex))
	}

	// Get connection from pool
	var conn net.Conn
	select {
	case idleConn, poolOpen := <-selectedWorker.idleConns:
		if !poolOpen {
			err := errors.New("connection pool closed")
			if span != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			return err
		}
		conn = idleConn
	default:
		// Create new connection if pool is empty
		var connectErr error
		conn, connectErr = p.connectWorker(selectedWorker.handle)
		if connectErr != nil {
			if span != nil {
				span.RecordError(connectErr)
				span.SetStatus(codes.Error, "failed to connect")
			}
			return fmt.Errorf("failed to connect: %w", connectErr)
		}
	}

	// Generate request ID
	requestID := selectedWorker.requestSequence.Add(1)

	// Track active request for cancellation
	trackedRequest := &activeRequest{
		id:          requestID,
		workerIndex: workerIndex,
		conn:        conn,
		callDone:    make(chan struct{}),
	}
	p.activeRequestsMu.Lock()
	p.activeRequests[requestID] = trackedRequest
	p.activeRequestsMu.Unlock()

	// Monitor context for cancellation
	go p.monitorCancellation(ctx, trackedRequest)

	// Skip cleanup if the caller closed the connection or cancellation took ownership.
	skipConnCleanup := false

	// Clean up active request and return connection on exit
	defer func() {
		// A cancellation that already started owns the connection
		if !trackedRequest.claimCompletion() {
			skipConnCleanup = true
		}
		close(trackedRequest.callDone)
		p.activeRequestsMu.Lock()
		delete(p.activeRequests, requestID)
		p.activeRequestsMu.Unlock()

		// Return reusable connections to the pool unless shutdown has started.
		if !skipConnCleanup && !p.hasShutdownStarted.Load() {
			select {
			case selectedWorker.idleConns <- conn:
			default:
				_ = conn.Close()
			}
		} else if !skipConnCleanup {
			_ = conn.Close()
		}
	}()

	// Send request
	request, err := protocol.NewRequest(requestID, method, input)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "failed to create request")
		}
		return err
	}

	// Inject trace context into request headers if tracing is enabled
	if span != nil {
		if request.Headers == nil {
			request.Headers = make(map[string]string)
		}
		telemetry.InjectTraceContext(ctx, request.Headers)
	}

	// For now, send in legacy format for backward compatibility
	// TODO: Switch to wrapped format once Python side is fully tested
	framer := framing.NewFramer(conn)
	encodedRequest, err := request.Marshal()
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "failed to marshal request")
		}
		return err
	}

	if writeErr := framer.WriteMessage(encodedRequest); writeErr != nil {
		skipConnCleanup = true
		_ = conn.Close() // Connection is bad, don't return to pool
		if ctx.Err() != nil {
			writeErr = ctx.Err()
		}
		if span != nil {
			span.RecordError(writeErr)
			span.SetStatus(codes.Error, "failed to send request")
		}
		return writeErr
	}

	// Read response
	encodedResponse, err := framer.ReadMessage()
	if err != nil {
		// Check if error is due to cancellation
		select {
		case <-ctx.Done():
			skipConnCleanup = true
			ctxErr := ctx.Err()
			if span != nil {
				span.RecordError(ctxErr)
				span.SetStatus(codes.Error, ctxErr.Error())
			}
			return ctxErr
		default:
			skipConnCleanup = true
			_ = conn.Close() // Connection is bad, don't return to pool
			if span != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, "failed to read response")
			}
			return err
		}
	}

	// For now, handle legacy format
	// TODO: Switch to wrapped format once Python side is fully tested
	var response protocol.Response
	if err := response.Unmarshal(encodedResponse); err != nil {
		responseErr := fmt.Errorf("failed to unmarshal response: %w", err)
		if span != nil {
			span.RecordError(responseErr)
			span.SetStatus(codes.Error, "unmarshal failed")
		}
		return responseErr
	}

	if !response.OK {
		workerErr := response.Error()
		if span != nil {
			span.RecordError(workerErr)
			span.SetStatus(codes.Error, "python worker error")
		}
		return workerErr
	}

	// Handle special methods for testing
	if method == "echo_worker_id" {
		// Add worker ID to response
		var echoResult map[string]interface{}
		if err := json.Unmarshal(response.Body, &echoResult); err == nil {
			echoResult["worker_id"] = float64(workerIndex)
			bodyWithWorkerID, _ := json.Marshal(echoResult)
			response.Body = bodyWithWorkerID
		}
	}

	err = response.UnmarshalBody(output)
	if err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "failed to unmarshal output")
		}
		return err
	}

	// Success: set span status to OK
	if span != nil {
		span.SetStatus(codes.Ok, "")
	}
	return nil
}

// Shutdown gracefully shuts down all workers
func (p *Pool) Shutdown(_ context.Context) error {
	if !p.hasShutdownStarted.CompareAndSwap(false, true) {
		return nil // Already shutting down
	}
	close(p.shutdownCh)

	p.logger.Info("shutting down worker pool")

	// Cancel health monitoring
	if p.stopHealthMonitor != nil {
		p.stopHealthMonitor()
	}

	// Wait for in-flight calls to complete before closing pools.
	// The lock ensures all in-progress Call() goroutines have finished
	// their activeCallsWG.Add(1) before we start waiting.
	p.callAdmissionMu.Lock()
	p.activeCallsWG.Wait()
	p.callAdmissionMu.Unlock()

	// Close all connection pools
	for _, worker := range p.workers {
		close(worker.idleConns)
		for conn := range worker.idleConns {
			_ = conn.Close()
		}
	}

	// Stop all workers
	var workerStopErrors []error
	for workerIndex, worker := range p.workers {
		if err := worker.handle.Stop(); err != nil {
			workerStopErrors = append(workerStopErrors, fmt.Errorf("worker %d: %w", workerIndex, err))
		}
	}

	// Wait for the health monitor to exit.
	p.healthMonitorWG.Wait()

	if len(workerStopErrors) > 0 {
		return fmt.Errorf("shutdown errors: %v", workerStopErrors)
	}

	p.logger.Info("worker pool shut down successfully")
	return nil
}

func (p *Pool) signalWorkerSlotFreed() {
	select {
	case p.workerSlotFreed <- struct{}{}:
	default:
	}
}

func (p *Pool) acquireWorkerSlot(ctx context.Context) (*poolWorker, int, error) {
	workers := p.workers
	if len(workers) == 0 {
		return nil, -1, errors.New("no workers available")
	}

	for {
		startIndex := int(p.nextWorkerIndex.Add(1) - 1)
		hasHealthyWorker := false

		for offset := 0; offset < len(workers); offset++ {
			workerIndex := (startIndex + offset) % len(workers)
			candidate := workers[workerIndex]
			if !candidate.passedHealthCheck.Load() {
				continue
			}
			hasHealthyWorker = true
			select {
			case candidate.callSlots <- struct{}{}:
				return candidate, workerIndex, nil
			default:
			}
		}

		if !hasHealthyWorker {
			return nil, -1, errors.New("no healthy workers available")
		}

		select {
		case <-ctx.Done():
			return nil, -1, ctx.Err()
		case <-p.shutdownCh:
			return nil, -1, errors.New("pool is shut down")
		case <-p.workerSlotFreed:
		}
	}
}

// Health returns the current health status of the pool
func (p *Pool) Health() HealthStatus {
	p.healthMu.RLock()
	defer p.healthMu.RUnlock()
	return p.healthStatus
}

// IsHealthy checks if a worker is healthy
func (w *Worker) IsHealthy(_ context.Context) bool {
	// Check if process is running
	if w.state.Load() != int32(WorkerStateRunning) {
		return false
	}

	// For now, just check if the process is running
	// TODO: Implement actual health RPC call
	return w.IsRunning()
}

// dialSocket establishes a connection to a worker
func (p *Pool) dialSocket(socketPath string) (net.Conn, error) {
	conn, err := net.Dial("unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to %s: %w", socketPath, err)
	}
	return conn, nil
}

// connectWorker connects to a worker of this pool. Workers spawned by the pool
// are verified on every new connection, not only at startup.
func (p *Pool) connectWorker(worker workerHandle) (net.Conn, error) {
	conn, err := p.dialSocket(worker.GetSocketPath())
	if err != nil {
		return nil, err
	}
	if managedWorker, ok := worker.(*Worker); ok {
		if err := managedWorker.verifyPeer(conn); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	return conn, nil
}

// monitorWorkerHealth periodically refreshes the cached health of each worker.
func (p *Pool) monitorWorkerHealth(ctx context.Context) {
	defer p.healthMonitorWG.Done()

	healthTicker := time.NewTicker(p.opts.Config.HealthInterval)
	defer healthTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-healthTicker.C:
			p.refreshWorkerHealth()
		}
	}
}

// refreshWorkerHealth checks each worker and updates the pool health snapshot.
func (p *Pool) refreshWorkerHealth() {
	healthyWorkerCount := 0
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, worker := range p.workers {
		if worker.handle.IsHealthy(ctx) {
			worker.passedHealthCheck.Store(true)
			healthyWorkerCount++
		} else {
			worker.passedHealthCheck.Store(false)
		}
	}

	p.healthMu.Lock()
	p.healthStatus = HealthStatus{
		TotalWorkers:   len(p.workers),
		HealthyWorkers: healthyWorkerCount,
		LastCheck:      time.Now(),
	}
	p.healthMu.Unlock()

	if healthyWorkerCount < len(p.workers) {
		p.logger.Warn("some workers are unhealthy",
			"healthy", healthyWorkerCount, "total", len(p.workers))
	}
}

// monitorCancellation monitors the context and sends cancellation if needed
func (p *Pool) monitorCancellation(ctx context.Context, trackedRequest *activeRequest) {
	select {
	case <-ctx.Done():
		// Context was cancelled, send cancellation message and close connection
		trackedRequest.finishOnce.Do(func() {
			p.logger.Debug("context cancelled, sending cancellation", "request_id", trackedRequest.id)
			// Try to send cancellation message first
			p.sendCancellation(trackedRequest)
			// Then close the connection to ensure cancellation
			if trackedRequest.conn != nil {
				_ = trackedRequest.conn.Close()
			}
		})
	case <-trackedRequest.callDone:
		// Request completed normally
		return
	}
}

// sendCancellation sends a cancellation message to the Python worker
func (p *Pool) sendCancellation(trackedRequest *activeRequest) {
	p.logger.Debug("sending cancellation", "request_id", trackedRequest.id)

	// Create cancellation request
	cancelRequest := protocol.NewCancellationRequest(trackedRequest.id, "context cancelled")

	// Wrap in message envelope
	cancelEnvelope, err := protocol.WrapMessage(protocol.MessageTypeCancellation, cancelRequest)
	if err != nil {
		p.logger.Error("failed to create cancellation message", "error", err)
		return
	}

	// Marshal to JSON
	encodedCancellation, err := json.Marshal(cancelEnvelope)
	if err != nil {
		p.logger.Error("failed to marshal cancellation message", "error", err)
		return
	}

	// Send cancellation message using the same connection
	// This is best-effort, if it fails we still close the connection
	// The deadline also unblocks a request write stuck on a worker that stopped reading
	_ = trackedRequest.conn.SetWriteDeadline(time.Now().Add(cancelWriteTimeout))
	framer := framing.NewFramer(trackedRequest.conn)
	if err := framer.WriteMessage(encodedCancellation); err != nil {
		p.logger.Debug("failed to send cancellation message, will rely on connection close", "error", err)
	}
}
