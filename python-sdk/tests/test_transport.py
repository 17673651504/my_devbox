from __future__ import annotations

from collections.abc import Callable
from unittest.mock import patch

import httpx
import pytest

import devbox.api.client._transport as transport_module
from devbox import NotFoundError, ProtocolError
from devbox.api.client._transport import AsyncTransport, SyncTransport
from devbox.connection_config import gateway_verify_tls


@pytest.mark.parametrize("value", ["true", "1", "yes", "on", " TRUE "])
def test_gateway_tls_debug_opt_in(monkeypatch: pytest.MonkeyPatch, value: str) -> None:
    monkeypatch.setenv("DEVBOX_GATEWAY_SKIP_TLS_VERIFY", value)
    with pytest.warns(RuntimeWarning, match="disabled for debugging"):
        assert gateway_verify_tls() is False


@pytest.mark.parametrize("value", ["", "false", "0", "no", "off", "typo"])
def test_gateway_tls_enabled_by_default(monkeypatch: pytest.MonkeyPatch, value: str) -> None:
    monkeypatch.setenv("DEVBOX_GATEWAY_SKIP_TLS_VERIFY", value)
    monkeypatch.setenv("DEVBOX_SKIP_TLS_VERIFY", "true")
    assert gateway_verify_tls() is True


@pytest.mark.parametrize("verify", [True, False])
def test_sync_tls_is_explicit(monkeypatch: pytest.MonkeyPatch, verify: bool) -> None:
    monkeypatch.setenv("DEVBOX_GATEWAY_SKIP_TLS_VERIFY", "true")
    monkeypatch.setenv("DEVBOX_SKIP_TLS_VERIFY", "true")
    with patch.object(httpx, "Client") as constructor:
        SyncTransport("https://api.test", headers={}, timeout=30)
        assert constructor.call_args.kwargs["verify"] is True
        SyncTransport("https://runtime.test", headers={}, timeout=30, verify=verify)
        assert constructor.call_args.kwargs["verify"] is verify


def test_response_hook_receives_refresh_headers() -> None:
    seen: list[str] = []

    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            headers={"X-Devbox-Connect-Token-Refreshed": "new-token"},
        )

    transport = SyncTransport(
        "https://runtime.test",
        headers={},
        timeout=30,
        transport=httpx.MockTransport(handler),
        response_hook=lambda response: seen.append(
            response.headers["X-Devbox-Connect-Token-Refreshed"]
        ),
    )
    with transport:
        transport.request("GET", "/health")

    assert seen == ["new-token"]


@pytest.mark.asyncio
async def test_async_response_hook_receives_refresh_headers() -> None:
    seen: list[str] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(
            200,
            headers={"X-Devbox-Connect-Token-Refreshed": "new-token"},
        )

    transport = AsyncTransport(
        "https://runtime.test",
        headers={},
        timeout=30,
        transport=httpx.MockTransport(handler),
        response_hook=lambda response: seen.append(
            response.headers["X-Devbox-Connect-Token-Refreshed"]
        ),
    )
    try:
        await transport.request("GET", "/health")
    finally:
        await transport.close()

    assert seen == ["new-token"]


@pytest.mark.parametrize("verify", [True, False])
def test_async_tls_is_explicit(monkeypatch: pytest.MonkeyPatch, verify: bool) -> None:
    monkeypatch.setenv("DEVBOX_GATEWAY_SKIP_TLS_VERIFY", "true")
    monkeypatch.setenv("DEVBOX_SKIP_TLS_VERIFY", "true")
    with patch.object(httpx, "AsyncClient") as constructor:
        AsyncTransport("https://api.test", headers={}, timeout=30)
        assert constructor.call_args.kwargs["verify"] is True
        AsyncTransport("https://runtime.test", headers={}, timeout=30, verify=verify)
        assert constructor.call_args.kwargs["verify"] is verify


def test_retries_connection_establishment_only(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(transport_module, "_CONNECT_RETRY_DELAYS", (0.0, 0.0))
    attempts = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        if attempts < 3:
            raise httpx.ConnectError("connection refused", request=request)
        return httpx.Response(200, json={"status": "ready"})

    with _transport(handler) as transport:
        assert transport.request("POST", "/sandboxes", json_body={}) == {"status": "ready"}

    assert attempts == 3


def test_retries_bare_503_fallback() -> None:
    """A bare 503 without a Should-Retry header is retried once (the
    load-balancer fallback), matching the e2b-aligned status fallback."""
    attempts = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            return httpx.Response(503, json={"message": "unavailable"})
        return httpx.Response(200, json={"ok": True})

    with _transport(handler) as transport:
        assert transport.request("GET", "/sandboxes") == {"ok": True}

    assert attempts == 2


def test_does_not_retry_404() -> None:
    """Non-retryable statuses return after the first attempt."""
    attempts = 0

    def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        return httpx.Response(404, json={"message": "missing"})

    with _transport(handler) as transport, pytest.raises(NotFoundError):
        transport.request("GET", "/sandboxes")

    assert attempts == 1


def test_does_not_hide_programming_errors() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        raise RuntimeError("broken callback")

    with _transport(handler) as transport, pytest.raises(RuntimeError, match="broken callback"):
        transport.request("GET", "/sandboxes")


def test_rejects_redirects() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(302, headers={"Location": "https://login.test"})

    with (
        _transport(handler) as transport,
        pytest.raises(ProtocolError, match="unexpected redirect"),
    ):
        transport.request("GET", "/sandboxes")


def test_connect_stream_rejects_redirects() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        return httpx.Response(302, headers={"Location": "https://login.test"})

    with (
        _transport(handler) as transport,
        pytest.raises(ProtocolError, match="unexpected redirect"),
    ):
        next(transport.connect_stream("/process.Process/Start", {}))


@pytest.mark.asyncio
async def test_async_retries_connection_establishment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(transport_module, "_CONNECT_RETRY_DELAYS", (0.0,))
    attempts = 0

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            raise httpx.ConnectError("connection refused", request=request)
        return httpx.Response(200, json={"status": "ready"})

    transport = AsyncTransport(
        "https://api.test",
        headers={},
        timeout=30,
        transport=httpx.MockTransport(handler),
    )
    try:
        assert await transport.request("POST", "/sandboxes", json_body={}) == {"status": "ready"}
    finally:
        await transport.close()

    assert attempts == 2


def _transport(
    handler: Callable[[httpx.Request], httpx.Response],
) -> SyncTransport:
    return SyncTransport(
        "https://api.test",
        headers={},
        timeout=30,
        transport=httpx.MockTransport(handler),
    )


@pytest.mark.parametrize("read_timeout", [None, 60])
def test_stream_preserves_connection_timeout(read_timeout: float | None) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        # Connect fails fast (httpx default 5s); other phases keep the caller's budget.
        assert request.extensions["timeout"] == {
            "connect": 5.0,
            "read": read_timeout,
            "write": 7,
            "pool": 7,
        }
        return httpx.Response(
            200,
            content=b"\x02\x00\x00\x00\x02{}",
            headers={"Content-Type": "application/connect+json"},
        )

    with SyncTransport(
        "https://runtime.test", headers={}, timeout=7, transport=httpx.MockTransport(handler)
    ) as transport:
        assert list(transport.connect_stream("/stream", {}, timeout=read_timeout)) == []


@pytest.mark.asyncio
async def test_async_stream_preserves_connection_timeout() -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        assert request.extensions["timeout"] == {
            "connect": 5.0,
            "read": None,
            "write": 7,
            "pool": 7,
        }
        return httpx.Response(
            200,
            content=b"\x02\x00\x00\x00\x02{}",
            headers={"Content-Type": "application/connect+json"},
        )

    async with AsyncTransport(
        "https://runtime.test", headers={}, timeout=7, transport=httpx.MockTransport(handler)
    ) as transport:
        assert [event async for event in transport.connect_stream("/stream", {})] == []


@pytest.mark.parametrize("connect_timeout", [3.0, None])
def test_connect_timeout_is_configurable(connect_timeout: float | None) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        expected = 5.0 if connect_timeout is None else connect_timeout
        assert request.extensions["timeout"]["connect"] == expected
        return httpx.Response(200, json={"ok": True})

    with SyncTransport(
        "https://api.test",
        headers={},
        timeout=150,
        transport=httpx.MockTransport(handler),
        connect_timeout=connect_timeout,
    ) as transport:
        transport.request("GET", "/health")
