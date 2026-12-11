"""Volume operations against the DevBox Manager API.

The backend (v1) supports create/get/list of named persistent volumes;
there is no delete. A sandbox references volumes at create time via
``volumeMounts``; the guest always mounts them under ``/mnt/volumes/<name>``
regardless of the caller-supplied path.
"""

from __future__ import annotations

import re
from collections.abc import Mapping

from .api.client._transport import AsyncTransport, SyncTransport
from .errors import NotFoundError, ProtocolError, VolumeNotFoundError
from .models import VolumeInfo

_VOLUME_NAME_PATTERN = re.compile(r"[a-zA-Z0-9_-]+")


class Volumes:
    """Volume lifecycle operations bound to a reusable client."""

    def __init__(self, transport: SyncTransport) -> None:
        self._transport = transport

    def create(self, name: str) -> VolumeInfo:
        """Create a named volume; a duplicate name is rejected with 400."""
        return VolumeInfo.from_wire(
            _mapping(self._transport.request("POST", "/volumes", json_body={"name": _name(name)}))
        )

    def get(self, volume_id: str) -> VolumeInfo:
        """Return the details of one volume; 404 when it does not exist.

        Raises :class:`VolumeNotFoundError` (a :class:`NotFoundError`
        subclass) when the volume does not exist; :meth:`Volume.get_info`
        is the e2b-style classmethod that forwards here.
        """
        try:
            payload = self._transport.request("GET", f"/volumes/{_id(volume_id)}")
        except NotFoundError as error:
            raise _volume_not_found(error) from error
        return VolumeInfo.from_wire(_mapping(payload))

    def list(self) -> list[VolumeInfo]:
        """List all volumes visible to this API key."""
        return _parse_volumes(self._transport.request("GET", "/volumes"))


class AsyncVolumes:
    """Asynchronous counterpart of :class:`Volumes`."""

    def __init__(self, transport: AsyncTransport) -> None:
        self._transport = transport

    async def create(self, name: str) -> VolumeInfo:
        """Create a named volume; a duplicate name is rejected with 400."""
        return VolumeInfo.from_wire(
            _mapping(
                await self._transport.request(
                    "POST", "/volumes", json_body={"name": _name(name)}
                )
            )
        )

    async def get(self, volume_id: str) -> VolumeInfo:
        """Return the details of one volume; 404 when it does not exist."""
        try:
            payload = await self._transport.request("GET", f"/volumes/{_id(volume_id)}")
        except NotFoundError as error:
            raise _volume_not_found(error) from error
        return VolumeInfo.from_wire(_mapping(payload))

    async def list(self) -> list[VolumeInfo]:
        """List all volumes visible to this API key."""
        return _parse_volumes(await self._transport.request("GET", "/volumes"))


class Volume:
    """Lightweight e2b-style volume handle for ``Sandbox.create`` mounts.

    e2b's ``Volume`` carries access tokens and content endpoints; ours has
    neither, so the handle is just a name (plus the server-assigned
    ``volume_id`` when returned by :meth:`create`). Pass instances (or plain
    names) as the values of ``volume_mounts``.
    """

    def __init__(self, name: str, volume_id: str | None = None) -> None:
        self.name = _name(name)
        self.volume_id = volume_id

    def __repr__(self) -> str:
        return f"Volume(name={self.name!r}, volume_id={self.volume_id!r})"

    @classmethod
    def create(cls, name: str, *, volumes: Volumes | None = None) -> Volume:
        """Create a volume; forwards to :class:`Volumes` (default client)."""
        resource = volumes if volumes is not None else _default_volumes()
        info = resource.create(name)
        return cls(info.name, info.volume_id)

    @classmethod
    def list(cls, *, volumes: Volumes | None = None) -> list[VolumeInfo]:
        """List all volumes, as :class:`VolumeInfo` (e2b semantics)."""
        resource = volumes if volumes is not None else _default_volumes()
        return resource.list()

    @classmethod
    def get_info(cls, volume_id: str, *, volumes: Volumes | None = None) -> VolumeInfo:
        """Fetch one volume's details by ID (e2b naming).

        Forwards to :meth:`Volumes.get`, the resource-layer counterpart.
        """
        resource = volumes if volumes is not None else _default_volumes()
        return resource.get(volume_id)


class AsyncVolume:
    """Async e2b-style volume handle; counterpart of :class:`Volume`.

    Methods forward to :class:`AsyncVolumes` (the default client's
    ``AsyncDevBox().volumes`` resource); only :meth:`create` returns a
    handle, matching the sync :class:`Volume`.
    """

    def __init__(self, name: str, volume_id: str | None = None) -> None:
        self.name = _name(name)
        self.volume_id = volume_id

    def __repr__(self) -> str:
        return f"AsyncVolume(name={self.name!r}, volume_id={self.volume_id!r})"

    @classmethod
    async def create(cls, name: str, *, volumes: AsyncVolumes | None = None) -> AsyncVolume:
        """Create a volume; forwards to :class:`AsyncVolumes` (default client)."""
        resource = volumes if volumes is not None else _default_async_volumes()
        info = await resource.create(name)
        return cls(info.name, info.volume_id)

    @classmethod
    async def list(cls, *, volumes: AsyncVolumes | None = None) -> list[VolumeInfo]:
        """List all volumes, as :class:`VolumeInfo` (e2b semantics)."""
        resource = volumes if volumes is not None else _default_async_volumes()
        return await resource.list()

    @classmethod
    async def get_info(
        cls, volume_id: str, *, volumes: AsyncVolumes | None = None
    ) -> VolumeInfo:
        """Fetch one volume's details by ID; forwards to :meth:`AsyncVolumes.get`."""
        resource = volumes if volumes is not None else _default_async_volumes()
        return await resource.get(volume_id)


def _default_volumes() -> Volumes:
    # Imported lazily: devbox.client imports this module.
    from .client import DevBox

    return DevBox().volumes


def _default_async_volumes() -> AsyncVolumes:
    # Imported lazily: devbox.client imports this module.
    from .client import AsyncDevBox

    return AsyncDevBox().volumes


def _volume_not_found(error: NotFoundError) -> VolumeNotFoundError:
    """Rewrites a transport 404 as a volume-specific error, keeping its fields."""
    return VolumeNotFoundError(
        error.message,
        code=error.code,
        status_code=error.status_code,
        target=error.target,
        details=error.details,
        request_id=error.request_id,
        retry_after=error.retry_after,
    )


def _name(name: str) -> str:
    if not isinstance(name, str) or not _VOLUME_NAME_PATTERN.fullmatch(name):
        raise ValueError("volume name must be non-empty [A-Za-z0-9_-]")
    return name


def _id(value: str) -> str:
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,128}", value or ""):
        raise ValueError("identifier must be 1-128 characters of [A-Za-z0-9_-]")
    return value


def _parse_volumes(value: object) -> list[VolumeInfo]:
    if not isinstance(value, list) or not all(isinstance(item, Mapping) for item in value):
        raise ProtocolError("DevBox returned an invalid volume list")
    return [VolumeInfo.from_wire(item) for item in value]


def _mapping(value: object) -> Mapping[str, object]:
    if not isinstance(value, Mapping):
        raise ProtocolError("DevBox returned an invalid object response")
    return value
