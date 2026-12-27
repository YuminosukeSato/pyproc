"""Load two models once in each resident Python process."""

import os
import sys
from pathlib import Path
from time import monotonic_ns
from typing import Final

from models import Data, file_sha256, joblib, score_model


class InferenceWorker:
    """Keep the model bundle and its fingerprint private to one worker."""

    __slots__ = ("__model_bundle", "__model_version")

    def __init__(self, model_path: Path) -> None:
        """Load only locally generated, trusted fixtures."""
        self.__model_version: Final = file_sha256(model_path)
        self.__model_bundle: Final[Data] = joblib.load(model_path)

    def predict(self, req: Data) -> Data:
        """Identify the model, request and worker that produced this prediction."""
        start_ns: Final = monotonic_ns()
        model_input: Final = req["input"]
        prediction: Final = score_model(self.__model_bundle, req["model"], model_input)
        return {
            "id": req["id"],
            "model": req["model"],
            "version": self.__model_version,
            "tenant": model_input.get("tenant", 0),
            "ticket": model_input.get("ticket", 0),
            "user": model_input.get("user", 0),
            "pid": os.getpid(),
            "start_ns": start_ns,
            "end_ns": monotonic_ns(),
            **prediction,
        }

    async def infer(self, req: dict) -> Data:
        """Run synchronously on the sole event loop to prevent overlap."""
        return self.predict(req)

    def serve_http(self) -> None:
        """Serve FastAPI on the inherited TCP listener."""
        import socket

        import uvicorn
        from fastapi import FastAPI

        app: Final = FastAPI()
        app.post("/")(self.infer)
        # Uvicorn treats its fd option as AF_UNIX. Preserve AF_INET for TCP_NODELAY.
        uvicorn_config: Final = uvicorn.Config(
            app, access_log=False, log_level="warning"
        )
        with socket.socket(fileno=3) as listener:
            uvicorn.Server(uvicorn_config).run(sockets=[listener])

    def serve_pyproc(self) -> None:
        """Register the same predictor with the local JSON worker."""
        sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "worker/python"))
        from pyproc_worker import expose, run_worker

        expose(self.predict)
        run_worker(codec_type="json")


_worker: Final = InferenceWorker(Path(os.environ["INFERENCE_MODEL"]))
predict: Final = _worker.predict


if __name__ == "__main__":
    if os.environ.get("INFERENCE_ADAPTER") == "H":
        _worker.serve_http()
    else:
        _worker.serve_pyproc()
