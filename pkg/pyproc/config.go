// Package pyproc provides a Go library for calling Python functions
// without CGO, using Unix Domain Sockets for high-performance IPC.
package pyproc

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config holds all configuration for pyproc
type Config struct {
	Pool     PoolConfig     `mapstructure:"pool"`
	Python   PythonConfig   `mapstructure:"python"`
	Socket   SocketConfig   `mapstructure:"socket"`
	Protocol ProtocolConfig `mapstructure:"protocol"`
	Logging  LoggingConfig  `mapstructure:"logging"`
	Metrics  MetricsConfig  `mapstructure:"metrics"`
}

// PoolConfig defines worker pool settings
type PoolConfig struct {
	Workers              int           `mapstructure:"workers"`
	MaxInFlight          int           `mapstructure:"max_in_flight"`
	MaxInFlightPerWorker int           `mapstructure:"max_in_flight_per_worker"`
	StartTimeout         time.Duration `mapstructure:"start_timeout"`
	HealthInterval       time.Duration `mapstructure:"health_interval"`
	Restart              RestartConfig `mapstructure:"restart"`
}

// RestartConfig defines restart policy
type RestartConfig struct {
	MaxAttempts    int           `mapstructure:"max_attempts"`
	InitialBackoff time.Duration `mapstructure:"initial_backoff"`
	MaxBackoff     time.Duration `mapstructure:"max_backoff"`
	Multiplier     float64       `mapstructure:"multiplier"`
}

// PythonConfig defines Python runtime settings
type PythonConfig struct {
	Executable   string            `mapstructure:"executable"`
	WorkerScript string            `mapstructure:"worker_script"`
	Env          map[string]string `mapstructure:"env"`
}

// SocketConfig defines Unix domain socket settings
type SocketConfig struct {
	Dir         string `mapstructure:"dir"`
	Prefix      string `mapstructure:"prefix"`
	Permissions uint32 `mapstructure:"permissions"`
}

// ProtocolConfig defines protocol settings
type ProtocolConfig struct {
	MaxFrameSize      int           `mapstructure:"max_frame_size"`
	RequestTimeout    time.Duration `mapstructure:"request_timeout"`
	ConnectionTimeout time.Duration `mapstructure:"connection_timeout"`
}

// LoggingConfig defines logging settings
type LoggingConfig struct {
	Level        string `mapstructure:"level"`
	Format       string `mapstructure:"format"`
	TraceEnabled bool   `mapstructure:"trace_enabled"`
}

// MetricsConfig defines metrics collection settings
type MetricsConfig struct {
	Enabled  bool   `mapstructure:"enabled"`
	Endpoint string `mapstructure:"endpoint"`
	Path     string `mapstructure:"path"`
}

// LoadConfig loads configuration from file and environment
func LoadConfig(configPath string) (*Config, error) {
	settings := viper.New()

	// Set defaults
	setDefaults(settings)

	// Set config file
	if configPath != "" {
		settings.SetConfigFile(configPath)
	} else {
		settings.SetConfigName("config")
		settings.SetConfigType("yaml")
		settings.AddConfigPath(".")
		settings.AddConfigPath("./config")
		settings.AddConfigPath("/etc/pyproc")
	}

	// Read environment variables, e.g. PYPROC_POOL_WORKERS for pool.workers
	settings.SetEnvPrefix("PYPROC")
	settings.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	settings.AutomaticEnv()
	// Documented short names that do not follow the key
	_ = settings.BindEnv("logging.level", "PYPROC_LOGGING_LEVEL", "PYPROC_LOG_LEVEL")
	_ = settings.BindEnv("python.executable", "PYPROC_PYTHON_EXECUTABLE", "PYPROC_PYTHON_EXEC")

	// Read config file
	if err := settings.ReadInConfig(); err != nil {
		// It's ok if config file doesn't exist, we have defaults
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, fmt.Errorf("failed to read config: %w", err)
		}
	}

	if err := normalizeDurations(settings); err != nil {
		return nil, err
	}

	// Unmarshal config
	var config Config
	if err := settings.Unmarshal(&config); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}

	return &config, nil
}

// durationUnits lists the duration settings and the unit of a bare number.
var durationUnits = map[string]time.Duration{
	"pool.start_timeout":           time.Second,
	"pool.health_interval":         time.Second,
	"pool.restart.initial_backoff": time.Millisecond,
	"pool.restart.max_backoff":     time.Millisecond,
	"protocol.request_timeout":     time.Second,
	"protocol.connection_timeout":  time.Second,
}

// normalizeDurations accepts bare numbers, which environment variables deliver
// as strings, as well as Go durations such as "1m30s".
func normalizeDurations(settings *viper.Viper) error {
	for key, defaultUnit := range durationUnits {
		rawDuration := settings.GetString(key)
		if unitCount, err := strconv.ParseInt(rawDuration, 10, 64); err == nil {
			settings.Set(key, time.Duration(unitCount)*defaultUnit)
			continue
		}
		duration, err := time.ParseDuration(rawDuration)
		if err != nil {
			return fmt.Errorf("invalid duration for %s: %w", key, err)
		}
		settings.Set(key, duration)
	}
	return nil
}

func setDefaults(settings *viper.Viper) {
	// Pool defaults
	settings.SetDefault("pool.workers", 4)
	settings.SetDefault("pool.max_in_flight", 10)
	settings.SetDefault("pool.max_in_flight_per_worker", 1)
	settings.SetDefault("pool.start_timeout", 30)
	settings.SetDefault("pool.health_interval", 30)
	settings.SetDefault("pool.restart.max_attempts", 5)
	settings.SetDefault("pool.restart.initial_backoff", 1000)
	settings.SetDefault("pool.restart.max_backoff", 30000)
	settings.SetDefault("pool.restart.multiplier", 2.0)

	// Python defaults
	settings.SetDefault("python.executable", "python3")
	settings.SetDefault("python.worker_script", "./worker.py")
	settings.SetDefault("python.env", map[string]string{
		"PYTHONUNBUFFERED": "1",
	})

	// Socket defaults
	settings.SetDefault("socket.dir", "/tmp")
	settings.SetDefault("socket.prefix", "pyproc")
	settings.SetDefault("socket.permissions", 0600)

	// Protocol defaults
	settings.SetDefault("protocol.max_frame_size", 10485760) // 10MB
	settings.SetDefault("protocol.request_timeout", 60)
	settings.SetDefault("protocol.connection_timeout", 5)

	// Logging defaults
	settings.SetDefault("logging.level", "info")
	settings.SetDefault("logging.format", "json")
	settings.SetDefault("logging.trace_enabled", true)

	// Metrics defaults
	settings.SetDefault("metrics.enabled", true)
	settings.SetDefault("metrics.endpoint", ":9090")
	settings.SetDefault("metrics.path", "/metrics")
}
