from __future__ import annotations

import asyncio
import json
import random
import re
import time
from collections.abc import (
    AsyncGenerator,
    AsyncIterator,
    Awaitable,
    Callable,
    Generator,
    Iterator,
    Mapping,
)
from typing import Any

import httpx

from ..._version import __version__
from ...errors import (
    ProtocolError,
    ServiceUnavailableError,
    raise_connect_error,
    raise_for_response,
    transport_error,
)

# Retry count aligned with e2b's default 3 retries (PR #1998).
_RETRY_COUNT = 3
# Statuses retried when the response carries no Should-Retry header
# (e.g. errors from a load balancer in front of the service).
_RETRYABLE_STATUSES = frozenset({429, 502, 503, 504})
_IDEMPOTENCY_KEY_PATTERN = re.compile(r"[a-z0-9-]+")
# Health-probe timeout (error-classification base, aligned with e2b's 5s).
HEALTH_PROBE_TIMEOUT_SECONDS = 5.0
# Total wall-clock budget for the connection-retry loop: without it, three
# attempts against a black-holed endpoint block for the full read timeout each.
_RETRY_BUDGET_SECONDS = 60.0
_CONNECT_ERRORS = (httpx.ConnectError, httpx.ConnectTimeout)
_CONNECT_HEADERS = {
    "Connect-Protocol-Version": "1",
    "Content-Type": "application/connect+json",
}
QueryParams = Mapping[str, str | int | float | bool | None]
RequestContent = bytes | Iterator[bytes] | AsyncIterator[bytes]


_BACKOFF_BASE_SECONDS = 0.1
_BACKOFF_MAX_SECONDS = 10.0
_BACKOFF_JITTER_MIN = 0.5


def _retry_delay(attempt: int) -> float:
    """Exponential backoff with jitter, aligned with e2b (0.1s -> 10s)."""
    backoff = min(_BACKOFF_BASE_SECONDS * 2**attempt, _BACKOFF_MAX_SECONDS)
    return backoff * (_BACKOFF_JITTER_MIN + random.random() * (1 - _BACKOFF_JITTER_MIN))


def resolve_idempotency_key(key: str | None) -> str | None:
    """Validates a caller-provided ``Idempotency-Key``: 1-255 lowercase
    ASCII letters, digits or hyphens (e.g. a lowercase UUID)."""
    if key is None:
        return None
    if not isinstance(key, str):
        raise ValueError(f"Invalid idempotency_key: expected a string, got {type(key).__name__}.")
    if len(key) < 1 or len(key) > 255:
        raise ValueError(f"Invalid idempotency_key: expected 1-255 characters, got {len(key)}.")
    if _IDEMPOTENCY_KEY_PATTERN.fullmatch(key) is None:
        raise ValueError(
            "Invalid idempotency_key: only lowercase letters, digits and hyphens are allowed."
        )
    return key


def _response_retry_delay(response: httpx.Response, attempt: int) -> float | None:
    """Delay before retrying a failed response, or None when it must not be
    retried. A present ``Should-Retry`` header is authoritative, including an
    explicit ``false``; without it only 429/502/503/504 are retried.
    ``Retry-After`` seconds win over the backoff table."""
    should_retry = response.headers.get("Should-Retry")
    if should_retry is None:
        if response.status_code not in _RETRYABLE_STATUSES:
            return None
    elif should_retry.strip().lower() != "true":
        return None

    raw = response.headers.get("Retry-After")
    if raw is not None:
        try:
            return max(0.0, float(raw.strip()))
        except ValueError:
            pass
    return _retry_delay(attempt)


class SyncTransport:
    def __init__(
        self,
        base_url: str,
        *,
        headers: Mapping[str, str],
        timeout: float,
        transport: httpx.BaseTransport | None = None,
        verify: bool = True,
        response_hook: Callable[[httpx.Response], None] | None = None,
        connect_timeout: float | None = None,
        error_probe: Callable[[], bool | None] | None = None,
    ) -> None:
        request_headers = {"User-Agent": f"devbox-python-sdk/{__version__}", **headers}
        connect = 5.0 if connect_timeout is None else connect_timeout
        self.error_probe = error_probe
        event_hooks = {"response": [response_hook]} if response_hook else None
        # Per-phase timeout: connect fails fast (httpx default 5s when None) so a
        # black-holed endpoint surfaces in seconds; read/write/pool keep the budget.
        self._client = httpx.Client(
            base_url=base_url.rstrip("/"),
            headers=request_headers,
            timeout=httpx.Timeout(timeout, connect=connect),
            transport=transport,
            verify=verify,
            event_hooks=event_hooks,
        )

    def __enter__(self) -> SyncTransport:
        return self

    def __exit__(self, *args: object) -> None:
        self.close()

    def request(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        return _response_body(
            self._send(method, path, json_body=json_body, params=params, headers=headers)
        )

    def request_content(
        self,
        method: str,
        path: str,
        content: bytes,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        return _response_body(
            self._send(method, path, content=content, params=params, headers=headers)
        )

    def request_content_iter(
        self,
        method: str,
        path: str,
        content: Iterator[bytes],
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        """Chunked upload: the iterator is consumed once, so connection
        retries are disabled for this request."""
        return _response_body(
            self._send(method, path, content=content, params=params, headers=headers)
        )

    def request_with_headers(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> tuple[Any, httpx.Headers]:
        response = self._send(method, path, json_body=json_body, params=params, headers=headers)
        return _response_body(response), response.headers

    def request_bytes(
        self,
        method: str,
        path: str,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> bytes:
        return self._send(method, path, params=params, headers=headers).content

    def iter_content(
        self,
        method: str,
        path: str,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Generator[bytes, None, None]:
        """Stream the raw response body in chunks (single attempt, no retry:
        a consumed chunk stream cannot be replayed)."""
        with self._client.stream(method, path, params=params, headers=headers) as response:
            _reject_redirect(response)
            if response.is_error:
                response.read()
                raise_for_response(response)
            yield from response.iter_bytes()

    def connect_unary(
        self,
        path: str,
        json_body: object,
        *,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        request_headers = {
            "Connect-Protocol-Version": "1",
            "Content-Type": "application/json",
            **dict(headers or {}),
        }
        return _response_body(
            self._send("POST", path, json_body=json_body, headers=request_headers)
        )

    def connect_stream(
        self,
        path: str,
        json_body: object,
        *,
        timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Generator[Mapping[str, Any], None, None]:
        request_headers = _connect_headers(timeout, headers)
        network_timeout = httpx.Timeout(self._client.timeout)
        network_timeout.read = _stream_timeout(timeout)
        try:
            with self._client.stream(
                "POST",
                path,
                content=_connect_frame(json_body),
                headers=request_headers,
                timeout=network_timeout,
            ) as response:
                _reject_redirect(response)
                if response.is_error:
                    response.read()
                    raise_for_response(response)
                _validate_connect_response(response)
                decoder = _ConnectDecoder()
                for chunk in response.iter_bytes():
                    yield from decoder.feed(chunk)
                decoder.finish()
        except Exception as error:
            mapped = transport_error(error)
            if mapped is error:
                raise
            raise mapped from error

    def close(self) -> None:
        self._client.close()

    def check_sandbox_health(self) -> bool | None:
        """Internal: probe envd /health for the data-plane error classifier.

        True on 2xx; False on 404 or 502 (the gateway/envd reports the sandbox
        deleted, stopped or gone); None for any other unexpected response
        status; raises on transport failures (including the dedicated 5s probe
        timeout), mirroring e2b's checkSandboxHealth reject semantics. The
        request bypasses _send, so the probe cannot recurse into itself.
        """
        try:
            response = self._client.get("/health", timeout=HEALTH_PROBE_TIMEOUT_SECONDS)
        except httpx.HTTPError as error:
            raise ServiceUnavailableError(str(error)) from error
        if response.status_code in (httpx.codes.NOT_FOUND, httpx.codes.BAD_GATEWAY):
            return False
        if 200 <= response.status_code < 300:
            return True
        return None

    def update_headers(self, headers: Mapping[str, str]) -> None:
        self._client.headers.update(headers)

    def _send(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        content: RequestContent | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> httpx.Response:
        started = time.monotonic()
        # A consumed iterator/async-generator body cannot be replayed, so
        # streaming uploads opt out of the connection-error retry loop.
        replayable = not isinstance(content, (Iterator, AsyncIterator))
        for attempt in range(_RETRY_COUNT + 1):
            try:
                response = self._client.request(
                    method,
                    path,
                    json=json_body,
                    content=content,
                    params=params,
                    headers=headers,
                )
                _reject_redirect(response)
                if response.is_error:
                    delay = _response_retry_delay(response, attempt)
                    if (
                        replayable
                        and delay is not None
                        and attempt < _RETRY_COUNT
                        # A retry is skipped when its wait would eat the
                        # remaining budget (e2b-aligned deadline clamp).
                        and time.monotonic() + delay - started < _RETRY_BUDGET_SECONDS
                    ):
                        response.close()
                        time.sleep(delay)
                        continue
                    raise_for_response(response)
                return response
            except Exception as error:
                if (
                    replayable
                    and isinstance(error, _CONNECT_ERRORS)
                    and attempt < _RETRY_COUNT
                    and time.monotonic() + _retry_delay(attempt) - started < _RETRY_BUDGET_SECONDS
                ):
                    time.sleep(_retry_delay(attempt))
                    continue
                mapped = transport_error(error)
                # e2b-aligned classification: on an ambiguous data-plane failure
                # (connection failure, uncertain 5xx) probe /health once. The
                # probe only appends context to the message; the mapped error
                # type and its fields stay untouched.
                if isinstance(mapped, ServiceUnavailableError) and self.error_probe is not None:
                    try:
                        verdict = self.error_probe()
                    except ServiceUnavailableError as probe_error:
                        mapped.message = (
                            f"{mapped.message} - the health probe also failed ({probe_error})"
                        )
                    else:
                        if verdict is False:
                            mapped.message = (
                                f"{mapped.message} - the health probe reports the sandbox"
                                " is gone; recreate or resume it"
                            )
                        elif verdict is True:
                            mapped.message = (
                                f"{mapped.message} - the health probe reports the sandbox"
                                " is alive (likely a transient envd/proxy issue)"
                            )
                if mapped is error:
                    raise
                raise mapped from error
        raise AssertionError("request retry loop did not return")


class AsyncTransport:
    def __init__(
        self,
        base_url: str,
        *,
        headers: Mapping[str, str],
        timeout: float,
        transport: httpx.AsyncBaseTransport | None = None,
        verify: bool = True,
        response_hook: Callable[[httpx.Response], None] | None = None,
        connect_timeout: float | None = None,
        error_probe: Callable[[], Awaitable[bool | None]] | None = None,
    ) -> None:
        request_headers = {"User-Agent": f"devbox-python-sdk/{__version__}", **headers}
        event_hooks = None
        if response_hook:

            async def invoke_response_hook(response: httpx.Response) -> None:
                response_hook(response)

            event_hooks = {"response": [invoke_response_hook]}
        # Per-phase timeout, mirroring SyncTransport (see the comment there).
        connect = 5.0 if connect_timeout is None else connect_timeout
        self.error_probe = error_probe
        self._client = httpx.AsyncClient(
            base_url=base_url.rstrip("/"),
            headers=request_headers,
            timeout=httpx.Timeout(timeout, connect=connect),
            transport=transport,
            verify=verify,
            event_hooks=event_hooks,
        )

    async def __aenter__(self) -> AsyncTransport:
        return self

    async def __aexit__(self, *args: object) -> None:
        await self.close()

    async def request(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        return _response_body(
            await self._send(method, path, json_body=json_body, params=params, headers=headers)
        )

    async def request_content(
        self,
        method: str,
        path: str,
        content: bytes,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        return _response_body(
            await self._send(method, path, content=content, params=params, headers=headers)
        )

    async def request_content_iter(
        self,
        method: str,
        path: str,
        content: AsyncGenerator[bytes, None] | Iterator[bytes],
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        """Chunked upload: the iterator is consumed once, so connection
        retries are disabled for this request."""
        return _response_body(
            await self._send(method, path, content=content, params=params, headers=headers)
        )

    async def request_with_headers(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> tuple[Any, httpx.Headers]:
        response = await self._send(
            method, path, json_body=json_body, params=params, headers=headers
        )
        return _response_body(response), response.headers

    async def request_bytes(
        self,
        method: str,
        path: str,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> bytes:
        return (await self._send(method, path, params=params, headers=headers)).content

    def aiter_content(
        self,
        method: str,
        path: str,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> AsyncGenerator[bytes, None]:
        """Stream the raw response body in chunks (single attempt, no retry:
        a consumed chunk stream cannot be replayed)."""
        return self._aiter_content(method, path, params=params, headers=headers)

    async def _aiter_content(
        self,
        method: str,
        path: str,
        *,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> AsyncGenerator[bytes, None]:
        async with self._client.stream(method, path, params=params, headers=headers) as response:
            _reject_redirect(response)
            if response.is_error:
                await response.aread()
                raise_for_response(response)
            async for chunk in response.aiter_bytes():
                yield chunk

    async def connect_unary(
        self,
        path: str,
        json_body: object,
        *,
        headers: Mapping[str, str] | None = None,
    ) -> Any:
        request_headers = {
            "Connect-Protocol-Version": "1",
            "Content-Type": "application/json",
            **dict(headers or {}),
        }
        return _response_body(
            await self._send("POST", path, json_body=json_body, headers=request_headers)
        )

    async def connect_stream(
        self,
        path: str,
        json_body: object,
        *,
        timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> AsyncGenerator[Mapping[str, Any], None]:
        request_headers = _connect_headers(timeout, headers)
        network_timeout = httpx.Timeout(self._client.timeout)
        network_timeout.read = _stream_timeout(timeout)
        try:
            async with self._client.stream(
                "POST",
                path,
                content=_connect_frame(json_body),
                headers=request_headers,
                timeout=network_timeout,
            ) as response:
                async for event in _connect_events(response, _ConnectDecoder()):
                    yield event
        except Exception as error:
            mapped = transport_error(error)
            if mapped is error:
                raise
            raise mapped from error

    async def close(self) -> None:
        await self._client.aclose()

    async def check_sandbox_health(self) -> bool | None:
        """Async counterpart of SyncTransport.check_sandbox_health."""
        try:
            response = await self._client.get("/health", timeout=HEALTH_PROBE_TIMEOUT_SECONDS)
        except httpx.HTTPError as error:
            raise ServiceUnavailableError(str(error)) from error
        if response.status_code in (httpx.codes.NOT_FOUND, httpx.codes.BAD_GATEWAY):
            return False
        if 200 <= response.status_code < 300:
            return True
        return None

    def update_headers(self, headers: Mapping[str, str]) -> None:
        self._client.headers.update(headers)

    async def _send(
        self,
        method: str,
        path: str,
        *,
        json_body: object | None = None,
        content: RequestContent | None = None,
        params: QueryParams | None = None,
        headers: Mapping[str, str] | None = None,
    ) -> httpx.Response:
        started = time.monotonic()
        # A consumed iterator/async-generator body cannot be replayed, so
        # streaming uploads opt out of the connection-error retry loop.
        replayable = not isinstance(content, (Iterator, AsyncIterator))
        for attempt in range(_RETRY_COUNT + 1):
            try:
                response = await self._client.request(
                    method,
                    path,
                    json=json_body,
                    content=content,
                    params=params,
                    headers=headers,
                )
                _reject_redirect(response)
                if response.is_error:
                    delay = _response_retry_delay(response, attempt)
                    if (
                        replayable
                        and delay is not None
                        and attempt < _RETRY_COUNT
                        and time.monotonic() + delay - started < _RETRY_BUDGET_SECONDS
                    ):
                        await response.aclose()
                        await asyncio.sleep(delay)
                        continue
                    raise_for_response(response)
                return response
            except Exception as error:
                if (
                    replayable
                    and isinstance(error, _CONNECT_ERRORS)
                    and attempt < _RETRY_COUNT
                    and time.monotonic() + _retry_delay(attempt) - started < _RETRY_BUDGET_SECONDS
                ):
                    await asyncio.sleep(_retry_delay(attempt))
                    continue
                mapped = transport_error(error)
                # e2b-aligned classification, mirroring SyncTransport._send:
                # probe /health on an ambiguous failure and only append context.
                if isinstance(mapped, ServiceUnavailableError) and self.error_probe is not None:
                    try:
                        verdict = await self.error_probe()
                    except ServiceUnavailableError as probe_error:
                        mapped.message = (
                            f"{mapped.message} - the health probe also failed ({probe_error})"
                        )
                    else:
                        if verdict is False:
                            mapped.message = (
                                f"{mapped.message} - the health probe reports the sandbox"
                                " is gone; recreate or resume it"
                            )
                        elif verdict is True:
                            mapped.message = (
                                f"{mapped.message} - the health probe reports the sandbox"
                                " is alive (likely a transient envd/proxy issue)"
                            )
                if mapped is error:
                    raise
                raise mapped from error
        raise AssertionError("request retry loop did not return")


async def _connect_events(
    response: httpx.Response, decoder: _ConnectDecoder
) -> AsyncGenerator[Mapping[str, Any], None]:
    _reject_redirect(response)
    if response.is_error:
        await response.aread()
        raise_for_response(response)
    _validate_connect_response(response)
    async for chunk in response.aiter_bytes():
        for event in decoder.feed(chunk):
            yield event
    decoder.finish()


def _reject_redirect(response: httpx.Response) -> None:
    if response.is_redirect:
        raise ProtocolError("DevBox service returned an unexpected redirect")


class _ConnectDecoder:
    def __init__(self) -> None:
        self._buffer = bytearray()
        self._ended = False

    def feed(self, chunk: bytes) -> Iterator[Mapping[str, Any]]:
        if self._ended and chunk:
            raise ProtocolError("EnvD sent data after the Connect stream ended")
        self._buffer.extend(chunk)
        while len(self._buffer) >= 5:
            flags = self._buffer[0]
            size = int.from_bytes(self._buffer[1:5], "big")
            if len(self._buffer) < size + 5:
                return
            end = size + 5
            data = bytes(self._buffer[5:end])
            del self._buffer[:end]
            if flags & 1:
                raise ProtocolError("compressed Connect messages are not supported")
            payload = _decode_mapping(data)
            if flags & 2:
                self._ended = True
                error = payload.get("error")
                if isinstance(error, Mapping):
                    raise_connect_error(error)
                if self._buffer:
                    raise ProtocolError("EnvD sent data after the Connect stream ended")
                return
            yield payload

    def finish(self) -> None:
        if self._buffer:
            raise ProtocolError("EnvD returned a truncated Connect stream")
        if not self._ended:
            raise ProtocolError("EnvD closed the Connect stream without a trailer")


def _connect_headers(timeout: float | None, headers: Mapping[str, str] | None) -> dict[str, str]:
    result = {**_CONNECT_HEADERS, **dict(headers or {})}
    normalized_timeout = _stream_timeout(timeout)
    if normalized_timeout:
        result["Connect-Timeout-Ms"] = str(max(1, round(normalized_timeout * 1000)))
    return result


def _connect_frame(value: object) -> bytes:
    data = json.dumps(value, separators=(",", ":")).encode()
    return bytes([0]) + len(data).to_bytes(4, "big") + data


def _stream_timeout(value: float | None) -> float | None:
    if value is not None and value < 0:
        raise ValueError("timeout must be non-negative or None")
    return value if value and value > 0 else None


def _validate_connect_response(response: httpx.Response) -> None:
    content_type = response.headers.get("Content-Type", "").split(";", 1)[0].lower()
    if content_type != "application/connect+json":
        raise ProtocolError("EnvD returned an invalid Connect content type")


def _decode_mapping(data: bytes) -> Mapping[str, Any]:
    try:
        value = json.loads(data)
    except ValueError as error:
        raise ProtocolError("EnvD returned invalid Connect JSON") from error
    if not isinstance(value, Mapping):
        raise ProtocolError("EnvD returned an invalid Connect message")
    return value


def _response_body(response: httpx.Response) -> Any:
    if response.status_code == 204 or not response.content:
        return None
    try:
        return response.json()
    except ValueError as error:
        raise ProtocolError("DevBox returned invalid JSON") from error
