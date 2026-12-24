package pyproc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestSetDefaults(t *testing.T) {
	v := viper.New()
	setDefaults(v)

	if v.GetInt("pool.workers") != 4 {
		t.Fatalf("unexpected default workers: %d", v.GetInt("pool.workers"))
	}
	if v.GetInt("protocol.request_timeout") != 60 {
		t.Fatalf("unexpected request timeout seconds: %d", v.GetInt("protocol.request_timeout"))
	}
	if v.GetString("logging.level") != "info" {
		t.Fatalf("unexpected logging level: %s", v.GetString("logging.level"))
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	content := []byte(`
pool:
  workers: 2
  start_timeout: 5
protocol:
  request_timeout: 10
logging:
  level: debug
`)
	if err := os.WriteFile(configPath, content, 0o644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	cfg, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if cfg.Pool.Workers != 2 {
		t.Fatalf("expected 2 workers, got %d", cfg.Pool.Workers)
	}
	if cfg.Pool.StartTimeout != 5*time.Second {
		t.Fatalf("expected 5s start timeout, got %s", cfg.Pool.StartTimeout)
	}
	if cfg.Protocol.RequestTimeout != 10*time.Second {
		t.Fatalf("expected 10s request timeout, got %s", cfg.Protocol.RequestTimeout)
	}
	if cfg.Logging.Level != "debug" {
		t.Fatalf("expected debug level, got %s", cfg.Logging.Level)
	}
}

func TestLoadConfigFromEnvironment(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PYPROC_POOL_WORKERS", "9")
	t.Setenv("PYPROC_POOL_START_TIMEOUT", "7")
	t.Setenv("PYPROC_PROTOCOL_REQUEST_TIMEOUT", "1m30s")
	t.Setenv("PYPROC_SOCKET_DIR", "/run/pyproc-test")
	t.Setenv("PYPROC_LOG_LEVEL", "debug")
	t.Setenv("PYPROC_PYTHON_EXEC", "/opt/python")

	cfg, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Pool.Workers != 9 {
		t.Errorf("workers = %d, want 9", cfg.Pool.Workers)
	}
	if cfg.Pool.StartTimeout != 7*time.Second {
		t.Errorf("start timeout = %s, want 7s", cfg.Pool.StartTimeout)
	}
	if cfg.Protocol.RequestTimeout != 90*time.Second {
		t.Errorf("request timeout = %s, want 1m30s", cfg.Protocol.RequestTimeout)
	}
	if cfg.Pool.Restart.InitialBackoff != time.Second {
		t.Errorf("initial backoff = %s, want the default of 1s", cfg.Pool.Restart.InitialBackoff)
	}
	if cfg.Socket.Dir != "/run/pyproc-test" {
		t.Errorf("socket dir = %q, want /run/pyproc-test", cfg.Socket.Dir)
	}
	if cfg.Logging.Level != "debug" {
		t.Errorf("log level = %q, want debug", cfg.Logging.Level)
	}
	if cfg.Python.Executable != "/opt/python" {
		t.Errorf("python executable = %q, want /opt/python", cfg.Python.Executable)
	}
}

func TestLoadConfigInvalidDuration(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PYPROC_POOL_START_TIMEOUT", "soon")
	if _, err := LoadConfig(""); err == nil {
		t.Fatal("expected an error for an invalid duration")
	}
}
