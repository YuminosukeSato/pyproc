package pyproc

import (
	"context"
	"fmt"
	"net"
	"time"
)

const connectRetryInterval = 100 * time.Millisecond

// ConnectToWorker connects to a worker via Unix domain socket
func ConnectToWorker(socketPath string, timeout time.Duration) (net.Conn, error) {
	// Set connection timeout
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for {
		workerConn, err := net.Dial("unix", socketPath)
		if err == nil {
			return workerConn, nil
		}

		// Sleep before retry, or return if timeout occurs during sleep
		if err := waitForConnectRetry(ctx, connectRetryInterval); err != nil {
			return nil, fmt.Errorf("failed to connect to worker at %s after %v", socketPath, timeout)
		}
	}
}

func waitForConnectRetry(ctx context.Context, retryInterval time.Duration) error {
	// Wait a bit before retrying
	retryTimer := time.NewTimer(retryInterval)
	defer retryTimer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-retryTimer.C:
		return nil
	}
}
