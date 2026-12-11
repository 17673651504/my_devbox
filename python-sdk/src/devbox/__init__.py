"""Public DevBox SDK API.

Start with :class:`Sandbox`; use :class:`DevBox` to manage several sandboxes
through one reusable client.
"""

__all__ = [
    "AsyncCommandHandle",
    "AsyncDevBox",
    "AsyncSandbox",
    "AsyncVolume",
    "AuthenticationError",
    "CommandExitError",
    "CommandHandle",
    "CommandResult",
    "ConfigurationError",
    "ConflictError",
    "DevBox",
    "DevBoxError",
    "ErrorDetail",
    "FileInfo",
    "FileType",
    "FileWatchEvent",
    "GitCredentials",
    "NotFoundError",
    "Page",
    "PermissionDeniedError",
    "ProcessInfo",
    "ProtocolError",
    "PtySize",
    "RateLimitError",
    "RequestTimeoutError",
    "Sandbox",
    "SandboxInfo",
    "SandboxLifecycle",
    "SandboxMetrics",
    "SandboxState",
    "SandboxVolumeMount",
    "ServiceUnavailableError",
    "TemplateInfo",
    "ValidationError",
    "Volume",
    "VolumeError",
    "VolumeInfo",
    "VolumeNotFoundError",
    "__version__",
]

from ._version import __version__
from .client import AsyncDevBox, DevBox
from .errors import (
    AuthenticationError,
    CommandExitError,
    ConfigurationError,
    ConflictError,
    DevBoxError,
    ErrorDetail,
    NotFoundError,
    PermissionDeniedError,
    ProtocolError,
    RateLimitError,
    RequestTimeoutError,
    ServiceUnavailableError,
    ValidationError,
    VolumeError,
    VolumeNotFoundError,
)
from .models import (
    CommandResult,
    FileInfo,
    FileType,
    FileWatchEvent,
    Page,
    ProcessInfo,
    PtySize,
    SandboxInfo,
    SandboxLifecycle,
    SandboxMetrics,
    SandboxState,
    SandboxVolumeMount,
    TemplateInfo,
)
from .sandbox.commands.main import AsyncCommandHandle, CommandHandle
from .sandbox.git import GitCredentials
from .sandbox_async.main import AsyncSandbox
from .sandbox_sync.main import Sandbox
from .volumes import AsyncVolume, Volume, VolumeInfo
