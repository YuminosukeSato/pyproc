"""Public Python entry points for calling trusted functions from Go."""

from __future__ import annotations

import logging
import os
import socket  # noqa: TC003 - preserve runtime type introspection of _bind_socket
import sys
from typing import Any, Final

from ._endpoints import METHODS
from ._endpoints import expose as expose
from ._transport import MAX_FRAME_SIZE as MAX_FRAME_SIZE
from ._transport import FramedConnection as FramedConnection
from ._transport import UnixListener as _UnixListener
from ._worker import Worker as Worker
from .cancellation import CancellationError as CancellationError
from .cancellation import CancellationManager as CancellationManager
from .codec import Codec as Codec
from .codec import get_codec as get_codec
from .tracing import get_tracing as get_tracing

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s - %(name)s - %(levelname)s - %(message)s",
    stream=sys.stderr,
)
logger: Final = logging.getLogger(__name__)
# Existing callers can inspect registered endpoints through this read-only view.
_exposed_functions: Final = METHODS


def _bind_socket(socket_path: str) -> socket.socket:
    """Bind the listening socket for callers using the original helper."""
    return _UnixListener(socket_path).bind()


def run_worker(socket_path: str | None = None, codec_type: str = "auto") -> None:
    """Run the worker on a Unix socket.

    Args:
        socket_path: Explicit path, falling back to PYPROC_SOCKET_PATH.
        codec_type: Codec selection, overridden by PYPROC_CODEC_TYPE when nonempty.

    Raises:
        ValueError: No socket path is configured.

    """
    Worker.from_environment(socket_path, codec_type).start()


@expose
def health(_req: Any) -> dict[str, Any]:
    """Report the process ID of the worker answering this request."""
    return {"status": "healthy", "pid": os.getpid()}
