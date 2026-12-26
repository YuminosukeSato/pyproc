# pyproc-worker

Use [pyproc](https://github.com/YuminosukeSato/pyproc) to call trusted Python functions from Go on the same host or in the same Pod. The Go pool starts Python processes and connects to each one over a Unix domain socket.

## Installation

Worker 1.0.0 targets Go module `github.com/YuminosukeSato/pyproc` v1.0.0 and CPython 3.9 through 3.15. Use an interpreter that still receives security updates for production deployments.

From a checkout of this version, build and install the worker in a virtual environment.

```bash
cd worker/python
uv sync --locked --no-editable
source .venv/bin/activate
```

After publication, an application can pin the same version with `uv add 'pyproc-worker==1.0.0'`. Run the Go application with that environment on `PATH` or set `WorkerConfig.PythonExec` to the environment's Python executable.

## Quick start

Save this script as `worker.py` in your application's working directory.

```python
from pyproc_worker import expose, run_worker


@expose
def predict(req: dict[str, int]) -> dict[str, int]:
    """Double the supplied value."""
    return {"result": req["value"] * 2}


if __name__ == "__main__":
    run_worker()
```

With the matching Go module in your project, run this program from the same directory. It prints `84`.

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "path/filepath"
    "time"

    "github.com/YuminosukeSato/pyproc/pkg/pyproc"
)

func main() {
    dir, err := os.MkdirTemp("", "pyproc-")
    if err != nil {
        log.Fatal(err)
    }
    defer os.RemoveAll(dir)

    pool, err := pyproc.NewPool(pyproc.PoolOptions{
        Config: pyproc.PoolConfig{Workers: 1},
        WorkerConfig: pyproc.WorkerConfig{
            SocketPath:   filepath.Join(dir, "worker.sock"),
            PythonExec:   "python3",
            WorkerScript: "worker.py",
        },
    }, nil)
    if err != nil {
        panic(err)
    }
    ctx := context.Background()
    if err := pool.Start(ctx); err != nil {
        panic(err)
    }
    defer pool.Shutdown(ctx)

    callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
    defer cancel()
    var output map[string]int
    if err := pool.Call(callCtx, "predict", map[string]int{"value": 42}, &output); err != nil {
        panic(err)
    }
    fmt.Println(output["result"])
}
```

## Worker API

- `@expose` registers a synchronous function by name and returns the original function. It receives a decoded request body and must return a serializable result. Load models once at module scope. Avoid including sensitive data in exceptions because the caller can receive the error message.
- `run_worker(socket_path=None, codec_type="auto")` starts the blocking server. An explicit socket path takes precedence over `PYPROC_SOCKET_PATH`. Omitting both raises `ValueError`. Use a dedicated directory with restricted permissions.
- `PYPROC_CODEC_TYPE` overrides `codec_type`. Keep `auto` for the Go pool, which uses JSON. The default encoder is msgspec. Select `json` for Python's standard library or `msgpack` for a MessagePack client. The `orjson` extra is opt-in and has known security advisories ([GHSA-x24x-6cph-g679](https://github.com/advisories/GHSA-x24x-6cph-g679), [GHSA-8w9h-qcf8-jg86](https://github.com/advisories/GHSA-8w9h-qcf8-jg86)).

## Command line

The Go pool launches the script directly. For a standalone worker, run the installed command with a private socket directory.

```bash
socket_dir=$(mktemp -d)
pyproc-worker worker.py --socket-path "$socket_dir/worker.sock" --log-level info
```

The CLI runs the script as `__main__`. The `--socket-path` option overrides `PYPROC_SOCKET_PATH` for scripts that call `run_worker()`. Log levels are `debug`, `info`, `warning` and `error`.

## Development

From `worker/python`, run the Python checks with the locked dependencies.

```bash
uv sync --locked --all-extras --dev
uv run --locked pytest -q --cov=pyproc_worker
uv run --locked ruff check .
uv run --locked ruff format --check .
uv run --locked ty check .
uv build
```

See the [support matrix](https://github.com/YuminosukeSato/pyproc/blob/main/docs/compatibility/support-matrix.md) for the Go integration checks.

## License

[Apache 2.0](https://github.com/YuminosukeSato/pyproc/blob/main/LICENSE)
