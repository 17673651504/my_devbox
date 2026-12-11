"""Client entry points for the DevBox Python SDK.

``api_key`` falls back to ``DEVBOX_API_KEY`` / ``E2B_API_KEY``.
"""

from __future__ import annotations

from collections.abc import Mapping
from types import TracebackType

import httpx

from .api.client._transport import AsyncTransport, SyncTransport
from .connection_config import ConnectionConfig
from .sandbox import AsyncSandboxes, Sandboxes
from .templates import AsyncTemplates, Templates
from .volumes import AsyncVolumes, Volumes


class DevBox:
    """Reusable client for listing or operating multiple sandboxes; prefer ``Sandbox.create()``."""

    def __init__(
        self,
        *,
        api_key: str | None = None,
        api_url: str | None = None,
        gateway_url: str | None = None,
        request_timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
        http_transport: httpx.BaseTransport | None = None,
        connect_timeout: float | None = None,
    ) -> None:
        config = ConnectionConfig.resolve(
            api_key=api_key,
            api_url=api_url,
            gateway_url=gateway_url,
            request_timeout=request_timeout,
            headers=headers,
        )
        request_headers = {**config.headers, "X-API-Key": config.api_key}
        self._transport = SyncTransport(
            config.api_url,
            headers=request_headers,
            timeout=config.control_timeout,
            transport=http_transport,
            connect_timeout=connect_timeout,
        )
        self.sandboxes = Sandboxes(
            self._transport,
            config.request_timeout,
            gateway_url=config.gateway_url,
        )
        self.templates = Templates(self._transport)
        self.volumes = Volumes(self._transport)

    def __enter__(self) -> DevBox:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_value: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        self.close()

    def close(self) -> None:
        """Closes the shared control-plane transport and idle connections."""
        self._transport.close()


class AsyncDevBox:
    """Asynchronous counterpart of :class:`DevBox`; prefer ``await AsyncSandbox.create()``."""

    def __init__(
        self,
        *,
        api_key: str | None = None,
        api_url: str | None = None,
        gateway_url: str | None = None,
        request_timeout: float | None = None,
        headers: Mapping[str, str] | None = None,
        http_transport: httpx.AsyncBaseTransport | None = None,
        connect_timeout: float | None = None,
    ) -> None:
        config = ConnectionConfig.resolve(
            api_key=api_key,
            api_url=api_url,
            gateway_url=gateway_url,
            request_timeout=request_timeout,
            headers=headers,
        )
        request_headers = {**config.headers, "X-API-Key": config.api_key}
        self._transport = AsyncTransport(
            config.api_url,
            headers=request_headers,
            timeout=config.control_timeout,
            transport=http_transport,
            connect_timeout=connect_timeout,
        )
        self.sandboxes = AsyncSandboxes(
            self._transport,
            config.request_timeout,
            gateway_url=config.gateway_url,
        )
        self.templates = AsyncTemplates(self._transport)
        self.volumes = AsyncVolumes(self._transport)

    async def __aenter__(self) -> AsyncDevBox:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_value: BaseException | None,
        traceback: TracebackType | None,
    ) -> None:
        await self.close()

    async def close(self) -> None:
        """Closes the shared control-plane transport and idle connections."""
        await self._transport.close()
