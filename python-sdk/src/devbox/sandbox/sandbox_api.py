"""Collection-level sandbox operations against the Manager API."""

from __future__ import annotations

import re
import time
from collections.abc import Mapping, Sequence
from datetime import datetime, timezone
from typing import TYPE_CHECKING, Any, Literal

from ..api.client._transport import (
    AsyncTransport,
    SyncTransport,
    resolve_idempotency_key,
)
from ..connection_config import ConnectionConfig
from ..errors import ProtocolError
from ..models import (
    Page,
    SandboxConnection,
    SandboxInfo,
    SandboxLifecycle,
    SandboxMetrics,
    SandboxState,
    normalize_on_timeout,
)

if TYPE_CHECKING:
    from ..sandbox_async.main import AsyncSandbox
    from ..sandbox_sync.main import Sandbox
    from ..volumes import Volume

_TOKEN_REFRESH_WINDOW_SECONDS = 300
_CONNECT_TOKEN_REFRESHED_HEADER = "X-Devbox-Connect-Token-Refreshed"
_CONNECT_TOKEN_EXPIRATION_HEADER = "X-Devbox-Connect-Token-Expiration"


class Sandboxes:
    """Sandbox lifecycle operations bound to a reusable client."""

    def __init__(
        self,
        transport: SyncTransport,
        request_timeout: float = 30.0,
        *,
        gateway_url: str | None = None,
        owns_control: bool = False,
    ) -> None:
        self._transport = transport
        self._request_timeout = request_timeout
        self._gateway_url = gateway_url
        self._owns_control = owns_control

    def create(
        self,
        template: str = "default",
        *,
        timeout: int = 300,
        envs: Mapping[str, str] | None = None,
        metadata: Mapping[str, str] | None = None,
        build_id: str | None = None,
        lifecycle: SandboxLifecycle | None = None,
        network: Mapping[str, bool] | None = None,
        volume_mounts: Mapping[str, "Volume | str"] | None = None,
        idempotency_key: str | None = None,
    ) -> Sandbox:
        """Create a sandbox from a template; the handle carries fresh envd credentials.

        ``idempotency_key`` is sent as the ``Idempotency-Key`` header and reused
        by response retries: the server replays the original create within 24h
        for the same key and parameters instead of building a second sandbox.
        Keys must be 1-255 lowercase ASCII letters, digits or hyphens.
        """
        key = resolve_idempotency_key(idempotency_key)
        payload = self._transport.request(
            "POST",
            "/sandboxes",
            json_body=_create_body(
                template,
                timeout,
                envs,
                metadata,
                build_id,
                lifecycle,
                network,
                volume_mounts,
            ),
            headers=None if key is None else {"Idempotency-Key": key},
        )
        info, connection = _sandbox_payload(payload)
        from devbox.sandbox_sync.main import Sandbox

        return Sandbox(
            self._transport,
            info,
            connection,
            request_timeout=self._request_timeout,
            gateway_url=self._gateway_url,
            owns_control=self._owns_control,
            owns_sandbox=True,
        )

    def connect(
        self,
        sandbox_id: str,
        *,
        timeout: int = 300,
        on_resume: Literal["restore", "reboot"] | None = None,
    ) -> Sandbox:
        """Fetch Gateway credentials, resuming a paused sandbox when needed.
        ``on_resume='reboot'`` cold-boots from the filesystem snapshot."""
        payload = self._transport.request(
            "POST",
            f"/sandboxes/{_id(sandbox_id)}/connect",
            json_body=_connect_body(timeout, on_resume),
        )
        info, connection = _sandbox_payload(payload)
        from devbox.sandbox_sync.main import Sandbox

        return Sandbox(
            self._transport,
            info,
            connection,
            request_timeout=self._request_timeout,
            gateway_url=self._gateway_url,
            owns_control=self._owns_control,
            owns_sandbox=False,
        )

    def get(self, sandbox_id: str) -> SandboxInfo:
        """Return full details for a sandbox."""
        return SandboxInfo.from_wire(
            _mapping(self._transport.request("GET", f"/sandboxes/{_id(sandbox_id)}"))
        )

    def list(
        self,
        *,
        template: str | None = None,
        metadata: str | None = None,
        states: Sequence[SandboxState | str] = (),
        limit: int | None = None,
        next_token: str | None = None,
        started_after: str | None = None,
        order: Literal["asc", "desc"] | None = None,
    ) -> Page[SandboxInfo]:
        """Return a filtered, paginated list of sandboxes."""
        payload, headers = self._transport.request_with_headers(
            "GET",
            "/sandboxes",
            params=_list_params(
                metadata, states, limit, next_token, template, started_after, order
            ),
        )
        return _sandbox_page(payload, headers.get("X-Next-Token"), headers.get("X-Total-Running"))


class AsyncSandboxes:
    """Asynchronous sandbox lifecycle operations bound to a reusable client."""

    def __init__(
        self,
        transport: AsyncTransport,
        request_timeout: float = 30.0,
        *,
        gateway_url: str | None = None,
        owns_control: bool = False,
    ) -> None:
        self._transport = transport
        self._request_timeout = request_timeout
        self._gateway_url = gateway_url
        self._owns_control = owns_control

    async def create(
        self,
        template: str = "default",
        *,
        timeout: int = 300,
        envs: Mapping[str, str] | None = None,
        metadata: Mapping[str, str] | None = None,
        build_id: str | None = None,
        lifecycle: SandboxLifecycle | None = None,
        network: Mapping[str, bool] | None = None,
        volume_mounts: Mapping[str, "Volume | str"] | None = None,
        idempotency_key: str | None = None,
    ) -> AsyncSandbox:
        """Create a sandbox from a template; the handle carries fresh envd credentials.

        See the sync :meth:`Sandboxes.create` for the idempotency_key semantics.
        """
        key = resolve_idempotency_key(idempotency_key)
        payload = await self._transport.request(
            "POST",
            "/sandboxes",
            json_body=_create_body(
                template,
                timeout,
                envs,
                metadata,
                build_id,
                lifecycle,
                network,
                volume_mounts,
            ),
            headers=None if key is None else {"Idempotency-Key": key},
        )
        info, connection = _sandbox_payload(payload)
        from devbox.sandbox_async.main import AsyncSandbox

        return AsyncSandbox(
            self._transport,
            info,
            connection,
            request_timeout=self._request_timeout,
            gateway_url=self._gateway_url,
            owns_control=self._owns_control,
            owns_sandbox=True,
        )

    async def connect(
        self,
        sandbox_id: str,
        *,
        timeout: int = 300,
        on_resume: Literal["restore", "reboot"] | None = None,
    ) -> AsyncSandbox:
        """Fetch Gateway credentials, resuming a paused sandbox when needed.
        ``on_resume='reboot'`` cold-boots from the filesystem snapshot."""
        payload = await self._transport.request(
            "POST",
            f"/sandboxes/{_id(sandbox_id)}/connect",
            json_body=_connect_body(timeout, on_resume),
        )
        info, connection = _sandbox_payload(payload)
        from devbox.sandbox_async.main import AsyncSandbox

        return AsyncSandbox(
            self._transport,
            info,
            connection,
            request_timeout=self._request_timeout,
            gateway_url=self._gateway_url,
            owns_control=self._owns_control,
            owns_sandbox=False,
        )

    async def get(self, sandbox_id: str) -> SandboxInfo:
        """Return full details for a sandbox."""
        return SandboxInfo.from_wire(
            _mapping(await self._transport.request("GET", f"/sandboxes/{_id(sandbox_id)}"))
        )

    async def list(
        self,
        *,
        template: str | None = None,
        metadata: str | None = None,
        states: Sequence[SandboxState | str] = (),
        limit: int | None = None,
        next_token: str | None = None,
        started_after: str | None = None,
        order: Literal["asc", "desc"] | None = None,
    ) -> Page[SandboxInfo]:
        """Return a filtered, paginated list of sandboxes."""
        payload, headers = await self._transport.request_with_headers(
            "GET",
            "/sandboxes",
            params=_list_params(
                metadata, states, limit, next_token, template, started_after, order
            ),
        )
        return _sandbox_page(payload, headers.get("X-Next-Token"), headers.get("X-Total-Running"))


def _sync_control(
    api_key: str | None,
    api_url: str | None,
    gateway_url: str | None,
    request_timeout: float | None,
    headers: Mapping[str, str] | None,
    connect_timeout: float | None,
) -> tuple[ConnectionConfig, SyncTransport]:
    config = ConnectionConfig.resolve(
        api_key=api_key,
        api_url=api_url,
        gateway_url=gateway_url,
        request_timeout=request_timeout,
        headers=headers,
    )
    return config, SyncTransport(
        config.api_url,
        headers={**config.headers, "X-API-Key": config.api_key},
        timeout=config.control_timeout,
        connect_timeout=connect_timeout,
    )


def _async_control(
    api_key: str | None,
    api_url: str | None,
    gateway_url: str | None,
    request_timeout: float | None,
    headers: Mapping[str, str] | None,
    connect_timeout: float | None,
) -> tuple[ConnectionConfig, AsyncTransport]:
    config = ConnectionConfig.resolve(
        api_key=api_key,
        api_url=api_url,
        gateway_url=gateway_url,
        request_timeout=request_timeout,
        headers=headers,
    )
    return config, AsyncTransport(
        config.api_url,
        headers={**config.headers, "X-API-Key": config.api_key},
        timeout=config.control_timeout,
        connect_timeout=connect_timeout,
    )


def _create_body(
    template: str,
    timeout: int,
    envs: Mapping[str, str] | None,
    metadata: Mapping[str, str] | None,
    build_id: str | None,
    lifecycle: SandboxLifecycle | None,
    network: Mapping[str, bool] | None = None,
    volume_mounts: Mapping[str, "Volume | str"] | None = None,
) -> dict[str, object]:
    if not template.strip():
        raise ValueError("template must not be blank")
    body: dict[str, object] = {
        "templateID": template,
        "timeout": _checked_timeout(timeout),
        "metadata": dict(metadata or {}),
        "envVars": dict(envs or {}),
    }
    if build_id:
        body["buildID"] = build_id
    if lifecycle is not None:
        action, memory = normalize_on_timeout(lifecycle.on_timeout)
        if lifecycle.auto_resume and action != "pause":
            raise ValueError("lifecycle.auto_resume requires on_timeout='pause'")
        if memory is False and lifecycle.auto_resume:
            raise ValueError(
                "lifecycle.auto_resume cannot be combined with mode='filesystem': "
                "a filesystem-only snapshot must be resumed explicitly via connect()"
            )
        body["autoPause"] = action == "pause"
        if memory is not None:
            body["autoPauseMemory"] = memory
        body["autoResume"] = {"enabled": lifecycle.auto_resume}
        body["lifecycle"] = {
            "onTimeout": action,
            "autoResume": lifecycle.auto_resume,
        }
    if network is not None:
        if not isinstance(network, Mapping) or set(network) - {"allow_public_traffic"}:
            raise ValueError("network only supports allow_public_traffic")
        if "allow_public_traffic" in network and not isinstance(
            network["allow_public_traffic"], bool
        ):
            raise ValueError("network.allow_public_traffic must be a boolean")
        body["network"] = (
            {"allowPublicTraffic": network["allow_public_traffic"]}
            if "allow_public_traffic" in network
            else {}
        )
    mounts = _volume_mounts_body(volume_mounts)
    if mounts:
        body["volumeMounts"] = mounts
    return body


def _volume_mounts_body(
    volume_mounts: Mapping[str, object] | None,
) -> list[dict[str, str]]:
    """Serializes ``volume_mounts`` (path -> volume name or named object).

    ``path`` is the caller's mount path, sent verbatim; the backend ignores
    it and mounts each volume at ``/mnt/volumes/<name>`` inside the guest.
    """
    if volume_mounts is None:
        return []
    mounts: list[dict[str, str]] = []
    for path, value in volume_mounts.items():
        name = value if isinstance(value, str) else getattr(value, "name", None)
        if not isinstance(name, str) or not name.strip():
            raise ValueError(
                "volume_mounts values must be a volume name or an object with a .name"
            )
        mounts.append({"name": name, "path": str(path)})
    return mounts


def _pause_body(mode: str | None) -> dict[str, bool] | None:
    """Wire body for /pause, aligned with e2b: ``mode`` 'full' (default) omits
    the body for a full memory snapshot; 'filesystem' sends ``memory: false``."""
    if mode not in (None, "full", "filesystem"):
        raise ValueError("mode must be 'full' or 'filesystem'")
    return {"memory": False} if mode == "filesystem" else None


def _connect_body(timeout: int, on_resume: str | None) -> dict[str, object]:
    """Wire body for /connect and /resume, aligned with e2b: ``on_resume``
    'restore' (default) omits ``memory`` so the memory snapshot is restored;
    'reboot' sends ``memory: false`` for a cold boot from the filesystem."""
    if on_resume not in (None, "restore", "reboot"):
        raise ValueError("on_resume must be 'restore' or 'reboot'")
    body: dict[str, object] = {"timeout": _checked_timeout(timeout)}
    if on_resume == "reboot":
        body["memory"] = False
    return body


def _sandbox_payload(value: object) -> tuple[SandboxInfo, SandboxConnection]:
    payload = _mapping(value)
    info = SandboxInfo.from_wire(payload)
    return info, SandboxConnection.from_wire(payload, info.sandbox_id)


def _sandbox_page(value: object, next_token: str | None, total: str | None) -> Page[SandboxInfo]:
    return Page(
        tuple(SandboxInfo.from_wire(item) for item in _items(value)),
        next_token or None,
        _response_integer(total, "X-Total-Running") if total else None,
    )


def _list_params(
    metadata: str | None,
    states: Sequence[SandboxState | str],
    limit: int | None,
    next_token: str | None,
    template: str | None = None,
    started_after: str | None = None,
    order: Literal["asc", "desc"] | None = None,
) -> dict[str, str | int]:
    params: dict[str, str | int] = {}
    if template:
        params["template"] = template
    if metadata:
        params["metadata"] = metadata
    if states:
        params["state"] = ",".join(
            item.value if isinstance(item, SandboxState) else item for item in states
        )
    if limit is not None:
        if isinstance(limit, bool) or not isinstance(limit, int) or not 0 <= limit <= 1000:
            raise ValueError("limit must be an integer between 0 and 1000 (0 means no limit)")
        params["limit"] = limit
    if next_token:
        params["nextToken"] = next_token
    if started_after:
        params["startedAfter"] = started_after
    if order is not None:
        if order not in ("asc", "desc"):
            raise ValueError("order must be asc or desc")
        params["order"] = order
    return params


def _items(value: object) -> tuple[Mapping[str, Any], ...]:
    if not isinstance(value, list | tuple):
        raise ProtocolError("DevBox returned an invalid list response")
    return tuple(_mapping(item) for item in value)


def _mapping(value: object) -> Mapping[str, Any]:
    if not isinstance(value, Mapping):
        raise ProtocolError("DevBox returned an invalid object response")
    return value


def _metrics_params(
    start: int | datetime | None,
    end: int | datetime | None,
) -> dict[str, int]:
    """Query bounds for ``GET /sandboxes/{id}/metrics`` in Unix seconds."""
    params: dict[str, int] = {}
    if start is not None:
        params["start"] = _metrics_timestamp(start, "start")
    if end is not None:
        params["end"] = _metrics_timestamp(end, "end")
    return params


def _metrics_timestamp(value: int | datetime, name: str) -> int:
    """Normalizes a metrics bound: ``int`` is Unix seconds as-is; a naive
    ``datetime`` is read as UTC; an aware ``datetime`` converts to Unix seconds."""
    if isinstance(value, bool):
        raise ValueError(f"Invalid {name}: expected Unix seconds or datetime, got bool.")
    if isinstance(value, int):
        return value
    if isinstance(value, datetime):
        aware = value if value.tzinfo else value.replace(tzinfo=timezone.utc)
        return int(aware.timestamp())
    raise ValueError(
        f"Invalid {name}: expected Unix seconds or datetime, got {type(value).__name__}."
    )


def _metrics_points(value: object) -> tuple[SandboxMetrics, ...]:
    """Parses the metrics series, sorted ascending by sample time; a missing
    body yields an empty series."""
    if value is None:
        return ()
    points = [SandboxMetrics.from_wire(item) for item in _items(value)]
    return tuple(sorted(points, key=lambda point: point.timestamp_unix))


def _checked_timeout(timeout: int) -> int:
    if isinstance(timeout, bool) or not isinstance(timeout, int) or not 10 <= timeout <= 86400:
        raise ValueError("timeout must be an integer between 10 and 86400 seconds")
    return timeout


def _response_integer(value: str, field: str) -> int:
    try:
        return int(value)
    except ValueError as error:
        raise ProtocolError(f"DevBox response header is not an integer: {field}") from error


def _id(value: str) -> str:
    # Sandbox IDs are 1-128 chars of [A-Za-z0-9_-]; the whitelist keeps "." and
    # ".." out of request paths, where URL normalization would rewrite the endpoint.
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", value):
        raise ValueError("identifier must be 1-128 characters of [A-Za-z0-9_-]")
    return value


def _gateway_headers(connection: SandboxConnection) -> dict[str, str]:
    if not re.fullmatch(r"[A-Za-z0-9._-]+", connection.connect_token):
        raise ProtocolError("sandbox response does not provide a valid connectToken")
    headers = {
        "Cookie": f"relay_token={connection.connect_token}",
        "E2B-Sandbox-Id": connection.sandbox_id,
        "E2B-Sandbox-Port": "49983",
    }
    if connection.envd_access_token:
        if not re.fullmatch(r"[A-Za-z0-9._-]+", connection.envd_access_token):
            raise ProtocolError("sandbox response does not provide a valid envdAccessToken")
        headers["X-Access-Token"] = connection.envd_access_token
    return headers


def _token_needs_refresh(connection: SandboxConnection) -> bool:
    return (
        connection.token_expiration is not None
        and connection.token_expiration <= int(time.time()) + _TOKEN_REFRESH_WINDOW_SECONDS
    )


def _gateway_url(connection: SandboxConnection, configured_url: str | None = None) -> str:
    if configured_url:
        if "{tunnel_id}" in configured_url and not connection.tunnel_id:
            raise ProtocolError("sandbox response does not provide a tunnel ID")
        return configured_url.replace("{tunnel_id}", connection.tunnel_id).replace(
            "{port}", "49983"
        )
    url = connection.domain
    if not url:
        raise ProtocolError("sandbox response does not provide an EnvD endpoint")
    if url.removeprefix("https://").endswith(".sandbox.devbox.local"):
        raise ProtocolError("Manager returned a placeholder EnvD endpoint")
    return url
