package pyproc

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func tempSocketPath(t *testing.T, prefix string) string {
	t.Helper()
	socketDir := filepath.Join(os.TempDir(), "pyproc")
	if err := os.MkdirAll(socketDir, 0755); err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	socketName := fmt.Sprintf("%s-%d.sock", prefix, time.Now().UnixNano())
	return filepath.Join(socketDir, socketName)
}
