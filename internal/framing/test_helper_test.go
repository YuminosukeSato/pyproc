package framing_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func requireUnixSocket(t *testing.T) {
	t.Helper()
	probeDir := filepath.Join(os.TempDir(), "pyproc-framing-probe")
	_ = os.MkdirAll(probeDir, 0o755)
	probePath := filepath.Join(probeDir, "probe.sock")
	probeListener, err := net.Listen("unix", probePath)
	if err != nil {
		t.Skipf("unix domain sockets not permitted: %v", err)
		return
	}
	_ = probeListener.Close()
	_ = os.Remove(probePath)
	pythonProbe := exec.Command("python3", "-c", "import socket,sys;s=socket.socket(socket.AF_UNIX);s.bind(sys.argv[1]);s.close()", probePath)
	if err := pythonProbe.Run(); err != nil {
		t.Skipf("python unix socket bind not permitted: %v", err)
	}
	_ = os.Remove(probePath)
}
