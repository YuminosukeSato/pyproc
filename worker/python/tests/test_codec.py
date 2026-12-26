"""Test codec functionality."""

import pytest

import pyproc_worker.codec as codec_module
from pyproc_worker.codec import (
    HAS_MSGSPEC,
    HAS_ORJSON,
    JSONCodec,
    OrjsonCodec,
    get_codec,
)


def test_json_codec() -> None:
    """Test standard JSON codec."""
    codec = JSONCodec()
    assert codec.name == "json-stdlib"

    # Test encoding and decoding
    payload = {"key": "value", "number": 42, "list": [1, 2, 3]}
    encoded_payload = codec.encode(payload)
    assert isinstance(encoded_payload, bytes)

    decoded_payload = codec.decode(encoded_payload)
    assert decoded_payload == payload


def test_orjson_codec() -> None:
    """Test orjson codec if available."""
    if not HAS_ORJSON:
        pytest.skip("orjson not installed")

    codec = OrjsonCodec()
    assert codec.name == "json-orjson"

    # Test encoding and decoding
    payload = {"key": "value", "number": 42, "list": [1, 2, 3]}
    encoded_payload = codec.encode(payload)
    assert isinstance(encoded_payload, bytes)

    decoded_payload = codec.decode(encoded_payload)
    assert decoded_payload == payload


def test_get_codec_auto() -> None:
    """Test automatic codec selection."""
    codec = get_codec("auto")

    if HAS_MSGSPEC:
        assert codec.name == "msgspec"
    else:
        assert codec.name == "json-stdlib"


def test_auto_never_selects_orjson(monkeypatch: pytest.MonkeyPatch) -> None:
    """Orjson has unfixed memory safety advisories and must stay opt-in."""
    monkeypatch.setattr(codec_module, "HAS_MSGSPEC", False)
    monkeypatch.setattr(codec_module, "HAS_ORJSON", True)
    assert get_codec("auto").name == "json-stdlib"


def test_get_codec_json() -> None:
    """Test explicit JSON codec selection."""
    codec = get_codec("json")
    assert codec.name == "json-stdlib"


def test_get_codec_orjson() -> None:
    """Test explicit orjson codec selection."""
    if not HAS_ORJSON:
        pytest.skip("orjson not installed")

    codec = get_codec("orjson")
    assert codec.name == "json-orjson"


def test_codec_roundtrip() -> None:
    """Test that all codecs can roundtrip various data types."""
    sample_payloads = [
        {"simple": "string"},
        {"number": 123.456},
        {"list": [1, 2, 3, 4, 5]},
        {"nested": {"a": 1, "b": {"c": 2}}},
        {"unicode": "こんにちは世界"},
        {"special": "!@#$%^&*()"},
    ]

    codec_types = ["json"]
    if HAS_ORJSON:
        codec_types.append("orjson")

    for codec_type in codec_types:
        codec = get_codec(codec_type)
        for payload in sample_payloads:
            encoded_payload = codec.encode(payload)
            decoded_payload = codec.decode(encoded_payload)
            assert decoded_payload == payload, (
                f"Failed roundtrip for {codec_type} with data: {payload}"
            )


def test_invalid_codec_type() -> None:
    """Test that invalid codec type raises error."""
    with pytest.raises(ValueError, match="Unknown codec type"):
        get_codec("invalid")
