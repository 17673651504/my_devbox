/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import type { Dispatcher } from 'undici';
import type { ConnectionConfig } from '../connectionConfig.js';
import { ProtocolError } from '../errors.js';
import { Sandbox } from '../index.js';
import { Transport } from '../internal/transport.js';
import {
  checkedTimeout,
  identifier,
  numberValue,
  objectItems,
  objectValue,
  resolveIdempotencyKey,
  type WireObject,
} from '../internal/wire.js';
import {
  type Page,
  parseConnection,
  parseSandboxInfo,
  type SandboxConnection,
  type SandboxInfo,
  type SandboxLifecycle,
  type SandboxOnTimeout,
  type SandboxState,
} from '../models.js';
import type { Volume } from '../volume.js';

const TOKEN_REFRESH_WINDOW_SECONDS = 300;
const CONNECT_TOKEN_REFRESHED_HEADER = 'X-Devbox-Connect-Token-Refreshed';
const CONNECT_TOKEN_EXPIRATION_HEADER = 'X-Devbox-Connect-Token-Expiration';

export interface CreateSandboxOptions {
  /** Sent as the Idempotency-Key header on create; response retries reuse it
   * so the server replays the original sandbox instead of a duplicate.
   * 1-255 lowercase letters, digits or hyphens (e.g. a lowercase UUID). */
  idempotencyKey?: string;
  timeout?: number;
  envs?: Readonly<Record<string, string>>;
  metadata?: Readonly<Record<string, string>>;
  buildId?: string;
  lifecycle?: SandboxLifecycle;
  network?: { allowPublicTraffic?: boolean };
  /** Volumes to mount, keyed by the requested mount path; the value is the
   * volume name, a {@link Volume} handle, or an object wrapping the name
   * (structurally compatible with Volume). Serialized as the wire
   * `volumeMounts: [{name, path}]` array. The backend ignores `path` and
   * mounts every volume inside the guest at /mnt/volumes/<name>. */
  volumeMounts?: Readonly<Record<string, string | Volume>>;
}

/** Snapshot restore behavior, aligned with e2b: 'restore' (default) resumes the
 * memory snapshot; 'reboot' cold-boots from the filesystem snapshot and loses
 * running processes. */
export type OnResume = 'restore' | 'reboot';

export interface ConnectSandboxOptions {
  timeout?: number;
  onResume?: OnResume;
}

export interface PauseSandboxOptions {
  mode?: 'full' | 'filesystem';
}

export interface ListSandboxesOptions {
  template?: string;
  metadata?: string;
  states?: readonly SandboxState[];
  limit?: number;
  nextToken?: string;
  startedAfter?: string;
  order?: 'asc' | 'desc';
}

/** @internal Exported for tests. */
export interface SandboxContext {
  requestTimeoutMs: number;
  gatewayUrl?: string;
  dispatcher?: Dispatcher;
  ownsControl?: boolean;
}

/**
 * Sandbox operations against the Manager API; create/connect return a
 * {@link Sandbox} handle with a live envd connection; reached via {@link DevBox.sandboxes}.
 */
export class Sandboxes {
  readonly #transport: Transport;
  readonly #context: SandboxContext;

  constructor(transport: Transport, context: SandboxContext) {
    this.#transport = transport;
    this.#context = context;
  }

  /** Creates a sandbox from a template (default "default") with a live envd connection. */
  async create(template = 'default', options: CreateSandboxOptions = {}): Promise<Sandbox> {
    const key = resolveIdempotencyKey(options.idempotencyKey);
    const payload = await this.#transport.request('POST', '/sandboxes', {
      json: createBody(template, options),
      headers: key === undefined ? undefined : { 'Idempotency-Key': key },
    });
    const [info, connection] = sandboxPayload(payload);
    return Sandbox.fromConnection(this.#transport, info, connection, this.#context);
  }

  /** Connects to an existing sandbox (auto-resuming it when paused) with fresh credentials.
   * `onResume: 'reboot'` cold-boots from the filesystem snapshot (wire `memory: false`). */
  async connect(sandboxId: string, options: ConnectSandboxOptions = {}): Promise<Sandbox> {
    const payload = await this.#transport.request(
      'POST',
      `/sandboxes/${identifier(sandboxId)}/connect`,
      { json: connectBody(options) },
    );
    const [info, connection] = sandboxPayload(payload);
    return Sandbox.fromConnection(this.#transport, info, connection, this.#context);
  }

  async get(sandboxId: string): Promise<SandboxInfo> {
    return parseSandboxInfo(
      objectValue(await this.#transport.request('GET', `/sandboxes/${identifier(sandboxId)}`)),
    );
  }

  async list(options: ListSandboxesOptions = {}): Promise<Page<SandboxInfo>> {
    const params: Record<string, string | number> = {};
    if (options.template) {
      params.template = options.template;
    }
    if (options.metadata) {
      params.metadata = options.metadata;
    }
    if (options.states?.length) {
      params.state = options.states.join(',');
    }
    if (options.limit !== undefined) {
      if (!Number.isInteger(options.limit) || options.limit < 0 || options.limit > 1000) {
        throw new RangeError('limit must be between 0 and 1000 (0 means no limit)');
      }
      params.limit = options.limit;
    }
    if (options.nextToken) {
      params.nextToken = options.nextToken;
    }
    if (options.startedAfter) {
      params.startedAfter = options.startedAfter;
    }
    if (options.order !== undefined) {
      if (options.order !== 'asc' && options.order !== 'desc') {
        throw new RangeError('order must be asc or desc');
      }
      params.order = options.order;
    }
    const { body, headers } = await this.#transport.requestWithHeaders('GET', '/sandboxes', {
      params,
    });
    const total = headers.get('x-total-running');
    return {
      items: objectItems(body).map(parseSandboxInfo),
      nextToken: headers.get('x-next-token') ?? undefined,
      total: total ? responseInteger(total, 'X-Total-Running') : undefined,
    };
  }
}

/**
 * Handle of a single sandbox: cached info, connection credentials and the
 * data-plane namespaces; created by {@link Sandboxes} or the static shortcuts.
 */

const SNAPSHOT_MODES = ['full', 'filesystem'] as const;

/** Resolves `mode` into the wire `autoPauseMemory` flag. Unset, it stays
 * `undefined` so the API default (a full memory snapshot) applies. */
function snapshotMemory(mode: 'full' | 'filesystem' | undefined): boolean | undefined {
  if (mode === undefined) {
    return undefined;
  }
  if (!SNAPSHOT_MODES.includes(mode)) {
    throw new RangeError(`lifecycle.onTimeout.mode must be one of: ${SNAPSHOT_MODES.join(', ')}`);
  }
  return mode === 'full';
}

/** Validates the onTimeout union and flattens it to the wire triple
 * (action, autoPause, autoPauseMemory), mirroring e2b: the string and the
 * no-mode object are equivalent — only `mode` decides the auto-pause
 * snapshot kind. */
function resolveOnTimeout(onTimeout: SandboxOnTimeout | undefined): {
  action: 'pause' | 'kill';
  configured: boolean;
  memory: boolean | undefined;
} {
  if (onTimeout === undefined) {
    return { action: 'kill', configured: false, memory: undefined };
  }
  const action = typeof onTimeout === 'string' ? onTimeout : onTimeout.action;
  if (action !== 'pause' && action !== 'kill') {
    throw new RangeError(
      typeof onTimeout === 'string'
        ? `lifecycle.onTimeout must be one of: pause, kill (got ${JSON.stringify(action)})`
        : `lifecycle.onTimeout.action must be one of: pause, kill (got ${JSON.stringify(action)})`,
    );
  }
  const mode: 'full' | 'filesystem' | undefined =
    typeof onTimeout === 'object' && 'mode' in onTimeout ? onTimeout.mode : undefined;
  if (mode !== undefined && action !== 'pause') {
    throw new RangeError("lifecycle.onTimeout.mode is only allowed when action is 'pause'.");
  }
  const memory = snapshotMemory(mode);
  return { action, configured: true, memory };
}

/** Volume names accepted by the Manager API: [a-zA-Z0-9_-]+. */
const VOLUME_NAME_PATTERN = /^[a-zA-Z0-9_-]+$/;

/** Serializes `options.volumeMounts` (mount path → volume) into the wire
 * `volumeMounts: [{name, path}]` array; validates names locally so invalid
 * ones fail fast. Entry order follows the object's insertion order. */
export function volumeMountsBody(
  mounts: Readonly<Record<string, string | Volume>> | undefined,
): Array<{ name: string; path: string }> | undefined {
  if (mounts === undefined) {
    return undefined;
  }
  return Object.entries(mounts).map(([path, volume]) => {
    if (volume === null || (typeof volume !== 'string' && typeof volume !== 'object')) {
      throw new TypeError('volumeMounts values must be a volume name, Volume, or { name }');
    }
    const name = typeof volume === 'string' ? volume : volume.name;
    if (typeof name !== 'string' || !VOLUME_NAME_PATTERN.test(name)) {
      throw new TypeError(
        `volumeMounts name must be 1+ characters of [a-zA-Z0-9_-] (got ${JSON.stringify(name)})`,
      );
    }
    if (
      typeof volume === 'object' &&
      Object.keys(volume).some((key) => key !== 'name' && key !== 'volumeId')
    ) {
      throw new TypeError('volumeMounts values only support name (and volumeId)');
    }
    return { name, path };
  });
}

function createBody(template: string, options: CreateSandboxOptions): WireObject {
  if (!template.trim()) {
    throw new TypeError('template must not be blank');
  }
  const body: WireObject = {
    templateID: template,
    timeout: checkedTimeout(options.timeout ?? 300),
    metadata: { ...options.metadata },
    envVars: { ...options.envs },
  };
  if (options.lifecycle) {
    const { action, configured, memory } = resolveOnTimeout(options.lifecycle.onTimeout);
    const autoResume = options.lifecycle.autoResume;
    if (autoResume && action !== 'pause') {
      throw new RangeError("lifecycle.autoResume requires onTimeout='pause'");
    }
    if (memory === false && autoResume) {
      throw new RangeError(
        "lifecycle.autoResume cannot be combined with a 'filesystem' auto-pause: such a snapshot must be resumed explicitly via connect()",
      );
    }
    body.autoPause = configured ? action === 'pause' : undefined;
    body.autoPauseMemory = action === 'pause' ? memory : undefined;
    body.autoResume = autoResume === undefined ? undefined : { enabled: autoResume };
    body.lifecycle = { onTimeout: action, autoResume: autoResume ?? false };
  }
  if (options.buildId) {
    body.buildID = options.buildId;
  }
  if (options.network !== undefined) {
    const network = options.network;
    if (!network || typeof network !== 'object' || Array.isArray(network)) {
      throw new TypeError('network only supports allowPublicTraffic');
    }
    if (Object.keys(network).some((key) => key !== 'allowPublicTraffic')) {
      throw new TypeError('network only supports allowPublicTraffic');
    }
    if (
      network.allowPublicTraffic !== undefined &&
      typeof network.allowPublicTraffic !== 'boolean'
    ) {
      throw new TypeError('network.allowPublicTraffic must be a boolean');
    }
    body.network = { ...network };
  }
  const volumeMounts = volumeMountsBody(options.volumeMounts);
  if (volumeMounts) {
    body.volumeMounts = volumeMounts;
  }
  return body;
}

export function sandboxPayload(value: unknown): [SandboxInfo, SandboxConnection] {
  const payload = objectValue(value);
  const info = parseSandboxInfo(payload);
  return [info, parseConnection(payload, info.sandboxId)];
}

/** Wire body for /connect and /resume, aligned with e2b: 'restore' (default)
 * omits `memory` so the memory snapshot is restored; 'reboot' sends
 * `memory: false` for a cold boot from the filesystem snapshot. */
export function connectBody(options: ConnectSandboxOptions): WireObject {
  if (
    options.onResume !== undefined &&
    options.onResume !== 'restore' &&
    options.onResume !== 'reboot'
  ) {
    throw new RangeError("onResume must be 'restore' or 'reboot'");
  }
  return {
    timeout: checkedTimeout(options.timeout ?? 300),
    ...(options.onResume === 'reboot' ? { memory: false } : {}),
  };
}

/** Wire body for /pause, aligned with e2b: 'full' (default) omits the body for
 * a full memory snapshot; 'filesystem' sends `memory: false`. */
export function pauseBody(options: PauseSandboxOptions): WireObject | undefined {
  if (options.mode !== undefined && options.mode !== 'full' && options.mode !== 'filesystem') {
    throw new RangeError("mode must be 'full' or 'filesystem'");
  }
  return options.mode === 'filesystem' ? { memory: false } : undefined;
}

function controlTransport(config: ConnectionConfig): Transport {
  return new Transport(config.apiUrl, {
    headers: { ...config.headers, 'X-API-Key': config.apiKey },
    timeoutMs: config.controlTimeoutMs,
    dispatcher: config.dispatcher,
  });
}

function contextFrom(config: ConnectionConfig, ownsControl = false): SandboxContext {
  return {
    requestTimeoutMs: config.requestTimeoutMs,
    gatewayUrl: config.gatewayUrl,
    dispatcher: config.dispatcher,
    ownsControl,
  };
}

function responseInteger(value: string, field: string): number {
  const parsed = numberValue(value);
  if (!Number.isInteger(parsed)) {
    throw new ProtocolError(`DevBox response header is not an integer: ${field}`);
  }
  return parsed;
}

export function gatewayUrl(connection: SandboxConnection, configuredUrl?: string): string {
  if (!configuredUrl) {
    return connection.domain;
  }
  if (configuredUrl.includes('{tunnel_id}') && !connection.tunnelId) {
    throw new ProtocolError('sandbox response does not provide a tunnel ID');
  }
  return configuredUrl.replaceAll('{tunnel_id}', connection.tunnelId).replaceAll('{port}', '49983');
}

export function gatewayHeaders(connection: SandboxConnection): Record<string, string> {
  if (!connection.connectToken || /[^A-Za-z0-9._-]/.test(connection.connectToken)) {
    throw new ProtocolError('sandbox response does not provide a valid connectToken');
  }
  if (connection.envdAccessToken && /[^A-Za-z0-9._-]/.test(connection.envdAccessToken)) {
    throw new ProtocolError('sandbox response does not provide a valid envdAccessToken');
  }
  return {
    Cookie: `relay_token=${connection.connectToken}`,
    ...(connection.envdAccessToken ? { 'X-Access-Token': connection.envdAccessToken } : {}),
    'E2B-Sandbox-Id': connection.sandboxId,
    'E2B-Sandbox-Port': '49983',
  };
}

export function tokenNeedsRefresh(connection: SandboxConnection): boolean {
  return (
    connection.tokenExpiration !== undefined &&
    connection.tokenExpiration <= Math.floor(Date.now() / 1000) + TOKEN_REFRESH_WINDOW_SECONDS
  );
}

export { contextFrom, controlTransport };
