"""Codec implementations for pyproc worker."""

from __future__ import annotations

import json
from abc import ABC, abstractmethod
from typing import Any, Final

from ._final import FinalFields

try:
    import orjson
except ImportError:
    HAS_ORJSON: Final = False
else:
    HAS_ORJSON: Final = True

try:
    from msgspec import json as _msgspec_json_module
    from msgspec import msgpack as _msgspec_msgpack_module
except ImportError:
    msgspec_json_module: Final = None
    msgspec_msgpack_module: Final = None
else:
    msgspec_json_module: Final = _msgspec_json_module
    msgspec_msgpack_module: Final = _msgspec_msgpack_module

HAS_MSGSPEC: Final = msgspec_json_module is not None and msgspec_msgpack_module is not None


class Codec(ABC):
    """Abstract base class for codecs."""

    __slots__ = ()

    @abstractmethod
    def encode(self, obj: Any) -> bytes:
        """Encode an object to bytes."""

    @abstractmethod
    def decode(self, data: bytes) -> Any:
        """Decode bytes to an object."""

    @property
    @abstractmethod
    def name(self) -> str:
        """Return the codec name."""


class JSONCodec(Codec):
    """Standard library JSON codec."""

    __slots__ = ()

    def encode(self, obj: Any) -> bytes:
        """Encode a JSON value as UTF-8."""
        return json.dumps(obj).encode("utf-8")

    def decode(self, data: bytes) -> Any:
        """Decode UTF-8 JSON bytes."""
        return json.loads(data.decode("utf-8"))

    @property
    def name(self) -> str:
        """Return the standard library codec name."""
        return "json-stdlib"


class OrjsonCodec(Codec):
    """orjson-based JSON codec, used only when requested explicitly.

    All orjson releases up to 3.13.0 are affected by unfixed memory safety
    advisories (GHSA-x24x-6cph-g679, GHSA-8w9h-qcf8-jg86), so avoid it for
    untrusted input.
    """

    __slots__ = ()

    def __init__(self) -> None:
        """Require the optional orjson dependency."""
        if not HAS_ORJSON:
            error_message: Final = (
                "orjson is not installed. Install with: uv add 'pyproc-worker[orjson]'"
            )
            raise ImportError(error_message)

    def encode(self, obj: Any) -> bytes:
        """Encode a JSON value with orjson."""
        return orjson.dumps(obj)

    def decode(self, data: bytes) -> Any:
        """Decode JSON bytes with orjson."""
        return orjson.loads(data)

    @property
    def name(self) -> str:
        """Return the orjson codec name."""
        return "json-orjson"


class _MsgspecCodec(FinalFields, Codec):
    """Reuse one encoder and decoder for the selected msgspec format."""

    __slots__ = ("__decoder", "__encoder")

    __encoder: Final[_msgspec_json_module.Encoder | _msgspec_msgpack_module.Encoder]
    __decoder: Final[_msgspec_json_module.Decoder[Any] | _msgspec_msgpack_module.Decoder[Any]]

    def __init__(self, module: Any) -> None:
        """Construct both components from the same format module."""
        if not HAS_MSGSPEC or module is None:
            error_message: Final = "msgspec is not installed. Install with: uv add msgspec"
            raise ImportError(error_message)
        self.__encoder = module.Encoder()
        self.__decoder = module.Decoder()

    @property
    def encoder(self) -> _msgspec_json_module.Encoder | _msgspec_msgpack_module.Encoder:
        """Return the original encoder."""
        return self.__encoder

    @property
    def decoder(self) -> _msgspec_json_module.Decoder[Any] | _msgspec_msgpack_module.Decoder[Any]:
        """Return the original decoder."""
        return self.__decoder

    def encode(self, obj: Any) -> bytes:
        """Encode an object in this codec's format."""
        return self.__encoder.encode(obj)

    def decode(self, data: bytes) -> Any:
        """Decode bytes in this codec's format."""
        return self.__decoder.decode(data)


class MsgspecCodec(_MsgspecCodec):
    """JSON codec using msgspec."""

    __slots__ = ()

    def __init__(self) -> None:
        """Use the msgspec JSON format."""
        super().__init__(msgspec_json_module)

    @property
    def name(self) -> str:
        """Return the msgspec JSON codec name."""
        return "msgspec"


class MsgpackCodec(_MsgspecCodec):
    """MessagePack codec using msgspec."""

    __slots__ = ()

    def __init__(self) -> None:
        """Use the msgspec MessagePack format."""
        super().__init__(msgspec_msgpack_module)

    @property
    def name(self) -> str:
        """Return the MessagePack codec name."""
        return "msgpack"


def get_codec(codec_type: str = "auto") -> Codec:
    """Get a codec instance by type.

    Args:
        codec_type: One of "auto", "json", "orjson", "msgspec", "msgpack".
            "auto" uses msgspec, or the standard library without it.

    Returns:
        A codec ready to encode and decode messages.

    Raises:
        ImportError: The selected codec is unavailable.
        ValueError: The codec name is unknown.

    """
    if codec_type == "auto":
        # orjson is never picked implicitly, see OrjsonCodec
        return MsgspecCodec() if HAS_MSGSPEC else JSONCodec()
    if codec_type == "json":
        return JSONCodec()
    if codec_type == "orjson":
        return OrjsonCodec()
    if codec_type == "msgspec":
        return MsgspecCodec()
    if codec_type == "msgpack":
        return MsgpackCodec()
    error_message: Final = f"Unknown codec type: {codec_type}"
    raise ValueError(error_message)


default_codec: Final = get_codec("auto")
