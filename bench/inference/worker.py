"""Load two models once in each resident Python process."""

import os
import sys
from pathlib import Path
from time import monotonic_ns

from models import Data, file_sha256, joblib, score_model

model_path = Path(os.environ["INFERENCE_MODEL"])
model_version = file_sha256(model_path)
model_bundle = joblib.load(model_path)  # Only locally generated, trusted fixtures.


def predict(req: Data) -> Data:
    """Identify the model, request and worker that produced this prediction."""
    start_ns = monotonic_ns()
    prediction = score_model(model_bundle, req["model"], req["input"])
    return {
        "id": req["id"],
        "model": req["model"],
        "version": model_version,
        "tenant": req["input"].get("tenant", 0),
        "ticket": req["input"].get("ticket", 0),
        "user": req["input"].get("user", 0),
        "pid": os.getpid(),
        "start_ns": start_ns,
        "end_ns": monotonic_ns(),
        **prediction,
    }


if __name__ == "__main__":
    if os.environ.get("INFERENCE_ADAPTER") == "H":
        import socket

        import uvicorn
        from fastapi import FastAPI

        app = FastAPI()

        @app.post("/")
        async def infer(req: dict) -> Data:
            """Run synchronously on the sole event loop to prevent overlap."""
            return predict(req)

        # Uvicorn treats its fd option as AF_UNIX. Preserve AF_INET for TCP_NODELAY.
        uvicorn_config = uvicorn.Config(app, access_log=False, log_level="warning")
        with socket.socket(fileno=3) as listener:
            uvicorn.Server(uvicorn_config).run(sockets=[listener])
    else:
        sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker/python"))
        from pyproc_worker import expose, run_worker

        expose(predict)
        run_worker(codec_type="json")
