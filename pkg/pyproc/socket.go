package pyproc

import (
	"fmt"
	"os"
	"path/filepath"
)

// SocketManager manages Unix domain socket files
type SocketManager struct {
	socketDir      string
	filenamePrefix string
	socketPerms    os.FileMode
}

// NewSocketManager creates a new socket manager
func NewSocketManager(cfg SocketConfig) *SocketManager {
	return &SocketManager{
		socketDir:      cfg.Dir,
		filenamePrefix: cfg.Prefix,
		socketPerms:    os.FileMode(cfg.Permissions),
	}
}

// GenerateSocketPath generates a unique socket path for a worker
func (sm *SocketManager) GenerateSocketPath(workerID string) string {
	socketFilename := fmt.Sprintf("%s-%s.sock", sm.filenamePrefix, workerID)
	return filepath.Join(sm.socketDir, socketFilename)
}

// CleanupSocket removes a socket file if it exists
func (sm *SocketManager) CleanupSocket(socketPath string) error {
	// Check if the file exists
	if _, err := os.Stat(socketPath); err != nil {
		if os.IsNotExist(err) {
			// File doesn't exist, nothing to clean up
			return nil
		}
		return fmt.Errorf("failed to stat socket file: %w", err)
	}

	// Remove the socket file
	if err := os.Remove(socketPath); err != nil {
		return fmt.Errorf("failed to remove socket file: %w", err)
	}

	return nil
}

// CleanupAllSockets removes all socket files matching the prefix
func (sm *SocketManager) CleanupAllSockets() error {
	socketPattern := filepath.Join(sm.socketDir, fmt.Sprintf("%s-*.sock", sm.filenamePrefix))

	socketPaths, err := filepath.Glob(socketPattern)
	if err != nil {
		return fmt.Errorf("failed to glob socket files: %w", err)
	}

	var lastRemoveErr error
	for _, socketPath := range socketPaths {
		if err := os.Remove(socketPath); err != nil && !os.IsNotExist(err) {
			lastRemoveErr = fmt.Errorf("failed to remove socket %s: %w", socketPath, err)
		}
	}

	return lastRemoveErr
}

// EnsureSocketDir ensures the socket directory exists with proper permissions
func (sm *SocketManager) EnsureSocketDir() error {
	// Create directory if it doesn't exist
	if err := os.MkdirAll(sm.socketDir, 0755); err != nil {
		return fmt.Errorf("failed to create socket directory: %w", err)
	}

	return nil
}

// SetSocketPermissions sets the proper permissions on a socket file
func (sm *SocketManager) SetSocketPermissions(socketPath string) error {
	if err := os.Chmod(socketPath, sm.socketPerms); err != nil {
		return fmt.Errorf("failed to set socket permissions: %w", err)
	}
	return nil
}
