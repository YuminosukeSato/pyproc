package functions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

const manifestVersion = 1

// Options selects the application, the interpreter and the isolated worker runtime.
// The interpreter must already have the application's dependencies available.
type Options struct {
	Root         string        // trusted import root, required
	Python       string        // Python executable, default python3
	Runtime      string        // optional separate directory containing the installed worker and dependencies
	Workers      int           // default 1
	StartTimeout time.Duration // per worker, default 5s
}

type manifest struct {
	Version   int          `json:"version"`
	Root      string       `json:"root"`
	Functions []descriptor `json:"functions"`
}

func directory(path string) (string, error) {
	if path == "" {
		return "", errors.New("missing directory")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("absolute path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("inspect directory: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("expected directory")
	}
	return abs, nil
}

func makeManifest(root string, defs []Definition) (manifest, error) {
	var m manifest
	if len(defs) == 0 {
		return m, errors.New("register at least one function")
	}
	absolute, err := directory(root)
	if err != nil {
		return m, fmt.Errorf("application root: %w", err)
	}
	m.Root, m.Version = absolute, manifestVersion
	names := make(map[string]bool)
	for _, d := range defs {
		if d == nil {
			return m, errors.New("missing function")
		}
		spec := d.definition()
		if spec.ID == "" || names[spec.Name] {
			return m, errors.New("uninitialized or duplicate function")
		}
		names[spec.Name] = true
		m.Functions = append(m.Functions, spec)
	}
	return m, nil
}

// Client owns one pool and its private startup files. Use Close to release them.
type Client struct {
	pool     *pyproc.Pool
	ids      map[string]string
	dir      string
	once     sync.Once
	closeErr error
}

// The application root is added only by the registry, after importing the worker.
// Neither application paths nor contract data are interpolated into source code.
const launcher = `import os
import sys
from pathlib import Path

here = Path(__file__).resolve().parent
runtime = os.environ.get("PYPROC_FUNCTION_RUNTIME")
if runtime:
    sys.path.insert(0, runtime)

def reject(reason):
    (here / "failure").write_text(reason, encoding="utf-8")
    raise SystemExit(1)

try:
    if runtime:
        from importlib.util import find_spec
        spec = find_spec("pyproc_worker")
        if not spec or not spec.origin or not Path(spec.origin).resolve().is_relative_to(Path(runtime).resolve()):
            reject("matching pyproc-worker required in selected runtime")
    from pyproc_worker.functions import RegistrationError, serve
except Exception:
    reject("matching pyproc-worker required")

try:
    serve(here / "manifest.json")
except RegistrationError as error:
    reject(str(error))
except Exception:
    reject("worker failed to start or serve")
`

// Open starts workers and registers all functions before returning. The context
// controls the lifetime of the processes. Use a separate context for each call.
func Open(ctx context.Context, opts Options, defs ...Definition) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("open functions: %w", err)
	}
	if opts.Workers < 0 || opts.StartTimeout < 0 {
		return nil, errors.New("negative workers or start timeout")
	}
	if opts.Workers == 0 {
		opts.Workers = 1
	}
	if opts.Python == "" {
		opts.Python = "python3"
	}
	m, err := makeManifest(opts.Root, defs)
	if err != nil {
		return nil, fmt.Errorf("function registration: %w", err)
	}
	if opts.Runtime != "" {
		opts.Runtime, err = directory(opts.Runtime)
		if err != nil {
			return nil, fmt.Errorf("worker runtime: %w", err)
		}
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	dir, err := os.MkdirTemp("", "pp-")
	if err != nil {
		return nil, fmt.Errorf("worker workspace: %w", err)
	}
	c := &Client{dir: dir, ids: make(map[string]string)}
	started := false
	defer func() {
		if !started {
			_ = c.Close()
		}
	}()
	for _, spec := range m.Functions {
		c.ids[spec.Name] = spec.ID
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600); err != nil {
		return nil, fmt.Errorf("write manifest: %w", err)
	}
	script := filepath.Join(dir, "launch.py")
	if err := os.WriteFile(script, []byte(launcher), 0600); err != nil {
		return nil, fmt.Errorf("write launcher: %w", err)
	}
	c.pool, err = pyproc.NewPool(pyproc.PoolOptions{
		Config: pyproc.PoolConfig{Workers: opts.Workers, MaxInFlight: opts.Workers, MaxInFlightPerWorker: 1},
		WorkerConfig: pyproc.WorkerConfig{WorkerScript: script, PythonExec: opts.Python, SocketPath: filepath.Join(dir, "w"), StartTimeout: opts.StartTimeout,
			Env: map[string]string{"PYTHONPATH": "", "PYTHONDONTWRITEBYTECODE": "1", "PYPROC_FUNCTION_RUNTIME": opts.Runtime, "PYPROC_CODEC_TYPE": "json"}},
	}, nil)
	if err != nil {
		return nil, fmt.Errorf("create worker pool: %w", err)
	}
	if err := c.pool.Start(ctx); err != nil {
		if reason, readErr := os.ReadFile(filepath.Join(dir, "failure")); readErr == nil {
			return nil, fmt.Errorf("function registration: %s: %w", reason, err)
		}
		return nil, fmt.Errorf("start function workers: %w", err)
	}
	if err := startupStatus(ctx, c.pool.Health().HealthyWorkers, opts.Workers); err != nil {
		return nil, err
	}
	started = true
	return c, nil
}

func startupStatus(ctx context.Context, healthy, expected int) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("worker startup: %w", err)
	}
	if healthy != expected {
		return fmt.Errorf("worker startup: %d of %d workers are healthy", healthy, expected)
	}
	return nil
}

func (c *Client) registered(name, id string) bool { return c != nil && id != "" && c.ids[name] == id }

func (c *Client) invoke(ctx context.Context, r request) (reply, error) {
	var out reply
	if !c.registered(r.Name, r.ID) {
		return out, errUnregistered
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	err := c.pool.Call(ctx, "pyproc_invoke", r, &out)
	return out, err
}

// Close drains active requests, stops workers and removes the private workspace.
// It is safe to call Close multiple times.
func (c *Client) Close() error {
	c.once.Do(func() {
		if c.pool != nil {
			c.closeErr = c.pool.Shutdown(context.Background())
		}
		if c.dir != "" {
			c.closeErr = errors.Join(c.closeErr, os.RemoveAll(c.dir))
		}
	})
	return c.closeErr
}
