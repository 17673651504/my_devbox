"""Unit tests for the ``owns_sandbox`` context-manager behavior.

Covers the PR#7 high-priority review fix: handles created via
``Sandbox.connect()`` / ``AsyncSandbox.connect()`` must not kill the
caller-owned sandbox on context-manager exit, and a failed cleanup must stay
visible instead of being silently swallowed when the body already raised.
"""

from unittest.mock import AsyncMock, MagicMock

import pytest

from devbox.errors import DevBoxError
from devbox.models import SandboxConnection, SandboxInfo, SandboxState
from devbox.sandbox import AsyncSandbox, Sandbox, _id


def _info(sandbox_id: str = "sbx-1") -> SandboxInfo:
    return SandboxInfo(
        sandbox_id=sandbox_id, template_id="default", state=SandboxState.RUNNING
    )


def _connection(sandbox_id: str = "sbx-1") -> SandboxConnection:
    return SandboxConnection(sandbox_id=sandbox_id, domain="https://runtime.example.test")


def _delete_calls(control) -> list[str]:
    return [
        call.args[0]
        for call in control.request.call_args_list
        if call.args and call.args[0] == "DELETE"
    ]


def test_connect_handle_does_not_kill_on_exit() -> None:
    control = MagicMock()
    with Sandbox(control, _info(), _connection(), owns_sandbox=False):
        pass
    assert _delete_calls(control) == []


def test_create_handle_kills_on_exit() -> None:
    control = MagicMock()
    with Sandbox(control, _info(), _connection(), owns_sandbox=True):
        pass
    assert len(_delete_calls(control)) == 1


def test_kill_failure_propagates_even_when_body_raised() -> None:
    control = MagicMock()
    control.request.side_effect = DevBoxError("kill failed")
    with pytest.raises(DevBoxError) as excinfo:
        with Sandbox(control, _info(), _connection(), owns_sandbox=True):
            raise ValueError("body error")
    # The body error stays visible through exception chaining.
    assert isinstance(excinfo.value.__context__, ValueError)


@pytest.mark.asyncio
async def test_async_connect_handle_does_not_kill_on_exit() -> None:
    control = AsyncMock()
    async with AsyncSandbox(control, _info(), _connection(), owns_sandbox=False):
        pass
    assert _delete_calls(control) == []


@pytest.mark.asyncio
async def test_async_create_handle_kills_on_exit() -> None:
    control = AsyncMock()
    async with AsyncSandbox(control, _info(), _connection(), owns_sandbox=True):
        pass
    assert len(_delete_calls(control)) == 1


def test_id_whitelist_rejects_path_hostile_values() -> None:
    for hostile in ("..", ".", "a/b", "a b", "", "a" * 129, "%2e%2e"):
        with pytest.raises(ValueError):
            _id(hostile)
    uuid = "b0ab5c24-16c1-4629-ab2f-441d1851bff1"
    assert _id(uuid) == uuid
    assert _id("a" * 128) == "a" * 128
