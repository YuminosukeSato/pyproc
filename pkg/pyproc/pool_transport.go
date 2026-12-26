package pyproc

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YuminosukeSato/pyproc/internal/protocol"
)

// TransportPool manages a pool of transports for load balancing
type TransportPool struct {
	transports         []Transport
	nextTransportIndex atomic.Uint64
	logger             *Logger
	transportsMu       sync.RWMutex
}

// NewTransportPool creates a new transport pool
func NewTransportPool(configs []TransportConfig, logger *Logger) (*TransportPool, error) {
	if len(configs) == 0 {
		return nil, errors.New("at least one transport config is required")
	}

	pool := &TransportPool{
		transports: make([]Transport, 0, len(configs)),
		logger:     logger,
	}

	for transportIndex, config := range configs {
		transport, err := NewTransport(config, logger)
		if err != nil {
			// Clean up already created transports
			for _, createdTransport := range pool.transports {
				_ = createdTransport.Close()
			}
			return nil, fmt.Errorf("failed to create transport %d: %w", transportIndex, err)
		}
		pool.transports = append(pool.transports, transport)
	}

	return pool, nil
}

// Call selects a transport and makes a call
func (p *TransportPool) Call(ctx context.Context, req *protocol.Request) (*protocol.Response, error) {
	p.transportsMu.RLock()
	defer p.transportsMu.RUnlock()

	if len(p.transports) == 0 {
		return nil, errors.New("no transports available")
	}

	// Try round-robin with fallback
	startIndex := p.nextTransportIndex.Add(1) - 1
	for offset := 0; offset < len(p.transports); offset++ {
		transportIndex := (startIndex + uint64(offset)) % uint64(len(p.transports))
		transport := p.transports[transportIndex]

		if transport.IsHealthy() {
			response, err := transport.Call(ctx, req)
			if err == nil {
				return response, nil
			}
			p.logger.Warn("transport call failed, trying next",
				"index", transportIndex,
				"error", err)
		}
	}

	return nil, errors.New("all transports failed")
}

// Close closes all transports in the pool
func (p *TransportPool) Close() error {
	p.transportsMu.Lock()
	defer p.transportsMu.Unlock()

	var closeErrors []error
	for transportIndex, transport := range p.transports {
		if err := transport.Close(); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("transport %d: %w", transportIndex, err))
		}
	}

	p.transports = nil

	if len(closeErrors) > 0 {
		return fmt.Errorf("failed to close transports: %v", closeErrors)
	}
	return nil
}

// Health returns the health status of the pool
func (p *TransportPool) Health() (healthy, total int) {
	p.transportsMu.RLock()
	defer p.transportsMu.RUnlock()

	total = len(p.transports)
	for _, transport := range p.transports {
		if transport.IsHealthy() {
			healthy++
		}
	}
	return
}

// PoolWithTransport updates the Pool to use Transport interface
type PoolWithTransport struct {
	opts               PoolOptions
	logger             *Logger
	transportPool      *TransportPool
	workers            []*Worker // Still manage worker processes
	hasShutdownStarted atomic.Bool
	healthMonitorWG    sync.WaitGroup

	// Backpressure control
	poolSlots chan struct{}

	// Health monitoring
	healthMu          sync.RWMutex
	healthStatus      HealthStatus
	stopHealthMonitor context.CancelFunc
}

// NewPoolWithTransport creates a new pool using the Transport interface
func NewPoolWithTransport(opts PoolOptions, logger *Logger) (*PoolWithTransport, error) {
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

	pool := &PoolWithTransport{
		opts:      opts,
		logger:    logger,
		workers:   make([]*Worker, opts.Config.Workers),
		poolSlots: make(chan struct{}, opts.Config.MaxInFlight),
	}

	// Create workers (they still manage the Python processes)
	for workerIndex := 0; workerIndex < opts.Config.Workers; workerIndex++ {
		workerConfig := opts.WorkerConfig
		workerConfig.ID = fmt.Sprintf("worker-%d", workerIndex)
		workerConfig.SocketPath = fmt.Sprintf("%s-%d", opts.WorkerConfig.SocketPath, workerIndex)
		if workerConfig.StartTimeout == 0 {
			workerConfig.StartTimeout = 5 * time.Second
		}
		// Security configuration will be handled in WorkerConfig directly

		worker := NewWorker(workerConfig, logger)
		pool.workers[workerIndex] = worker
	}

	return pool, nil
}

// Start starts all workers and creates transports
func (p *PoolWithTransport) Start(ctx context.Context) error {
	p.logger.Info("starting worker pool with transports", "workers", p.opts.Config.Workers)

	// Start all workers
	for workerIndex, worker := range p.workers {
		if err := worker.Start(ctx); err != nil {
			// Stop already started workers
			for startedIndex := 0; startedIndex < workerIndex; startedIndex++ {
				_ = p.workers[startedIndex].Stop()
			}
			return fmt.Errorf("failed to start worker %d: %w", workerIndex, err)
		}
	}

	// Give workers time to stabilize
	time.Sleep(100 * time.Millisecond)

	// Create transport configurations for each worker
	transportConfigs := make([]TransportConfig, len(p.workers))
	for workerIndex, worker := range p.workers {
		transportConfigs[workerIndex] = TransportConfig{
			Type:    "uds",
			Address: worker.GetSocketPath(),
			Options: map[string]interface{}{
				"timeout":      5 * time.Second,
				"idle_timeout": 30 * time.Second,
				"verify_peer":  worker.verifyPeer,
			},
		}
	}

	// Create transport pool
	transportPool, err := NewTransportPool(transportConfigs, p.logger)
	if err != nil {
		// Stop all workers if transport creation fails
		for _, worker := range p.workers {
			_ = worker.Stop()
		}
		return fmt.Errorf("failed to create transport pool: %w", err)
	}
	p.transportPool = transportPool

	// Start health monitoring
	healthCtx, stopMonitor := context.WithCancel(context.Background())
	p.stopHealthMonitor = stopMonitor
	p.healthMonitorWG.Add(1)
	go p.monitorTransportHealth(healthCtx)

	// Initial health check
	p.refreshTransportHealth()
	p.logger.Info("worker pool with transports started successfully")
	return nil
}

// Call invokes a method using the transport pool
func (p *PoolWithTransport) Call(ctx context.Context, method string, input interface{}, output interface{}) error {
	if p.hasShutdownStarted.Load() {
		return errors.New("pool is shut down")
	}

	// Reserve a pool-wide call slot.
	select {
	case p.poolSlots <- struct{}{}:
		defer func() { <-p.poolSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}

	// Create request
	request, err := protocol.NewRequest(0, method, input)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Call through transport pool
	response, err := p.transportPool.Call(ctx, request)
	if err != nil {
		return fmt.Errorf("transport call failed: %w", err)
	}

	if !response.OK {
		return response.Error()
	}

	return response.UnmarshalBody(output)
}

// Shutdown gracefully shuts down the pool
func (p *PoolWithTransport) Shutdown(_ context.Context) error {
	if !p.hasShutdownStarted.CompareAndSwap(false, true) {
		return nil // Already shutting down
	}

	p.logger.Info("shutting down worker pool with transports")

	// Cancel health monitoring
	if p.stopHealthMonitor != nil {
		p.stopHealthMonitor()
	}

	// Close transport pool
	if p.transportPool != nil {
		if err := p.transportPool.Close(); err != nil {
			p.logger.Error("failed to close transport pool", "error", err)
		}
	}

	// Stop all workers
	var workerStopErrors []error
	for workerIndex, worker := range p.workers {
		if err := worker.Stop(); err != nil {
			workerStopErrors = append(workerStopErrors, fmt.Errorf("worker %d: %w", workerIndex, err))
		}
	}

	// Wait for the health monitor to exit.
	p.healthMonitorWG.Wait()

	if len(workerStopErrors) > 0 {
		return fmt.Errorf("shutdown errors: %v", workerStopErrors)
	}

	p.logger.Info("worker pool with transports shut down successfully")
	return nil
}

// monitorTransportHealth periodically refreshes the pool's transport health snapshot.
func (p *PoolWithTransport) monitorTransportHealth(ctx context.Context) {
	defer p.healthMonitorWG.Done()

	healthTicker := time.NewTicker(p.opts.Config.HealthInterval)
	defer healthTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-healthTicker.C:
			p.refreshTransportHealth()
		}
	}
}

// refreshTransportHealth derives pool health from the transports.
func (p *PoolWithTransport) refreshTransportHealth() {
	healthyTransports, totalTransports := p.transportPool.Health()

	p.healthMu.Lock()
	p.healthStatus = HealthStatus{
		TotalWorkers:   totalTransports,
		HealthyWorkers: healthyTransports,
		LastCheck:      time.Now(),
	}
	p.healthMu.Unlock()

	if healthyTransports < totalTransports {
		p.logger.Warn("some transports are unhealthy",
			"healthy", healthyTransports, "total", totalTransports)
	}
}

// Health returns the current health status
func (p *PoolWithTransport) Health() HealthStatus {
	p.healthMu.RLock()
	defer p.healthMu.RUnlock()
	return p.healthStatus
}
