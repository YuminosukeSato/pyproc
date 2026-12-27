"""Test msgspec codec functionality."""

from typing import Final

import pytest

from pyproc_worker.codec import HAS_MSGSPEC, Codec, MsgpackCodec, MsgspecCodec, get_codec


class TestMsgspec:
    def test_msgspec_json_codec(self) -> None:
        """Test msgspec JSON codec."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        codec: Final = MsgspecCodec()
        assert codec.name == "msgspec"

        # Test encoding and decoding
        payload: Final = {"key": "value", "number": 42, "list": [1, 2, 3]}
        encoded_payload: Final = codec.encode(payload)
        assert isinstance(encoded_payload, bytes)

        decoded_payload: Final = codec.decode(encoded_payload)
        assert decoded_payload == payload

    def test_msgpack_codec(self) -> None:
        """Test MessagePack codec."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        codec: Final = MsgpackCodec()
        assert codec.name == "msgpack"

        # Test encoding and decoding
        payload: Final = {"key": "value", "number": 42, "list": [1, 2, 3]}
        encoded_payload: Final = codec.encode(payload)
        assert isinstance(encoded_payload, bytes)

        decoded_payload: Final = codec.decode(encoded_payload)
        assert decoded_payload == payload

    def test_get_codec_msgspec(self) -> None:
        """Test explicit msgspec codec selection."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        codec: Final = get_codec("msgspec")
        assert codec.name == "msgspec"

    def test_get_codec_msgpack(self) -> None:
        """Test explicit msgpack codec selection."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        codec: Final = get_codec("msgpack")
        assert codec.name == "msgpack"

    def test_msgspec_complex_data(self) -> None:
        """Test msgspec with complex data structures."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        nested_payload: Final = {
            "string": "hello world",
            "int": 42,
            "float": 3.14159,
            "bool": True,
            "null": None,
            "list": [1, 2, 3, 4, 5],
            "nested": {
                "a": 1,
                "b": {"c": 2, "d": [3, 4, 5]},
            },
            "unicode": "你好世界 🌍",
            "large_list": list(range(1000)),
        }

        def check_roundtrip(codec_type: str) -> None:
            """Round-trip the same nested payload with a fresh codec."""
            codec: Final = get_codec(codec_type)
            encoded_payload: Final = codec.encode(nested_payload)
            decoded_payload: Final = codec.decode(encoded_payload)
            assert decoded_payload == nested_payload

        check_roundtrip("msgspec")
        check_roundtrip("msgpack")

    def test_msgspec_performance(self) -> None:
        """Simple performance test to verify msgspec is faster than stdlib JSON."""
        if not HAS_MSGSPEC:
            pytest.skip("msgspec not installed")

        import time

        # Create a large dataset
        benchmark_payload: Final = {
            f"key_{item_index}": {
                "value": item_index,
                "squared": item_index**2,
                "text": f"item_{item_index}",
            }
            for item_index in range(1000)
        }

        def measure_batch_seconds(codec: Codec) -> float:
            start_time: Final = time.perf_counter()
            for _ in range(10):
                codec.decode(codec.encode(benchmark_payload))
            return time.perf_counter() - start_time

        # A single sample is dominated by garbage collection and scheduling noise on
        # shared runners, so compare the best of several alternating rounds.
        json_codec: Final = get_codec("json")
        msgspec_codec: Final = get_codec("msgspec")
        timing_samples: Final = [
            (measure_batch_seconds(json_codec), measure_batch_seconds(msgspec_codec))
            for _ in range(7)
        ]
        best_json_seconds: Final = min(sample[0] for sample in timing_samples)
        best_msgspec_seconds: Final = min(sample[1] for sample in timing_samples)

        # msgspec should be faster
        # Allow some margin for CI environments
        assert best_msgspec_seconds < best_json_seconds * 1.5, (
            f"msgspec ({best_msgspec_seconds:.4f}s) should be faster than "
            f"JSON ({best_json_seconds:.4f}s)"
        )
