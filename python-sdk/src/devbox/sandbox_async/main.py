"""The asynchronous :class:`AsyncSandbox` handle."""

from __future__ import annotations

import asyncio
from collections.abc import Mapping
from dataclasses import replace
from datetime import datetime
from types import TracebackType
from typing import TYPE_CHECKING, Literal

import httpx

from ..api.client._transport import AsyncTransport
from ..connection_config import gateway_verify_tls
from ..errors import ConflictError, NotFoundError, ProtocolError
from ..models import SandboxConnection, SandboxInfo, SandboxLifecycle, SandboxMetrics, SandboxState
from ..sandbox.commands.main import AsyncCommands
from ..sandbox.commands.pty import AsyncPty
from ..sandbox.filesystem.main import AsyncFilesystem
from ..sandbox.git import AsyncGit
from ..sandbox.sandbox_api import (
    _CONNECT_TOKEN_EXPIRATION_HEADER,
    _CONNECT_TOKEN_REFRESHED_HEADER,
    AsyncSandboxes,
    _async_control,
    _checked_timeout,
    _connect_body,
    _gateway_headers,
    _gateway_url,
    _id,
    _mapping,
    _metrics_params,
    _metrics_points,
    _pause_body,
    _sandbox_payload,
    _token_needs_refresh,
)

if TYPE_CHECKING:
    from ..volumes import Volume


class AsyncSandbox:
    """Asynchronous counterpart of :class:`Sandbox` with automatic cleanup."""

    commands: AsyncCommands
    files: AsyncFilesystem
    pty: AsyncPty
    git: AsyncGit

    def __init__(
        self,
        control: AsyncTransport,
        info: SandboxInfo,
        connection: SandboxConnection,
        *,
        owns_control: bool = False,
        owns_sandbox: bool = True,
        request_timeout: float = 30.0,
        gateway_url: str | None = None,
    ) -> None:
        self._control = control
        self._info = info
        self._connection = connection
        self._owns_control = owns_control
        # Only create() handles own the sandbox; connect() handles attach to a
        # caller-owned sandbox and must not kill it on context-manager exit.
        self._owns_sandbox = owns_sandbox
        self._killed = False
        self._request_timeout = request_timeout
        self._gateway_url_override = gateway_url
        self._gateway: AsyncTransport | None = None
        self._connect_refresh_lock = asyncio.Lock()
        self.commands = AsyncCommands(self._gateway_transport)
        self.files = AsyncFilesystem(self._gateway_transport)
        self.pty = AsyncPty(self.commands, self._gateway_transport)
        self.git = AsyncGit(self.commands)

    async def __aenter__(self) -> AsyncSandbox:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_value: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        # Cleanup failures always propagate: Python chains them to the in-flight
        # body exception (__context__), so a failed kill cannot pass silently.
        if self._owns_sandbox:
            await self.kill()
        await self.close()

    @property
    def sandbox_id(self) -> str:
        return self._info.sandbox_id

    @property
    def info(self) -> SandboxInfo:
        """Cached sandbox info (refreshed by :meth:`get_info`)."""
        return self._info

    @property
    def envd_url(self) -> str:
        return _gateway_url(self._connection, self._gateway_url_override)

    @classmethod
    async def create(
        cls,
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
        api_key: str | None = None,
        api_url: str | None = None,
        gateway_url: str | None = None,
        request_timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
        connect_timeout: float | None = None,
    ) -> AsyncSandbox:
        """Create a sandbox and connect its runtime APIs."""
        config, transport = _async_control(
            api_key,
            api_url,
            gateway_url,
            request_timeout,
            headers,
            connect_timeout,
        )
        try:
            sandbox = await AsyncSandboxes(
                transport,
                config.request_timeout,
                gateway_url=config.gateway_url,
                owns_control=True,
            ).create(
                template,
                timeout=timeout,
                envs=envs,
                metadata=metadata,
                build_id=build_id,
                lifecycle=lifecycle,
                network=network,
                volume_mounts=volume_mounts,
                idempotency_key=idempotency_key,
            )
        except BaseException:
            await transport.close()
            raise
        return sandbox

    @classmethod
    async def connect(
        cls,
        sandbox_id: str,
        *,
        timeout: int = 300,
        on_resume: Literal["restore", "reboot"] | None = None,
        api_key: str | None = None,
        api_url: str | None = None,
        gateway_url: str | None = None,
        request_timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
        connect_timeout: float | None = None,
    ) -> AsyncSandbox:
        """Fetch Gateway credentials; this does not itself open a data connection.
        ``on_resume='reboot'`` cold-boots from the filesystem snapshot."""
        config, transport = _async_control(
            api_key,
            api_url,
            gateway_url,
            request_timeout,
            headers,
            connect_timeout,
        )
        try:
            sandbox = await AsyncSandboxes(
                transport,
                config.request_timeout,
                gateway_url=config.gateway_url,
                owns_control=True,
            ).connect(sandbox_id, timeout=timeout, on_resume=on_resume)
        except BaseException:
            await transport.close()
            raise
        return sandbox

    async def get_info(self) -> SandboxInfo:
        """Fetch the latest sandbox state from the Manager."""
        self._info = SandboxInfo.from_wire(
            _mapping(await self._control.request("GET", f"/sandboxes/{_id(self.sandbox_id)}"))
        )
        return self._info

    async def is_running(self) -> bool:
        """Return whether the Manager reports the sandbox as running."""
        try:
            return (await self.get_info()).state is SandboxState.RUNNING
        except NotFoundError:
            self._info = replace(self._info, state=SandboxState.STOPPED)
            return False

    async def get_metrics(
        self,
        *,
        start: int | datetime | None = None,
        end: int | datetime | None = None,
    ) -> tuple[SandboxMetrics, ...]:
        """Fetch the sandbox's archived resource metrics from the Manager.

        ``start``/``end`` are optional Unix seconds or datetimes (naive ones are
        UTC); the Manager downsamples by range. Returns the series sorted
        ascending by sample time; an empty tuple when there are no samples.
        """
        payload = await self._control.request(
            "GET",
            f"/sandboxes/{_id(self.sandbox_id)}/metrics",
            params=_metrics_params(start, end),
        )
        return _metrics_points(payload)

    async def set_timeout(self, timeout: int) -> None:
        """Set the sandbox time-to-live in seconds from now."""
        await self._control.request(
            "POST",
            f"/sandboxes/{_id(self.sandbox_id)}/timeout",
            json_body={"timeout": _checked_timeout(timeout)},
        )

    async def refresh(self, duration: int = 300) -> None:
        """Extend expiration to at least now plus duration; never shorten it."""
        await self._control.request(
            "POST",
            f"/sandboxes/{_id(self.sandbox_id)}/refreshes",
            json_body={"duration": _checked_timeout(duration)},
        )

    async def pause(self, *, mode: Literal["full", "filesystem"] | None = None) -> None:
        """Save memory and disk; context manager exit still deletes the sandbox.
        ``mode='filesystem'`` persists only the filesystem (``memory: false``);
        resuming it cold-boots and loses running processes.
        """
        await self._control.request(
            "POST", f"/sandboxes/{_id(self.sandbox_id)}/pause", json_body=_pause_body(mode)
        )
        self._info = replace(self._info, state=SandboxState.PAUSED)
        await self._close_gateway()

    async def resume(
        self,
        *,
        timeout: int = 300,
        on_resume: Literal["restore", "reboot"] | None = None,
    ) -> AsyncSandbox:
        """Resume a paused sandbox and replace this handle's previous connect token.
        ``on_resume='reboot'`` cold-boots from the filesystem snapshot."""
        payload = await self._control.request(
            "POST",
            f"/sandboxes/{_id(self.sandbox_id)}/resume",
            json_body=_connect_body(timeout, on_resume),
        )
        info, connection = _sandbox_payload(payload)
        await self._close_gateway()
        self._info, self._connection = info, connection
        return self

    async def kill(self) -> bool:
        """Delete the sandbox, returning whether it still existed. A repeated
        kill on this handle returns False without another request."""
        if self._killed:
            return False
        try:
            await self._control.request("DELETE", f"/sandboxes/{_id(self.sandbox_id)}")
        except (NotFoundError, ConflictError) as error:
            if isinstance(error, ConflictError) and error.code != "already_killed":
                raise
            self._killed = True
            self._info = replace(self._info, state=SandboxState.STOPPED)
            return False
        finally:
            await self._close_gateway()
        self._killed = True
        self._info = replace(self._info, state=SandboxState.STOPPED)
        return True

    async def close(self) -> None:
        """Close local connections without deleting the remote sandbox."""
        await self._close_gateway()
        if self._owns_control:
            await self._control.close()

    async def _gateway_transport(self) -> AsyncTransport:
        if self._info.state is SandboxState.PAUSED and not (
            self._info.lifecycle and self._info.lifecycle.auto_resume
        ):
            raise ConflictError("sandbox is paused; call resume() or AsyncSandbox.connect() first")
        await self._refresh_connection_if_needed()
        if self._gateway is None:
            self._gateway = AsyncTransport(
                _gateway_url(self._connection, self._gateway_url_override),
                headers=_gateway_headers(self._connection),
                timeout=self._request_timeout,
                verify=gateway_verify_tls(),
                response_hook=self._handle_refreshed_connect_token,
                error_probe=self._error_probe,
            )
        return self._gateway

    async def _error_probe(self) -> bool | None:
        """Data-plane error classifier: probes envd ``/health`` through the
        live gateway transport. The probe bypasses the retry/classifier path,
        so it cannot recurse; only this data-plane transport gets one."""
        if self._gateway is None:
            return None
        return await self._gateway.check_sandbox_health()

    async def _refresh_connection_if_needed(self) -> None:
        if not _token_needs_refresh(self._connection):
            return
        # Single-flight: concurrent tasks share one /connect refresh instead
        # of stampeding the Manager; the lock re-checks the token after acquiring.
        async with self._connect_refresh_lock:
            if not _token_needs_refresh(self._connection):
                return
            old_url = _gateway_url(self._connection, self._gateway_url_override)
            payload = await self._control.request(
                "POST",
                f"/sandboxes/{_id(self.sandbox_id)}/connect",
                json_body={
                    "resume": bool(self._info.lifecycle and self._info.lifecycle.auto_resume),
                },
            )
            info, connection = _sandbox_payload(payload)
            self._info, self._connection = info, connection
            if self._gateway is not None:
                if old_url == _gateway_url(connection, self._gateway_url_override):
                    self._gateway.update_headers(_gateway_headers(connection))
                else:
                    await self._close_gateway()

    def _handle_refreshed_connect_token(self, response: httpx.Response) -> None:
        token = response.headers.get(_CONNECT_TOKEN_REFRESHED_HEADER)
        if not token:
            return
        expiration = response.headers.get(_CONNECT_TOKEN_EXPIRATION_HEADER)
        if expiration is None:
            raise ProtocolError("gateway refreshed token without an expiration")
        try:
            token_expiration = int(expiration)
        except ValueError as error:
            raise ProtocolError("gateway refreshed token expiration is not an integer") from error
        if token_expiration <= 0:
            raise ProtocolError("gateway refreshed token expiration must be positive")
        self._connection = replace(
            self._connection,
            connect_token=token,
            envd_access_token=(
                token
                if self._connection.envd_access_token == self._connection.connect_token
                else self._connection.envd_access_token
            ),
            token_expiration=token_expiration,
        )
        if self._gateway is not None:
            self._gateway.update_headers(_gateway_headers(self._connection))

    async def _close_gateway(self) -> None:
        if self._gateway is not None:
            await self._gateway.close()
            self._gateway = None
