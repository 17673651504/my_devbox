/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { ProtocolError } from './errors.js';
import {
  numberValue,
  objectValue,
  optionalDate,
  optionalNumber,
  optionalString,
  pick,
  pickOr,
  stringArray,
  stringRecord,
  stringValue,
  type WireObject,
} from './internal/wire.js';

/** Lifecycle states of a sandbox as reported by the Manager API. */
export const SandboxState = {
  Running: 'running',
  Paused: 'paused',
  Stopped: 'stopped',
} as const;
export type SandboxState = (typeof SandboxState)[keyof typeof SandboxState];

/** Entry types returned by the sandbox filesystem. */
export const FileType = { File: 'file', Directory: 'directory', Symlink: 'symlink' } as const;
export type FileType = (typeof FileType)[keyof typeof FileType];

/** Action to take when the sandbox timeout is reached. Either the bare
 * action, or an object form that also controls the auto-pause snapshot kind
 * via `mode`. The object form is a discriminated union on `action`: `mode`
 * is only accepted alongside `action: 'pause'`. */
export type SandboxOnTimeout =
  | 'kill'
  | 'pause'
  | {
      /** Auto-pause the sandbox when the timeout is reached. */
      action: 'pause';
      /**
       * What the timeout auto-pause persists. With 'filesystem', the
       * auto-pause drops the in-memory state and persists only the
       * filesystem; resuming such a sandbox cold-boots (reboots) it from
       * disk. 'filesystem' cannot be combined with `autoResume`.
       * Left unset, the field is omitted from the create request and the
       * API's own default (currently a full memory snapshot) applies.
       */
      mode?: 'full' | 'filesystem';
    }
  | {
      /** Kill the sandbox when the timeout is reached. */
      action: 'kill';
    };

/** Deadline behavior requested at sandbox creation. */
export interface SandboxLifecycle {
  onTimeout?: SandboxOnTimeout;
  autoResume?: boolean;
}

/** Deadline behavior as reported by the Manager API (all fields resolved). */
export interface SandboxInfoLifecycle {
  onTimeout: 'kill' | 'pause';
  autoResume: boolean;
}

/** A sandbox template: an image with its default resource footprint. */
export interface TemplateInfo {
  templateId: string;
  name: string;
  aliases: string[];
  buildId: string;
  cpuCount: number;
  memoryMb: number;
  diskSizeMb: number;
  names?: string[];
}

/** A persistent storage volume as reported by the Manager API. */
export interface VolumeInfo {
  volumeId: string;
  name: string;
}

/** A volume mounted into a sandbox: the volume name and its mount path. */
export interface SandboxVolumeMount {
  name: string;
  path: string;
}

/** Sandbox details as reported by the Manager API. */
export interface SandboxInfo {
  sandboxId: string;
  templateId: string;
  state: SandboxState;
  startedAt?: Date;
  endAt?: Date;
  cpuCount?: number;
  memoryMb?: number;
  diskSizeMb?: number;
  metadata: Record<string, string>;
  lifecycle?: SandboxInfoLifecycle;
  volumeMounts?: SandboxVolumeMount[];
}

/** Connection credentials for the sandbox-local envd service. */
export interface SandboxConnection {
  sandboxId: string;
  domain: string;
  tunnelId: string;
  connectToken: string;
  tokenExpiration?: number;
  envdAccessToken?: string;
}

/** A process running (or previously run) in the sandbox. */
export interface ProcessInfo {
  pid: number;
  command: string;
  running: boolean;
  startedAt?: Date;
}
export interface OutputChunk {
  stream: 'stdout' | 'stderr';
  data: string;
  timestamp?: Date;
}

/** Final result of a completed command. */
export interface CommandResult {
  exitCode: number;
  stdout: string;
  stderr: string;
  pid?: number;
}

/** Terminal dimensions for PTY sessions. */
export interface PtySize {
  rows: number;
  cols: number;
}

/** One historical metrics sample of a sandbox, as reported by the Manager API. */
export interface SandboxMetrics {
  timestampUnix: number;
  cpuCount: number;
  cpuUsedPct: number;
  memTotal: number;
  memUsed: number;
  memCache: number;
  diskTotal: number;
  diskUsed: number;
  timestamp?: Date;
  cpuPossible?: number;
  cpuTarget?: number;
  cpuTargetAttempts?: number;
  cpuWritePendingMs?: number;
  envdVersion?: string;
}

/** Metadata of a file or directory in the sandbox. */
export interface FileInfo {
  name: string;
  path: string;
  type: FileType;
  size: number;
  mode?: number;
  permissions?: string;
  owner?: string;
  group?: string;
  modifiedAt?: Date;
  symlinkTarget?: string;
}

/** One change event from {@link Filesystem.watch}. */
export interface FileWatchEvent {
  name: string;
  type: string;
  path?: string;
  entry?: FileInfo;
}

/** A paginated list result with the server-provided continuation token. */
export interface Page<T> {
  items: T[];
  nextToken?: string;
  total?: number;
}

/**
 * Parses a Manager API sandbox payload into {@link SandboxInfo}, accepting
 * snake_case variants; throws {@link ProtocolError} on unknown state/lifecycle.
 */
/**
 * Parses a Manager API `/sandboxes/{id}/metrics` payload into
 * {@link SandboxMetrics}.
 */
export function parseMetrics(value: WireObject): SandboxMetrics {
  return {
    timestampUnix: numberValue(pick(value, 'timestampUnix')),
    cpuCount: numberValue(pick(value, 'cpuCount')),
    cpuUsedPct: numberValue(pick(value, 'cpuUsedPct')),
    memTotal: numberValue(pick(value, 'memTotal')),
    memUsed: numberValue(pick(value, 'memUsed')),
    memCache: numberValue(pick(value, 'memCache')),
    diskTotal: numberValue(pick(value, 'diskTotal')),
    diskUsed: numberValue(pick(value, 'diskUsed')),
    timestamp: optionalDate(value.timestamp),
    cpuPossible: optionalNumber(value.cpuPossible),
    cpuTarget: optionalNumber(value.cpuTarget),
    cpuTargetAttempts: optionalNumber(value.cpuTargetAttempts),
    cpuWritePendingMs: optionalNumber(value.cpuWritePendingMs),
    envdVersion: optionalString(value.envdVersion),
  };
}
/** Parses a Manager API volume payload into {@link VolumeInfo}, accepting
 * camelCase/snake_case variants of the wire key `volumeID`. */
export function parseVolumeInfo(value: WireObject): VolumeInfo {
  return {
    volumeId: stringValue(pick(value, 'volumeId', 'volumeID', 'volume_id')),
    name: stringValue(pick(value, 'name')),
  };
}

/** Parses the wire `volumeMounts` array of a sandbox payload into
 * {@link SandboxVolumeMount} entries; tolerant of a missing field. */
function parseVolumeMounts(value: unknown): SandboxVolumeMount[] | undefined {
  if (!Array.isArray(value)) {
    return undefined;
  }
  return value.map((item) => {
    const mount = objectValue(item);
    return {
      name: stringValue(pick(mount, 'name')),
      path: stringValue(pick(mount, 'path')),
    };
  });
}

export function parseSandboxInfo(value: WireObject): SandboxInfo {
  const state = stringValue(pickOr(value, 'running', 'state', 'status'));
  if (!Object.values(SandboxState).includes(state as SandboxState)) {
    throw new ProtocolError('DevBox returned an invalid SandboxState');
  }
  const lifecycle =
    value.lifecycle && typeof value.lifecycle === 'object'
      ? objectValue(value.lifecycle)
      : undefined;
  const onTimeout = lifecycle?.onTimeout ?? 'kill';
  if (onTimeout !== 'kill' && onTimeout !== 'pause') {
    throw new ProtocolError('DevBox returned an invalid sandbox lifecycle');
  }
  return {
    sandboxId: stringValue(pick(value, 'sandboxId', 'sandboxID', 'sandbox_id', 'id')),
    templateId: stringValue(pickOr(value, 'default', 'templateId', 'templateID', 'template_id')),
    state: state as SandboxState,
    startedAt: optionalDate(
      pickOr(value, undefined, 'createdAt', 'created_at', 'startedAt', 'started_at'),
    ),
    endAt: optionalDate(pickOr(value, undefined, 'expiresAt', 'expires_at', 'endAt', 'end_at')),
    cpuCount: optionalNumber(value.cpuCount),
    memoryMb: optionalNumber(value.memoryMB),
    diskSizeMb: optionalNumber(value.diskSizeMB),
    metadata: stringRecord(value.metadata),
    lifecycle: lifecycle
      ? {
          autoResume: Boolean(lifecycle.autoResume ?? false),
          onTimeout,
        }
      : undefined,
    volumeMounts: parseVolumeMounts(value.volumeMounts),
  };
}

export function parseTemplateInfo(value: WireObject): TemplateInfo {
  return {
    templateId: stringValue(pick(value, 'templateId', 'templateID', 'template_id')),
    name: stringValue(value.name ?? stringArray(value.names)[0] ?? value.templateID ?? ''),
    ...(value.names ? { names: stringArray(value.names) } : {}),
    aliases: stringArray(value.aliases),
    buildId: stringValue(pick(value, 'buildId', 'buildID', 'build_id')),
    cpuCount: numberValue(pick(value, 'cpuCount')),
    memoryMb: numberValue(pick(value, 'memoryMB', 'memoryMb', 'memory_mb')),
    diskSizeMb: numberValue(pick(value, 'diskSizeMB', 'diskSizeMb', 'disk_size_mb')),
  };
}

/**
 * Parses a connect/create/resume payload into {@link SandboxConnection},
 * normalizing the envd endpoint to an absolute HTTPS URL.
 */
export function parseConnection(value: WireObject, sandboxId: string): SandboxConnection {
  let domain = stringValue(value.envdUrl ?? value.domain ?? '');
  const isRelativeDomain = !!domain && !domain.includes('://');
  const needsEnvdUrl = !value.envdUrl && value.envdAccessToken && !value.connectToken;
  if (needsEnvdUrl && isRelativeDomain) {
    domain = `https://49983-${sandboxId}.${domain}`;
  }
  if (domain && !domain.startsWith('http://') && !domain.startsWith('https://')) {
    domain = `https://${domain}`;
  }
  return {
    sandboxId,
    domain,
    tunnelId: stringValue(value.tunnelId ?? ''),
    connectToken: stringValue(value.connectToken ?? value.envdAccessToken ?? ''),
    ...(value.envdAccessToken ? { envdAccessToken: stringValue(value.envdAccessToken) } : {}),
    tokenExpiration: optionalNumber(value.tokenExpiration),
  };
}

export function parseProcessInfo(value: WireObject): ProcessInfo {
  const process =
    value.config && typeof value.config === 'object' ? objectValue(value.config) : value;
  const command = [String(pickOr(process, '', 'command', 'cmd')), ...stringArray(process.args)]
    .join(' ')
    .trim();
  return {
    pid: numberValue(pick(value, 'pid')),
    command,
    running: Boolean(pickOr(value, true, 'running')),
    startedAt: optionalDate(pickOr(value, undefined, 'startedAt', 'started_at')),
  };
}

/** Parses a filesystem entry into {@link FileInfo}; throws on unknown file types. */
export function parseFileInfo(value: WireObject): FileInfo {
  const rawType = stringValue(pickOr(value, 'file', 'type'));
  const type =
    (
      {
        FILE_TYPE_FILE: 'file',
        FILE_TYPE_DIRECTORY: 'directory',
        FILE_TYPE_SYMLINK: 'symlink',
      } as Record<string, FileType>
    )[rawType] ?? rawType;
  if (!Object.values(FileType).includes(type as FileType)) {
    throw new ProtocolError('DevBox returned an invalid FileType');
  }
  return {
    name: stringValue(pick(value, 'name')),
    path: stringValue(pick(value, 'path')),
    type: type as FileType,
    size: numberValue(pickOr(value, 0, 'size')),
    mode: optionalNumber(value.mode),
    permissions: optionalString(value.permissions),
    owner: optionalString(value.owner),
    group: optionalString(value.group),
    modifiedAt: optionalDate(pickOr(value, undefined, 'modifiedTime', 'modifiedAt', 'modified_at')),
    symlinkTarget: optionalString(pickOr(value, undefined, 'symlinkTarget', 'symlink_target')),
  };
}
