package pyproc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
)

func TestSetDefaults(t *testing.T) {
	settings := viper.New()
	setDefaults(settings)

	if settings.GetInt("pool.workers") != 4 {
		t.Fatalf("unexpected default workers: %d", settings.GetInt("pool.workers"))
	}
	if settings.GetInt("protocol.request_timeout") != 60 {
		t.Fatalf("unexpected request timeout seconds: %d", settings.GetInt("protocol.request_timeout"))
	}
	if settings.GetString("logging.level") != "info" {
		t.Fatalf("unexpected logging level: %s", settings.GetString("logging.level"))
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	configDir := t.TempDir()
	configPath := filepath.Join(configDir, "config.yaml")
	configYAML := []byte(`
pool:
  workers: 2
  start_timeout: 5
protocol:
  request_timeout: 10
logging:
  level: debug
`)
	if err := os.WriteFile(configPath, configYAML, 0o644); err != nil {
		t.Fatalf("failed to write config: %v", err)
	}

	config, err := LoadConfig(configPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}

	if config.Pool.Workers != 2 {
		t.Fatalf("expected 2 workers, got %d", config.Pool.Workers)
	}
	if config.Pool.StartTimeout != 5*time.Second {
		t.Fatalf("expected 5s start timeout, got %s", config.Pool.StartTimeout)
	}
	if config.Protocol.RequestTimeout != 10*time.Second {
		t.Fatalf("expected 10s request timeout, got %s", config.Protocol.RequestTimeout)
	}
	if config.Logging.Level != "debug" {
		t.Fatalf("expected debug level, got %s", config.Logging.Level)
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

	config, err := LoadConfig("")
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if config.Pool.Workers != 9 {
		t.Errorf("workers = %d, want 9", config.Pool.Workers)
	}
	if config.Pool.StartTimeout != 7*time.Second {
		t.Errorf("start timeout = %s, want 7s", config.Pool.StartTimeout)
	}
	if config.Protocol.RequestTimeout != 90*time.Second {
		t.Errorf("request timeout = %s, want 1m30s", config.Protocol.RequestTimeout)
	}
	if config.Pool.Restart.InitialBackoff != time.Second {
		t.Errorf("initial backoff = %s, want the default of 1s", config.Pool.Restart.InitialBackoff)
	}
	if config.Socket.Dir != "/run/pyproc-test" {
		t.Errorf("socket dir = %q, want /run/pyproc-test", config.Socket.Dir)
	}
	if config.Logging.Level != "debug" {
		t.Errorf("log level = %q, want debug", config.Logging.Level)
	}
	if config.Python.Executable != "/opt/python" {
		t.Errorf("python executable = %q, want /opt/python", config.Python.Executable)
	}
}

func TestLoadConfigInvalidDuration(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PYPROC_POOL_START_TIMEOUT", "soon")
	if _, err := LoadConfig(""); err == nil {
		t.Fatal("expected an error for an invalid duration")
	}
}
