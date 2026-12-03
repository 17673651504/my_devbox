"""Idempotent sandbox create: key validation, header propagation and the
Should-Retry/409 idempotency_in_progress retry protocol (e2b-aligned)."""

from typing import Any
from unittest.mock import patch

import httpx
import pytest

from devbox.api.client._transport import SyncTransport, resolve_idempotency_key
from devbox.errors import ConflictError
from devbox.sandbox.sandbox_api import Sandboxes


def _transport(handler: Any) -> SyncTransport:
    return SyncTransport(
        "https://manager.example.test",
        headers={},
        timeout=30,
        transport=httpx.MockTransport(handler),
    )


def _sandbox_response() -> dict[str, Any]:
    return {
        "sandboxId": "sbx-1",
        "templateId": "default",
        "clientID": "c",
        "envdVersion": "1",
        "domain": "https://runtime.example.test",
        "tunnelId": "t1",
        "connectToken": "tk",
        "tokenExpiration": 4_000_000_000,
    }


class TestResolveIdempotencyKey:
    def test_accepts_lowercase_uuid(self) -> None:
        uuid = "3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c"
        assert resolve_idempotency_key(uuid) == uuid

    def test_accepts_none(self) -> None:
        assert resolve_idempotency_key(None) is None

    @pytest.mark.parametrize(
        "bad",
        ["", "UPPER", "a_b", "a b", "a" * 256, "键", 123],
    )
    def test_rejects_hostile_values(self, bad: Any) -> None:
        with pytest.raises(ValueError):
            resolve_idempotency_key(bad)


class TestCreateWithKey:
    def test_sends_the_idempotency_key_header(self) -> None:
        seen: dict[str, str] = {}

        def handler(request: httpx.Request) -> httpx.Response:
            seen["key"] = request.headers.get("Idempotency-Key") or ""
            return httpx.Response(201, json=_sandbox_response())

        with _transport(handler) as transport:
            sandboxes = Sandboxes(transport)
            sandboxes.create("default", idempotency_key="3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c")
        assert seen["key"] == "3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c"

    def test_omits_the_header_without_a_key(self) -> None:
        seen: dict[str, str] = {}

        def handler(request: httpx.Request) -> httpx.Response:
            seen["present"] = "Idempotency-Key" in request.headers and "yes" or "no"
            return httpx.Response(201, json=_sandbox_response())

        with _transport(handler) as transport:
            sandboxes = Sandboxes(transport)
            sandboxes.create("default")
        assert seen["present"] == "no"

    def test_retries_409_idempotency_in_progress(self) -> None:
        attempts = 0

        def handler(request: httpx.Request) -> httpx.Response:
            nonlocal attempts
            attempts += 1
            if attempts == 1:
                return httpx.Response(
                    409,
                    json={"error": "idempotency_in_progress", "message": "in progress"},
                    headers={"Should-Retry": "true", "Retry-After": "0"},
                )
            return httpx.Response(201, json=_sandbox_response())

        with _transport(handler) as transport:
            sandboxes = Sandboxes(transport)
            sandbox = sandboxes.create(
                "default", idempotency_key="3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c"
            )
        assert sandbox.sandbox_id == "sbx-1"
        assert attempts == 2

    def test_does_not_retry_409_without_should_retry(self) -> None:
        attempts = 0

        def handler(request: httpx.Request) -> httpx.Response:
            nonlocal attempts
            attempts += 1
            return httpx.Response(409, json={"error": "conflict", "message": "plain"})

        with _transport(handler) as transport, pytest.raises(ConflictError):
            sandboxes = Sandboxes(transport)
            sandboxes.create("default", idempotency_key="abc-123")
        assert attempts == 1