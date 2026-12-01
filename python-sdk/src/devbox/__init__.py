"""Public DevBox SDK API.

Start with :class:`Sandbox`; use :class:`DevBox` to manage several sandboxes
through one reusable client.
"""

__all__ = [
    "AsyncCommandHandle",
    "AsyncDevBox",
    "AsyncEnvd",
    "AsyncSandbox",
    "AuthenticationError",
    "CommandExitError",
    "CommandHandle",
    "CommandResult",
    "ConfigurationError",
    "ConflictError",
    "DevBox",
    "DevBoxError",
    "Envd",
    "EnvdHealth",
    "EnvdMetrics",
    "ErrorDetail",
    "FileInfo",
    "FileType",
    "FileWatchEvent",
    "GitCredentials",
    "NotFoundError",
    "OomKill",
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
    "SandboxState",
    "ServiceUnavailableError",
    "TemplateInfo",
    "ValidationError",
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
)
from .models import (
    CommandResult,
    EnvdHealth,
    EnvdMetrics,
    FileInfo,
    FileType,
    FileWatchEvent,
    OomKill,
    Page,
    ProcessInfo,
    PtySize,
    SandboxInfo,
    SandboxLifecycle,
    SandboxState,
    TemplateInfo,
)
from .sandbox.commands.main import AsyncCommandHandle, CommandHandle
from .sandbox.envd_api import AsyncEnvd, Envd
from .sandbox.git import GitCredentials
from .sandbox_async.main import AsyncSandbox
from .sandbox_sync.main import Sandbox
