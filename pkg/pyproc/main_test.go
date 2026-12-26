package pyproc

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var unixSocketsAvailable bool

func TestMain(m *testing.M) {
	unixSocketsAvailable = probeUnixSocketSupport()
	exitCode := m.Run()
	os.Exit(exitCode)
}

func probeUnixSocketSupport() bool {
	probeDir := filepath.Join(os.TempDir(), "pyproc-probe")
	_ = os.MkdirAll(probeDir, 0o755)
	socketPath := filepath.Join(probeDir, "probe.sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return false
	}
	_ = listener.Close()
	_ = os.Remove(socketPath)
	pythonProbe := exec.Command("python3", "-c", "import socket,sys;s=socket.socket(socket.AF_UNIX);s.bind(sys.argv[1]);s.close()", socketPath)
	if err := pythonProbe.Run(); err != nil {
		_ = os.Remove(socketPath)
		return false
	}
	_ = os.Remove(socketPath)
	return true
}

func requireUnixSocket(t *testing.T) {
	t.Helper()
	if !unixSocketsAvailable {
		t.Skip("unix domain sockets not permitted in this environment")
	}
}
