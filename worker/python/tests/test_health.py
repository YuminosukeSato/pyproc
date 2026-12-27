from typing import Final

from pyproc_worker import health


class TestHealth:
    def test_health_returns_fields(self) -> None:
        health_response: Final = health({})
        assert isinstance(health_response, dict)
        assert health_response.get("status") == "healthy"
        assert "pid" in health_response
