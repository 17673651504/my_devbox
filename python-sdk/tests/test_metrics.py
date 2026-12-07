from __future__ import annotations

from collections.abc import Callable
from datetime import datetime, timezone
from typing import Any

import httpx
import pytest

from devbox import AsyncDevBox, DevBox, SandboxMetrics
from devbox.sandbox.sandbox_api import _metrics_timestamp


def _metrics_point(seq: int, **extra: object) -> dict[str, Any]:
    return {
        "timestamp": f"2026-11-18T08:00:0{seq}Z",
        "timestampUnix": 1_794_988_800 + seq,
        "cpuCount": 2,
        "cpuUsedPct": 12.5,
        "memTotal": 2_700_000_000,
        "memUsed": 300_000_000,
        "memCache": 500_000_000,
        "diskTotal": 10_737_418_240,
        "diskUsed": 1_073_741_824,
        **extra,
    }


def _client(handler: Callable[[httpx.Request], httpx.Response]) -> DevBox:
    return DevBox(
        api_key="secret", api_url="https://api.test", http_transport=httpx.MockTransport(handler)
    )


def _connect_response() -> dict[str, object]:
    return {
        "templateID": "base",
        "sandboxID": "sbx_123",
        "clientID": "client_1",
        "envdVersion": "1.0.0",
        "domain": "https://runtime.example.test",
        "sandboxProxyDomain": "devbox.example.test",
        "trafficAccessToken": "traffic-token",
        "tunnelId": "aaaadysa",
        "connectToken": "connect-token",
        "tokenLifetime": 86400,
        "tokenExpiration": 4000000000,
        "tunnelLifetime": 86400,
        "tunnelExpiration": 1788946515,
    }


def test_get_metrics_parses_series_sorted_and_tolerates_missing_extensions() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            return httpx.Response(201, json=_connect_response())
        assert request.url.path == "/sandboxes/sbx_123/metrics"
        assert dict(request.url.params) == {}
        # Wire order is descending on purpose: the SDK must sort ascending.
        return httpx.Response(200, json=[_metrics_point(1), _metrics_point(0)])

    with _client(handler) as api:
        sandbox = api.sandboxes.create()
        try:
            series = sandbox.get_metrics()
        finally:
            sandbox.close()

    assert isinstance(series, tuple)
    assert [point.timestamp_unix for point in series] == [1_794_988_800, 1_794_988_801]
    first, second = series
    assert isinstance(first, SandboxMetrics)
    assert first.timestamp == datetime(2026, 11, 18, 8, 0, 0, tzinfo=timezone.utc)
    assert first.cpu_count == 2
    assert first.cpu_used_pct == 12.5
    assert first.memory_total_bytes == 2_700_000_000
    assert first.disk_used_bytes == 1_073_741_824
    # Extension fields default when the Manager omits them.
    for point in (first, second):
        assert point.timestamp is not None
        assert point.cpu_possible is None
        assert point.cpu_target is None
        assert point.cpu_target_attempts is None
        assert point.cpu_write_pending_ms is None
        assert point.envd_version is None


def test_get_metrics_empty_series() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            return httpx.Response(201, json=_connect_response())
        return httpx.Response(200, json=[])

    with _client(handler) as api:
        sandbox = api.sandboxes.create()
        try:
            assert sandbox.get_metrics() == ()
        finally:
            sandbox.close()


def test_get_metrics_normalizes_int_and_datetime_bounds() -> None:
    seen: list[dict[str, str]] = []

    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            return httpx.Response(201, json=_connect_response())
        seen.append(dict(request.url.params))
        return httpx.Response(200, json=[])

    naive = datetime(2026, 1, 1, 0, 0, 0)
    aware = datetime(2026, 1, 2, 3, 4, 5, tzinfo=timezone.utc)
    with _client(handler) as api:
        sandbox = api.sandboxes.create()
        try:
            sandbox.get_metrics(start=1000, end=2000)
            sandbox.get_metrics(start=naive)
            sandbox.get_metrics(end=aware)
        finally:
            sandbox.close()

    assert seen[0] == {"start": "1000", "end": "2000"}
    # A naive datetime is read as UTC (the bare .timestamp() would use the
    # local zone, so pin the expected epoch directly).
    assert seen[1] == {"start": "1767225600"}
    # An aware datetime converts to its Unix seconds.
    assert seen[2] == {"end": str(int(aware.timestamp()))}


def test_get_metrics_rejects_invalid_bounds() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            return httpx.Response(201, json=_connect_response())
        return httpx.Response(200, json=[])

    with _client(handler) as api:
        sandbox = api.sandboxes.create()
        try:
            with pytest.raises(ValueError, match="start"):
                sandbox.get_metrics(start="1000")  # type: ignore[arg-type]
            with pytest.raises(ValueError, match="end"):
                sandbox.get_metrics(end=True)
        finally:
            sandbox.close()


def test_metrics_timestamp_normalization() -> None:
    assert _metrics_timestamp(1760000000, "start") == 1760000000
    assert _metrics_timestamp(datetime(2026, 1, 1), "start") == 1767225600
    aware = datetime(2026, 1, 1, 1, 0, 0, tzinfo=timezone.utc)
    assert _metrics_timestamp(aware, "end") == 1767229200
    with pytest.raises(ValueError, match="start"):
        _metrics_timestamp("1000", "start")  # type: ignore[arg-type]


@pytest.mark.asyncio
async def test_async_get_metrics_parses_series() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            return httpx.Response(201, json=_connect_response())
        return httpx.Response(200, json=[_metrics_point(0, envdVersion="v0.1.2", cpuPossible=4)])

    api = AsyncDevBox(
        api_key="secret", api_url="https://api.test", http_transport=httpx.MockTransport(handler)
    )
    try:
        sandbox = await api.sandboxes.create()
        try:
            series = await sandbox.get_metrics()
        finally:
            await sandbox.close()
    finally:
        await api.close()

    assert len(series) == 1
    point = series[0]
    assert point.cpu_possible == 4
    assert point.cpu_target is None
    assert point.envd_version == "v0.1.2"
