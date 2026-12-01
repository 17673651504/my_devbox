"""Streaming / concurrency scenario tests: frame-splitting decoder,
single-flight credential refresh (sync and async) and kill terminal
semantics."""

import asyncio
import json
import threading
import time
from typing import Any
from unittest.mock import AsyncMock, MagicMock

import pytest

from devbox._transport import _ConnectDecoder
from devbox.errors import ProtocolError
from devbox.models import SandboxConnection, SandboxInfo, SandboxState
from devbox.sandbox import AsyncSandbox, Sandbox


def _frame(payload: dict[str, Any], trailer: bool = False) -> bytes:
    data = json.dumps(payload).encode()
    header = bytes([2 if trailer else 0]) + len(data).to_bytes(4, "big")
    return header + data


def _stream_body() -> bytes:
    return (
        _frame({"event": {"start": {"pid": 7}}})
        + _frame({"event": {"end": {"exitCode": 0}}})
        + _frame({}, trailer=True)
    )


def _info(sandbox_id: str = "sbx-1") -> SandboxInfo:
    return SandboxInfo(sandbox_id=sandbox_id, template_id="default", state=SandboxState.RUNNING)


def _connection(sandbox_id: str = "sbx-1", *, expired: bool = False) -> SandboxConnection:
    expiration = int(time.time()) - 10 if expired else int(time.time()) + 3600
    return SandboxConnection(
        sandbox_id=sandbox_id,
        domain="https://runtime.example.test",
        connect_token="token",
        token_expiration=expiration,
    )


class TestDecoderChunking:
    def test_frame_across_chunk_boundaries(self) -> None:
        body = _stream_body()
        decoder = _ConnectDecoder()
        events = [
            *decoder.feed(body[:2]),
            *decoder.feed(body[2:17]),
            *decoder.feed(body[17:40]),
            *decoder.feed(body[40:]),
        ]
        # The trailer is the Connect end-of-stream marker and is not emitted:
        assert len(events) == 2
        assert events[0] == {"event": {"start": {"pid": 7}}}
        assert events[1] == {"event": {"end": {"exitCode": 0}}}

    def test_truncated_stream_is_rejected(self) -> None:
        decoder = _ConnectDecoder()
        decoder.feed(_stream_body()[:-1])
        with pytest.raises(ProtocolError):
            decoder.finish()


def _connect_call_count(mock_control: MagicMock) -> int:
    return sum(
        1
        for call in mock_control.request.call_args_list
        if call.args and call.args[0] == "POST" and "/connect" in str(call.args[1])
    )


class TestSingleFlightRefresh:
    def test_sync_threads_share_one_refresh(self) -> None:
        control = MagicMock()
        start_transport = MagicMock()
        control.request.return_value = {
            "sandboxId": "sbx-1",
            "templateId": "default",
            "state": "running",
            "domain": "https://runtime.example.test",
            "connectToken": "fresh",
            "tokenExpiration": int(__import__("time").time()) + 3600,
        }
        sandbox = Sandbox(control, _info(), _connection(expired=True))
        sandbox._gateway = start_transport  # pre-seed so no real transport opens

        barrier = threading.Barrier(2)
        results: list[object] = []

        def worker() -> None:
            barrier.wait()
            sandbox._gateway_transport()
            results.append(True)

        threads = [threading.Thread(target=worker) for _ in range(2)]
        for thread in threads:
            thread.start()
        for thread in threads:
            thread.join()

        assert len(results) == 2
        # Both concurrent callers shared one /connect refresh:
        assert _connect_call_count(control) == 1

    @pytest.mark.asyncio
    async def test_async_tasks_share_one_refresh(self) -> None:
        control = AsyncMock()
        control.request.return_value = {
            "sandboxId": "sbx-1",
            "templateId": "default",
            "state": "running",
            "domain": "https://runtime.example.test",
            "connectToken": "fresh",
            "tokenExpiration": int(__import__("time").time()) + 3600,
        }
        sandbox = AsyncSandbox(control, _info(), _connection(expired=True))
        sandbox._gateway = AsyncMock()

        await asyncio.gather(
            sandbox._gateway_transport(),
            sandbox._gateway_transport(),
        )
        assert _connect_call_count(control) == 1


class TestKillTerminal:
    def test_second_kill_reports_false_without_delete(self) -> None:
        control = MagicMock()
        control.request.return_value = None
        sandbox = Sandbox(control, _info(), _connection())
        assert sandbox.kill() is True
        assert sandbox.kill() is False
        assert _connect_call_count(control) == 0
        deletes = [
            call
            for call in control.request.call_args_list
            if call.args and call.args[0] == "DELETE"
        ]
        assert len(deletes) == 1

    @pytest.mark.asyncio
    async def test_async_second_kill_reports_false(self) -> None:
        control = AsyncMock()
        control.request.return_value = None
        sandbox = AsyncSandbox(control, _info(), _connection())
        assert await sandbox.kill() is True
        assert await sandbox.kill() is False
        deletes = [
            call
            for call in control.request.call_args_list
            if call.args and call.args[0] == "DELETE"
        ]
        assert len(deletes) == 1
