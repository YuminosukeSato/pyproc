# pyproc Operations Guide

## Deployment Models

### Single Host Deployment

```yaml
# Standard deployment on a single machine
pool:
  workers: 4           # Number of Python processes
  max_in_flight: 10    # Max concurrent requests across the pool
  max_in_flight_per_worker: 1  # Max in-flight requests per worker
  health_interval: 30s # Health check frequency

python:
  executable: python3
  worker_script: /app/worker.py
  env:
    PYTHONUNBUFFERED: "1"
    
socket:
  dir: /tmp
  prefix: pyproc
  permissions: 0600
```

### Kubernetes Deployment

Place Go app and Python workers in the same pod for UDS communication:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: myapp
spec:
  template:
    spec:
      volumes:
      - name: pyproc-sockets
        emptyDir: {}
      
      containers:
      - name: app
        image: myapp:latest
        volumeMounts:
        - name: pyproc-sockets
          mountPath: /var/run/pyproc
        env:
        - name: PYPROC_SOCKET_DIR
          value: /var/run/pyproc
        - name: PYPROC_POOL_WORKERS
          value: "4"
```

### Docker Compose

```yaml
version: '3.8'
services:
  app:
    build: .
    volumes:
      - sockets:/var/run/pyproc
    environment:
      PYPROC_SOCKET_DIR: /var/run/pyproc
      PYPROC_POOL_WORKERS: 4
      
volumes:
  sockets:
    driver: local
```

## Process Model

- **One Go process** manages one or more Python workers
- **Each worker** listens on a dedicated Unix domain socket
- **Workers are isolated** - crash of one doesn't affect others
- **Recovery** belongs to the application. The pool marks failed workers unhealthy.

## Configuration

### Worker Configuration

```go
cfg := pyproc.WorkerConfig{
    ID:           "worker-1",
    SocketPath:   "/tmp/pyproc.sock",
    PythonExec:   "python3",
    WorkerScript: "worker.py",
    StartTimeout: 30 * time.Second,
    Env: map[string]string{
        "PYTHONUNBUFFERED": "1",
        "MODEL_PATH": "/models/latest",
    },
}
```

### Pool Configuration

```go
poolCfg := pyproc.PoolConfig{
    Workers:        4,               // Number of workers
    MaxInFlight:    10,              // Global concurrency across the pool
    MaxInFlightPerWorker: 1,         // Per-worker in-flight cap
    HealthInterval: 30 * time.Second, // Health check frequency
}
```

## Health and Monitoring

### Health Checks

The pool checks process health every 30 seconds by default. A healthy process can still fail to return predictions. Compare `pool.Health().HealthyWorkers` with the configured count and issue bounded known-answer calls to check the model. Readiness can stay at HTTP 200 while some workers are down.

### Metrics Collection

Expose `pyproc.MetricsHandler` with a `PoolWithMetrics`. Monitor the gap between `pyproc_workers_healthy` and `pyproc_workers_total` alongside `pyproc_requests_total`, `pyproc_request_duration_seconds` and `pyproc_inflight_requests`. Count application-managed pool replacements in the application. The built-in restart counter cannot track those replacements.

### Logging

Structured logging with trace IDs:

```go
logger := pyproc.NewLogger(pyproc.LoggingConfig{
    Level:        "info",
    Format:       "json",
    TraceEnabled: true,
})
```

Log aggregation recommendations:
- Use structured JSON logging
- Include trace IDs for request correlation
- Ship logs to centralized system (ELK, Datadog, etc.)

## Lifecycle Management

### Startup Sequence

1. Go application starts
2. Worker pool initialized
3. Python workers spawned
4. Socket connections established
5. Health checks begin
6. Ready to serve requests

### Graceful Shutdown

```go
// Handle shutdown signals
sigCh := make(chan os.Signal, 1)
signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

<-sigCh
ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
defer cancel()

if err := pool.Shutdown(ctx); err != nil {
    log.Printf("Shutdown error: %v", err)
}
```

### Worker recovery

`RestartConfig` is inactive. Close admission, drain outstanding calls and replace the pool from the application or deployment supervisor. A call to `Shutdown` can wait beyond its deadline, so supervise the entire operation externally. Verify the new generation before resuming traffic and serve readiness from that same generation. See the [recovery drill and rollback procedure](../guides/recovery.md).

## Resource Management

### Memory Considerations

- **Python processes** can consume significant memory
- **Monitor RSS** (Resident Set Size) per worker
- **Set memory limits** in container deployments
- **Consider worker recycling** after N requests

### CPU Allocation

```yaml
# Kubernetes resource limits
resources:
  requests:
    cpu: "2"
    memory: "4Gi"
  limits:
    cpu: "4"
    memory: "8Gi"
```

### File Descriptors

Ensure sufficient file descriptors:

```bash
# Check current limit
ulimit -n

# Increase limit (add to systemd service or container)
ulimit -n 65536
```

## Performance Tuning

### Worker Count

```python
# Optimal worker count formula
workers = min(
    cpu_cores * 2,  # CPU-bound workloads
    cpu_cores * 4   # I/O-bound workloads
)
```

### Socket Buffer Sizes

```go
// Tune socket buffers for large payloads
conn.SetReadBuffer(1024 * 1024)  // 1MB
conn.SetWriteBuffer(1024 * 1024) // 1MB
```

### Connection Pool Size

```go
// Match MaxInFlight to expected concurrency
MaxInFlight: runtime.NumCPU() * 2
// Keep per-worker at 1 unless the Python worker can process concurrent requests
MaxInFlightPerWorker: 1
```

## Troubleshooting

### Common Issues

1. **Worker won't start**
   - Check Python path and dependencies
   - Verify socket permissions
   - Review worker script syntax

2. **High latency**
   - Monitor worker CPU usage
   - Check for GIL contention
   - Increase worker count

3. **Connection refused**
   - Verify socket path exists
   - Check filesystem permissions
   - Ensure worker is running

4. **Memory leaks**
   - Monitor Python process memory
   - Implement worker recycling
   - Profile Python code

### Debug Mode

Enable debug logging:

```go
logger := pyproc.NewLogger(pyproc.LoggingConfig{
    Level: "debug",
})
```

### Health Check Failures

Inspect `pool.Health()` and check for errors or deadlines on a known input. Verify the deployed model and worker versions. Use a pyproc client to probe a worker because the Unix socket expects framed messages.

## Security Best Practices

- **Run workers with least privilege** user
- **Set restrictive socket permissions** (0600)
- **Validate input** in Python functions
- **Use separate Python virtual environments**
- **Regular dependency updates**
- **Monitor for anomalous behavior**

## Production Checklist

- [ ] Configure appropriate worker count
- [ ] Set up health checks and monitoring
- [ ] Implement graceful shutdown
- [ ] Configure restart policies
- [ ] Set resource limits
- [ ] Enable structured logging
- [ ] Set up metrics collection
- [ ] Test failure scenarios
- [ ] Document worker dependencies
- [ ] Create runbooks for common issues
