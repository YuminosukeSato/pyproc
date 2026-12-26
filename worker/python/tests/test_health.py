from pyproc_worker import health


def test_health_returns_fields() -> None:
    health_response = health({})
    assert isinstance(health_response, dict)
    assert health_response.get("status") == "healthy"
    assert "pid" in health_response
