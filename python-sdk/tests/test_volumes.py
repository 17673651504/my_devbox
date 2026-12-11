"""Volume resource and sandbox volume-mounts: request/response contract."""

from __future__ import annotations

import json
from typing import Any

import httpx
import pytest

from devbox import (
    AsyncDevBox,
    AsyncVolume,
    DevBox,
    Volume,
    VolumeError,
    VolumeInfo,
    VolumeNotFoundError,
)
from devbox.api.client._transport import AsyncTransport, SyncTransport
from devbox.errors import NotFoundError
from devbox.models import SandboxVolumeMount
from devbox.sandbox.sandbox_api import AsyncSandboxes, Sandboxes
from devbox.volumes import AsyncVolumes, Volumes

VOLUME = {"volumeID": "vol-1", "name": "data-vol"}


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
        "volumeMounts": [{"name": "data-vol", "path": "/mnt/volumes/data-vol"}],
    }


class TestVolumesResource:
    def test_create_sends_name_body(self) -> None:
        seen: dict[str, Any] = {}

        def handler(request: httpx.Request) -> httpx.Response:
            seen["method"] = request.method
            seen["path"] = request.url.path
            seen["body"] = json.loads(request.content)
            return httpx.Response(201, json=VOLUME)

        with DevBox(
            api_key="secret",
            api_url="https://api.test",
            http_transport=httpx.MockTransport(handler),
        ) as client:
            info = client.volumes.create("data-vol")
        assert seen == {
            "method": "POST",
            "path": "/volumes",
            "body": {"name": "data-vol"},
        }
        assert (info.volume_id, info.name) == ("vol-1", "data-vol")

    def test_get_fetches_by_id(self) -> None:
        def handler(request: httpx.Request) -> httpx.Response:
            assert request.method == "GET"
            assert request.url.path == "/volumes/vol-1"
            return httpx.Response(200, json=VOLUME)

        with DevBox(
            api_key="secret",
            api_url="https://api.test",
            http_transport=httpx.MockTransport(handler),
        ) as client:
            info = client.volumes.get("vol-1")
        assert info.name == "data-vol"

    def test_list_parses_entries(self) -> None:
        def handler(request: httpx.Request) -> httpx.Response:
            assert request.method == "GET"
            assert request.url.path == "/volumes"
            return httpx.Response(200, json=[VOLUME])

        with DevBox(
            api_key="secret",
            api_url="https://api.test",
            http_transport=httpx.MockTransport(handler),
        ) as client:
            volumes = client.volumes.list()
        assert [(v.volume_id, v.name) for v in volumes] == [("vol-1", "data-vol")]

    def test_rejects_invalid_names(self) -> None:
        with DevBox(
            api_key="secret",
            api_url="https://api.test",
            http_transport=httpx.MockTransport(lambda _: httpx.Response(201, json=VOLUME)),
        ) as client:
            with pytest.raises(ValueError):
                client.volumes.create("bad name!")

    @pytest.mark.asyncio
    async def test_async_create_get_list(self) -> None:
        calls: list[tuple[str, str]] = []

        async def handler(request: httpx.Request) -> httpx.Response:
            calls.append((request.method, request.url.path))
            if request.method == "POST":
                return httpx.Response(201, json=VOLUME)
            if request.url.path == "/volumes/vol-1":
                return httpx.Response(200, json=VOLUME)
            return httpx.Response(200, json=[VOLUME])

        async with AsyncDevBox(
            api_key="secret",
            api_url="https://api.test",
            http_transport=httpx.MockTransport(handler),
        ) as client:
            info = await client.volumes.create("data-vol")
            got = await client.volumes.get("vol-1")
            listed = await client.volumes.list()
        assert calls == [
            ("POST", "/volumes"),
            ("GET", "/volumes/vol-1"),
            ("GET", "/volumes"),
        ]
        assert info.name == got.name == listed[0].name == "data-vol"

    def test_volume_handle_classmethods_forward(self) -> None:
        def handler(request: httpx.Request) -> httpx.Response:
            assert request.method == "POST"
            return httpx.Response(201, json=VOLUME)

        transport = SyncTransport(
            "https://api.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(handler),
        )
        volume = Volume.create("data-vol", volumes=Volumes(transport))
        assert (volume.name, volume.volume_id) == ("data-vol", "vol-1")

    def test_volume_list_returns_volume_info(self) -> None:
        transport = SyncTransport(
            "https://api.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(lambda _: httpx.Response(200, json=[VOLUME])),
        )
        listed = Volume.list(volumes=Volumes(transport))
        assert listed == [VolumeInfo(volume_id="vol-1", name="data-vol")]

    def test_get_404_raises_volume_not_found(self) -> None:
        transport = SyncTransport(
            "https://api.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(
                lambda _: httpx.Response(404, json={"error": {"message": "no volume"}})
            ),
        )
        with pytest.raises(VolumeNotFoundError) as caught:
            Volumes(transport).get("vol-missing")
        assert caught.value.status_code == 404
        assert isinstance(caught.value, NotFoundError)
        assert isinstance(caught.value, VolumeError)
        assert caught.value.__cause__ is not None

    @pytest.mark.asyncio
    async def test_async_get_404_raises_volume_not_found(self) -> None:
        async def handler(request: httpx.Request) -> httpx.Response:
            return httpx.Response(404, json={"error": {"message": "no volume"}})

        transport = AsyncTransport(
            "https://api.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(handler),
        )
        async with transport:
            with pytest.raises(VolumeNotFoundError) as caught:
                await AsyncVolumes(transport).get("vol-missing")
        assert caught.value.status_code == 404
        assert caught.value.__cause__ is not None

    @pytest.mark.asyncio
    async def test_async_volume_classmethods_forward(self) -> None:
        calls: list[tuple[str, str]] = []

        async def handler(request: httpx.Request) -> httpx.Response:
            calls.append((request.method, request.url.path))
            if request.method == "POST":
                return httpx.Response(201, json=VOLUME)
            if request.url.path == "/volumes/vol-1":
                return httpx.Response(200, json=VOLUME)
            return httpx.Response(200, json=[VOLUME])

        transport = AsyncTransport(
            "https://api.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(handler),
        )
        async with transport:
            resource = AsyncVolumes(transport)
            volume = await AsyncVolume.create("data-vol", volumes=resource)
            listed = await AsyncVolume.list(volumes=resource)
            info = await AsyncVolume.get_info("vol-1", volumes=resource)
        assert (volume.name, volume.volume_id) == ("data-vol", "vol-1")
        assert listed == [VolumeInfo(volume_id="vol-1", name="data-vol")]
        assert info.name == "data-vol"
        assert calls == [
            ("POST", "/volumes"),
            ("GET", "/volumes"),
            ("GET", "/volumes/vol-1"),
        ]


class TestSandboxVolumeMounts:
    def _transport(self, handler: Any) -> SyncTransport:
        return SyncTransport(
            "https://manager.example.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(handler),
        )

    def test_serializes_mounts_and_parses_response(self) -> None:
        seen: dict[str, Any] = {}

        def handler(request: httpx.Request) -> httpx.Response:
            seen["body"] = json.loads(request.content)
            return httpx.Response(201, json=_sandbox_response())

        with self._transport(handler) as transport:
            sandbox = Sandboxes(transport).create(
                "default",
                volume_mounts={
                    "/mnt/data": "data-vol",
                    "/workspace": Volume("data-vol"),
                },
            )
        assert seen["body"]["volumeMounts"] == [
            {"name": "data-vol", "path": "/mnt/data"},
            {"name": "data-vol", "path": "/workspace"},
        ]
        assert sandbox.info.volume_mounts == (
            SandboxVolumeMount(name="data-vol", path="/mnt/volumes/data-vol"),
        )
        assert sandbox.sandbox_id == "sbx-1"

    def test_omits_volume_mounts_when_absent(self) -> None:
        seen: dict[str, Any] = {}

        def handler(request: httpx.Request) -> httpx.Response:
            seen["body"] = json.loads(request.content)
            return httpx.Response(201, json=_sandbox_response())

        with self._transport(handler) as transport:
            Sandboxes(transport).create("default")
        assert "volumeMounts" not in seen["body"]

    def test_rejects_mount_without_a_name(self) -> None:
        def handler(request: httpx.Request) -> httpx.Response:
            return httpx.Response(201, json=_sandbox_response())

        with self._transport(handler) as transport:
            with pytest.raises(ValueError):
                Sandboxes(transport).create(
                    "default", volume_mounts={"/mnt/data": object()},
                )

    @pytest.mark.asyncio
    async def test_async_create_serializes_mounts(self) -> None:
        seen: dict[str, Any] = {}

        async def handler(request: httpx.Request) -> httpx.Response:
            seen["body"] = json.loads(request.content)
            return httpx.Response(201, json=_sandbox_response())

        transport = AsyncTransport(
            "https://manager.example.test",
            headers={},
            timeout=30,
            transport=httpx.MockTransport(handler),
        )
        async with transport:
            sandbox = await AsyncSandboxes(transport).create(
                "default", volume_mounts={"/mnt/data": Volume("data-vol")},
            )
        assert seen["body"]["volumeMounts"] == [
            {"name": "data-vol", "path": "/mnt/data"},
        ]
        assert sandbox.info.volume_mounts[0].name == "data-vol"
