package pyproc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// WorkerState represents the state of a worker
type WorkerState int32

const (
	// WorkerStateStopped indicates the worker is not running
	WorkerStateStopped WorkerState = iota
	// WorkerStateStarting indicates the worker is in the process of starting
	WorkerStateStarting
	// WorkerStateRunning indicates the worker is running and ready to accept requests
	WorkerStateRunning
	// WorkerStateStopping indicates the worker is in the process of stopping
	WorkerStateStopping
)

// WorkerConfig defines configuration for a single worker
type WorkerConfig struct {
	ID           string
	SocketPath   string
	PythonExec   string
	WorkerScript string
	Env          map[string]string
	StartTimeout time.Duration
}

// Worker represents a single Python worker process
type Worker struct {
	cfg    WorkerConfig
	logger *Logger

	cmd      *exec.Cmd
	cmdMu    sync.RWMutex
	waitOnce sync.Once
	waitErr  error
	state    atomic.Int32
	pid      atomic.Int32

	stopRequested chan struct{}
	monitorDone   chan struct{}
}

// NewWorker creates a new worker instance
func NewWorker(cfg WorkerConfig, logger *Logger) *Worker {
	if logger == nil {
		logger = NewLogger(LoggingConfig{Level: "info", Format: "text"})
	}

	return &Worker{
		cfg:           cfg,
		logger:        logger.WithWorker(cfg.ID),
		stopRequested: make(chan struct{}),
		monitorDone:   make(chan struct{}),
	}
}

// Start starts the worker process
func (w *Worker) Start(ctx context.Context) error {
	if !w.state.CompareAndSwap(int32(WorkerStateStopped), int32(WorkerStateStarting)) {
		return fmt.Errorf("worker already started or starting")
	}

	w.logger.InfoContext(ctx, "Starting worker",
		"socket_path", w.cfg.SocketPath,
		"script", w.cfg.WorkerScript)

	// Reset wait-related fields for new process
	w.cmdMu.Lock()
	w.waitOnce = sync.Once{}
	w.waitErr = nil
	w.cmdMu.Unlock()

	// Clean up any existing socket file. A leftover we cannot remove may belong
	// to someone else, so starting anyway could connect us to a foreign process.
	if err := removeStaleSocket(w.cfg.SocketPath); err != nil {
		w.state.Store(int32(WorkerStateStopped))
		return fmt.Errorf("failed to prepare worker socket: %w", err)
	}

	// Create the command
	cmd := exec.CommandContext(ctx, w.cfg.PythonExec, w.cfg.WorkerScript)

	// Set environment variables
	cmd.Env = os.Environ()
	for envName, envValue := range w.cfg.Env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%s", envName, envValue))
	}
	cmd.Env = append(cmd.Env, fmt.Sprintf("PYPROC_SOCKET_PATH=%s", w.cfg.SocketPath))

	// Capture output for debugging
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	// Start the process
	if err := cmd.Start(); err != nil {
		w.state.Store(int32(WorkerStateStopped))
		return fmt.Errorf("failed to start worker process: %w", err)
	}

	w.cmdMu.Lock()
	w.cmd = cmd
	w.cmdMu.Unlock()

	w.pid.Store(int32(cmd.Process.Pid))
	w.logger.InfoContext(ctx, "Worker process started", "pid", cmd.Process.Pid)

	// Start monitoring goroutine
	monitorDone := w.monitorDone
	go w.monitorProcess()

	// Wait for the socket to be available
	readinessResult := make(chan error, 1)
	go func() {
		socketProbeTicker := time.NewTicker(100 * time.Millisecond)
		defer socketProbeTicker.Stop()

		startupTimeout := time.After(w.cfg.StartTimeout)
		for {
			select {
			case <-socketProbeTicker.C:
				// Try to connect to the socket
				probeConn, err := net.Dial("unix", w.cfg.SocketPath)
				if err == nil {
					// Never report ready on a socket owned by someone else
					err = w.verifyPeer(probeConn)
					_ = probeConn.Close()
					readinessResult <- err
					return
				}
			case <-monitorDone:
				readinessResult <- errors.New("worker process exited before its socket was ready")
				return
			case <-startupTimeout:
				readinessResult <- fmt.Errorf("worker start timeout after %v", w.cfg.StartTimeout)
				return
			case <-ctx.Done():
				readinessResult <- ctx.Err()
				return
			}
		}
	}()

	// Wait for socket to be ready
	if readinessErr := <-readinessResult; readinessErr != nil {
		if stopErr := w.Stop(); stopErr != nil {
			w.logger.Error("failed to stop worker after socket error", "error", stopErr)
		}
		return readinessErr
	}

	w.state.Store(int32(WorkerStateRunning))
	w.logger.InfoContext(ctx, "Worker ready")

	return nil
}

// verifyPeer checks that the process listening on the worker socket is the one
// this Worker spawned, or at least runs as the same user. Without this check a
// local user who binds the path first could impersonate the worker.
func (w *Worker) verifyPeer(conn net.Conn) error {
	peer, err := peerCredentials(conn)
	if err != nil {
		return fmt.Errorf("failed to verify worker socket peer: %w", err)
	}
	if !isTrustedPeer(peer, uint32(os.Geteuid()), w.pid.Load()) {
		return fmt.Errorf("worker socket %s is owned by unexpected peer (uid %d)", w.cfg.SocketPath, peer.UID)
	}
	return nil
}

// isTrustedPeer accepts a peer that runs as expectedUID, or that is the spawned process
// itself, which may have dropped privileges before binding the socket.
func isTrustedPeer(peer *PeerCredentials, expectedUID uint32, workerPID int32) bool {
	return peer.UID == expectedUID || (workerPID != 0 && peer.PID == workerPID)
}

// removeStaleSocket removes a leftover Unix domain socket at socketPath. It refuses to
// delete anything that is not a socket.
func removeStaleSocket(socketPath string) error {
	fileInfo, err := os.Lstat(socketPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("failed to stat socket path: %w", err)
	}
	if fileInfo.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refusing to remove %s: not a socket", socketPath)
	}
	if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove existing socket: %w", err)
	}
	return nil
}

// Stop stops the worker process
func (w *Worker) Stop() error {
	if !w.state.CompareAndSwap(int32(WorkerStateRunning), int32(WorkerStateStopping)) {
		// Also try from starting state
		if !w.state.CompareAndSwap(int32(WorkerStateStarting), int32(WorkerStateStopping)) {
			return nil // Already stopped or stopping
		}
	}

	w.logger.Info("Stopping worker")

	// Signal stop
	close(w.stopRequested)

	// Get the command
	w.cmdMu.RLock()
	cmd := w.cmd
	w.cmdMu.RUnlock()

	if cmd != nil && cmd.Process != nil {
		// Try graceful shutdown first
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			w.logger.Warn("Failed to send interrupt signal", "error", err)
		}

		// Wait for process to exit with timeout
		exitResult := make(chan error, 1)
		go func() {
			exitResult <- w.waitForExit()
		}()

		select {
		case <-exitResult:
			// Process exited gracefully
		case <-time.After(5 * time.Second):
			// Force kill after timeout
			w.logger.Warn("Worker did not exit gracefully, forcing kill")
			if err := cmd.Process.Kill(); err != nil {
				w.logger.Error("Failed to kill worker process", "error", err)
			}
			<-exitResult // Wait for process to be reaped
		}
	}

	// Clean up socket file
	if err := os.Remove(w.cfg.SocketPath); err != nil && !os.IsNotExist(err) {
		w.logger.Warn("Failed to remove socket file", "error", err)
	}

	// Wait for monitor to finish
	<-w.monitorDone

	w.state.Store(int32(WorkerStateStopped))
	w.pid.Store(0)
	w.logger.Info("Worker stopped")

	return nil
}

// waitForExit wraps cmd.Wait() to ensure it's called only once
func (w *Worker) waitForExit() error {
	w.cmdMu.RLock()
	cmd := w.cmd
	w.cmdMu.RUnlock()

	if cmd != nil {
		w.waitOnce.Do(func() {
			err := cmd.Wait()
			w.cmdMu.Lock()
			w.waitErr = err
			w.cmdMu.Unlock()
		})
	}

	w.cmdMu.RLock()
	err := w.waitErr
	w.cmdMu.RUnlock()
	return err
}

// Restart restarts the worker process
func (w *Worker) Restart(ctx context.Context) error {
	w.logger.InfoContext(ctx, "Restarting worker")

	if err := w.Stop(); err != nil {
		return fmt.Errorf("failed to stop worker: %w", err)
	}

	// Reset channels for new process
	// Note: We don't reset waitOnce here as it can cause race conditions
	// Each new process will get its own waitOnce via Start()
	w.stopRequested = make(chan struct{})
	w.monitorDone = make(chan struct{})

	if err := w.Start(ctx); err != nil {
		return fmt.Errorf("failed to start worker: %w", err)
	}

	return nil
}

// monitorProcess watches the worker process and handles unexpected exits
func (w *Worker) monitorProcess() {
	defer close(w.monitorDone)

	w.cmdMu.RLock()
	cmd := w.cmd
	w.cmdMu.RUnlock()

	if cmd == nil {
		return
	}

	// Wait for either stop signal or process exit
	exitResult := make(chan error, 1)
	go func() {
		exitResult <- w.waitForExit()
	}()

	select {
	case <-w.stopRequested:
		// Normal stop requested
		return
	case exitErr := <-exitResult:
		// Process exited unexpectedly
		if w.state.Load() == int32(WorkerStateRunning) {
			if exitErr != nil {
				w.logger.Error("Worker process exited unexpectedly", "error", exitErr)
			} else {
				w.logger.Warn("Worker process exited unexpectedly with status 0")
			}
			w.state.Store(int32(WorkerStateStopped))
			w.pid.Store(0)
		}
	}
}

// IsRunning returns true if the worker is running
func (w *Worker) IsRunning() bool {
	return w.state.Load() == int32(WorkerStateRunning)
}

// GetState returns the current worker state
func (w *Worker) GetState() WorkerState {
	return WorkerState(w.state.Load())
}

// GetPID returns the process ID of the worker
func (w *Worker) GetPID() int {
	return int(w.pid.Load())
}

// GetID returns the worker ID
func (w *Worker) GetID() string {
	return w.cfg.ID
}

// GetSocketPath returns the socket path
func (w *Worker) GetSocketPath() string {
	return w.cfg.SocketPath
}
