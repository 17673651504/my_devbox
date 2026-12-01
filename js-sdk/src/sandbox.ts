/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import type { Dispatcher } from 'undici';
import { Commands } from './commands.js';
import { type ConnectionConfig, type DevBoxOptions, resolveConfig } from './config.js';
import { Envd } from './envd.js';
import { ConflictError, NotFoundError, ProtocolError } from './errors.js';
import { Filesystem } from './filesystem.js';
import { Git } from './git.js';
import { Transport } from './internal/transport.js';
import {
  checkedTimeout,
  identifier,
  numberValue,
  objectItems,
  objectValue,
  type WireObject,
} from './internal/wire.js';
import {
  type Page,
  parseConnection,
  parseMetrics,
  parseSandboxInfo,
  type SandboxConnection,
  type SandboxInfo,
  type SandboxLifecycle,
  type SandboxMetrics,
  SandboxState,
} from './models.js';
import { Pty } from './pty.js';

const TOKEN_REFRESH_WINDOW_SECONDS = 300;
const CONNECT_TOKEN_REFRESHED_HEADER = 'X-Devbox-Connect-Token-Refreshed';
const CONNECT_TOKEN_EXPIRATION_HEADER = 'X-Devbox-Connect-Token-Expiration';

/** Options for {@link Sandboxes.create}. */
export interface CreateSandboxOptions {
  timeout?: number;
  envs?: Readonly<Record<string, string>>;
  metadata?: Readonly<Record<string, string>>;
  buildId?: string;
  lifecycle?: SandboxLifecycle;
  network?: { allowPublicTraffic?: boolean };
  /** Aligned with e2b: the snapshot kind taken when the sandbox auto-pauses
   * on timeout. false persists only the filesystem (resume cold-boots) and
   * cannot be combined with lifecycle.autoResume. */
  autoPauseMemory?: boolean;
}

/** Options for {@link Sandboxes.connect}. */
export interface ConnectSandboxOptions {
  timeout?: number;
  /** Aligned with e2b: false cold-boots from the filesystem snapshot instead
   * of restoring the memory snapshot; running processes are lost. */
  memory?: boolean;
}

/** Options for {@link Sandbox.pause}. */
export interface PauseSandboxOptions {
  memory?: boolean;
  mode?: 'full' | 'filesystem';
}

/** Options for {@link Sandboxes.list}. */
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
 * Sandbox operations against the Manager API. Accessed via
 * {@link DevBox.sandboxes}. Each create/connect returns a ready-to-use
 * {@link Sandbox} handle with a live envd connection.
 */
export class Sandboxes {
  readonly #transport: Transport;
  readonly #context: SandboxContext;

  constructor(transport: Transport, context: SandboxContext) {
    this.#transport = transport;
    this.#context = context;
  }

  /**
   * Creates a sandbox from a template (default "default") and returns its
   * handle with a live envd connection.
   */
  async create(template = 'default', options: CreateSandboxOptions = {}): Promise<Sandbox> {
    const payload = await this.#transport.request('POST', '/sandboxes', {
      json: createBody(template, options),
    });
    const [info, connection] = sandboxPayload(payload);
    return Sandbox.fromConnection(this.#transport, info, connection, this.#context);
  }

  /**
   * Connects to an existing sandbox (auto-resuming it when paused) and
   * returns its handle with fresh credentials.
   */
  async connect(sandboxId: string, options: ConnectSandboxOptions = {}): Promise<Sandbox> {
    const body: WireObject = { timeout: checkedTimeout(options.timeout ?? 300) };
    if (options.memory !== undefined) {
      body.memory = options.memory;
    }
    const payload = await this.#transport.request(
      'POST',
      `/sandboxes/${identifier(sandboxId)}/connect`,
      { json: body },
    );
    const [info, connection] = sandboxPayload(payload);
    return Sandbox.fromConnection(this.#transport, info, connection, this.#context);
  }

  /** Returns full details for a sandbox. */
  async get(sandboxId: string): Promise<SandboxInfo> {
    return parseSandboxInfo(
      objectValue(await this.#transport.request('GET', `/sandboxes/${identifier(sandboxId)}`)),
    );
  }

  /** Returns a filtered, paginated list of sandboxes. */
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

  /**
   * Returns the latest metrics sample for 1-100 sandboxes in one request
   * (Manager queries the collected time series; a sandbox never sampled
   * is simply absent from the result).
   */
  async metrics(sandboxIds: readonly string[]): Promise<Record<string, SandboxMetrics>> {
    const ids = [...new Set(sandboxIds.filter(Boolean))];
    if (ids.length < 1 || ids.length > 100)
      throw new RangeError("sandboxIds must contain between 1 and 100 unique IDs");
    const payload = objectValue(
      await this.#transport.request("GET", "/sandboxes/metrics", {
        params: { sandbox_ids: ids.join(",") },
      }),
    );
    const values = objectValue(payload.sandboxes ?? {});
    return Object.fromEntries(
      Object.entries(values).map(([id, value]) => [id, parseMetrics(objectValue(value))]),
    );
  }
}

/**
 * Handle of a single sandbox: cached info, connection credentials and the
 * data-plane namespaces (commands, files, pty, git, envd). Created by
 * {@link Sandboxes.create}/{@link Sandboxes.connect} or the static
 * {@link Sandbox.create}/{@link Sandbox.connect} shortcuts.
 */
export class Sandbox {
  readonly commands: Commands;
  readonly files: Filesystem;
  readonly pty: Pty;
  readonly git: Git;
  readonly envd: Envd;
  readonly #control: Transport;
  readonly #context: SandboxContext;
  #info: SandboxInfo;
  #connection: SandboxConnection;
  #gateway?: Transport;
  // In-flight /connect refresh promise: single-fights concurrent token
  // refreshes so parallel requests share one Manager call.
  #refreshInFlight?: Promise<void>;
  // Terminal-state flags: a closed or killed handle no longer owns its
  // transports, so data-plane and lifecycle entry points refuse to run
  // (and never silently rebuild a transport with a fresh Agent).
  #closed = false;
  #killed = false;

  private constructor(
    control: Transport,
    info: SandboxInfo,
    connection: SandboxConnection,
    context: SandboxContext,
  ) {
    this.#control = control;
    this.#info = info;
    this.#connection = connection;
    this.#context = context;
    this.commands = new Commands(() => this.#gatewayTransport());
    this.files = new Filesystem(() => this.#gatewayTransport());
    this.pty = new Pty(this.commands, () => this.#gatewayTransport());
    this.git = new Git(this.commands);
    this.envd = new Envd(() => this.#gatewayTransport());
  }

  /** @internal */
  static fromConnection(
    control: Transport,
    info: SandboxInfo,
    connection: SandboxConnection,
    context: SandboxContext,
  ): Sandbox {
    return new Sandbox(control, info, connection, context);
  }

  /**
   * Shortcut that creates a sandbox with its own control transport; pass
   * {@link DevBoxOptions} (eg. `apiKey`) alongside {@link CreateSandboxOptions}.
   */
  static async create(
    template = 'default',
    options: CreateSandboxOptions & DevBoxOptions = {},
  ): Promise<Sandbox> {
    const config = resolveConfig(options);
    const transport = controlTransport(config);
    try {
      const sandbox = await new Sandboxes(transport, contextFrom(config, true)).create(
        template,
        options,
      );
      return sandbox;
    } catch (error) {
      await transport.close();
      throw error;
    }
  }

  /**
   * Shortcut that connects to an existing sandbox with its own control
   * transport; pass {@link DevBoxOptions} (eg. `apiKey`) alongside
   * {@link ConnectSandboxOptions}.
   */
  static async connect(
    sandboxId: string,
    options: DevBoxOptions & ConnectSandboxOptions = {},
  ): Promise<Sandbox> {
    const config = resolveConfig(options);
    const transport = controlTransport(config);
    try {
      return await new Sandboxes(transport, contextFrom(config, true)).connect(sandboxId, {
        timeout: options.timeout,
        memory: options.memory,
      });
    } catch (error) {
      await transport.close();
      throw error;
    }
  }

  /** The sandbox ID of this handle. */
  get sandboxId(): string {
    return this.#info.sandboxId;
  }

  /** Cached sandbox info (fetched at create/connect; refreshed by {@link getInfo}). */
  get info(): SandboxInfo {
    return this.#info;
  }

  /** EnvD endpoint used by this handle, including any configured gateway override. */
  get envdUrl(): string {
    return gatewayUrl(this.#connection, this.#context.gatewayUrl);
  }

  /** Fetches fresh sandbox info from the Manager and updates the cache. */
  async getInfo(): Promise<SandboxInfo> {
    this.#ensureUsable();
    this.#info = parseSandboxInfo(
      objectValue(await this.#control.request('GET', `/sandboxes/${identifier(this.sandboxId)}`)),
    );
    return this.#info;
  }

  /**
   * Returns the historical metrics series of this sandbox, collected by the
   * platform every 5s. Both bounds are optional (Unix seconds or Date);
   * omitting `end` defaults to "now".
   */
  /** Returns the historical metrics series collected every 5 seconds.
   *
   * Both bounds are optional (Unix seconds or Date), aligned with e2b;
   * omitting them returns the full collected series. */
  async getMetrics(options: { start?: number | Date; end?: number | Date } = {}): Promise<SandboxMetrics[]> {
    const params: Record<string, number> = {};
    if (options.start !== undefined) {
      params.start = metricsTimestamp(options.start);
    }
    if (options.end !== undefined) {
      params.end = metricsTimestamp(options.end);
    }
    const payload = await this.#control.request(
      "GET",
      `/sandboxes/${identifier(this.sandboxId)}/metrics`,
      Object.keys(params).length > 0 ? { params } : {},
    );
    return objectItems(payload).map(parseMetrics);
  }

  /** Reports whether the sandbox is running; false when it no longer exists. */
  async isRunning(): Promise<boolean> {
    try {
      return (await this.getInfo()).state === SandboxState.Running;
    } catch (error) {
      if (!(error instanceof NotFoundError)) {
        throw error;
      }
      this.#info = { ...this.#info, state: SandboxState.Stopped };
      return false;
    }
  }

  /** Sets the sandbox time-to-live in seconds from now. */
  async setTimeout(timeout: number): Promise<void> {
    this.#ensureUsable();
    await this.#control.request('POST', `/sandboxes/${identifier(this.sandboxId)}/timeout`, {
      json: { timeout: checkedTimeout(timeout) },
    });
  }

  /** Extend expiration to at least now plus duration; never shorten it. */
  async refresh(duration = 300): Promise<void> {
    this.#ensureUsable();
    await this.#control.request('POST', `/sandboxes/${identifier(this.sandboxId)}/refreshes`, {
      json: { duration: checkedTimeout(duration) },
    });
  }

  /** Save memory and disk. Paused sandbox records do not expire in Manager. */
  async pause(options: PauseSandboxOptions = {}): Promise<void> {
    this.#ensureUsable();
    // Aligned with e2b: memory=false (or mode='filesystem') persists only the
    // filesystem; the sandbox cold-boots from disk on resume.
    if (options.mode !== undefined && options.mode !== 'full' && options.mode !== 'filesystem') {
      throw new RangeError('mode must be full or filesystem');
    }
    if (options.memory === false && options.mode === 'full') {
      throw new RangeError("memory=false requires mode='filesystem'");
    }
    const body: WireObject = {};
    if (options.memory !== undefined) {
      body.memory = options.memory;
    }
    if (options.mode !== undefined) {
      body.mode = options.mode;
    }
    await this.#control.request(
      'POST',
      `/sandboxes/${identifier(this.sandboxId)}/pause`,
      Object.keys(body).length > 0 ? { json: body } : {},
    );
    this.#info = { ...this.#info, state: SandboxState.Paused };
    await this.#closeGateway();
  }

  /** Resume this sandbox and replace the handle's previous connect token. */
  async resume(options: ConnectSandboxOptions = {}): Promise<this> {
    this.#ensureUsable();
    const body: WireObject = { timeout: checkedTimeout(options.timeout ?? 300) };
    if (options.memory !== undefined) {
      body.memory = options.memory;
    }
    const payload = await this.#control.request(
      'POST',
      `/sandboxes/${identifier(this.sandboxId)}/resume`,
      { json: body },
    );
    const [info, connection] = sandboxPayload(payload);
    await this.#closeGateway();
    this.#info = info;
    this.#connection = connection;
    return this;
  }

  /**
   * Kills the sandbox. Returns false (instead of throwing) when the sandbox
   * was already gone; closes the gateway transport either way. A gateway
   * close failure never overrides the kill result.
   */
  async kill(): Promise<boolean> {
    if (this.#killed) {
      return false;
    }
    if (this.#closed) {
      throw new ConflictError('sandbox handle has been closed');
    }
    try {
      await this.#control.request('DELETE', `/sandboxes/${identifier(this.sandboxId)}`);
    } catch (error) {
      if (
        !(error instanceof NotFoundError) &&
        !(error instanceof ConflictError && error.code === 'already_killed')
      ) {
        throw error;
      }
      this.#killed = true;
      this.#info = { ...this.#info, state: SandboxState.Stopped };
      return false;
    } finally {
      // Best-effort local teardown: a close failure must not override
      // kill()'s boolean return or mask the DELETE outcome, and the sandbox
      // is gone either way.
      try {
        await this.#closeGateway();
      } catch {
        // Ignore: the caller cares about the sandbox lifecycle result.
      }
    }
    this.#killed = true;
    this.#info = { ...this.#info, state: SandboxState.Stopped };
    return true;
  }

  /**
   * Releases the resources of this handle (gateway transport and, when the
   * handle owns it, the control transport). Does not stop the sandbox. The
   * handle is terminal afterwards: data-plane access throws.
   */
  async close(): Promise<void> {
    if (this.#closed) {
      return;
    }
    this.#closed = true;
    await this.#closeGateway();
    if (this.#context.ownsControl) {
      await this.#control.close();
    }
  }

  /**
   * Guards the handle's entry points: a closed or killed handle no longer
   * owns its transports, and silently rebuilding them (fresh Agent
   * included) would leak connections and keep data-plane traffic flowing
   * after the caller believes the handle is dead.
   */
  #ensureUsable(): void {
    if (this.#killed) {
      throw new ConflictError('sandbox has been killed');
    }
    if (this.#closed) {
      throw new ConflictError('sandbox handle has been closed');
    }
  }

  async #gatewayTransport(): Promise<Transport> {
    this.#ensureUsable();
    if (this.#info.state === SandboxState.Paused && !this.#info.lifecycle?.autoResume) {
      throw new ConflictError('sandbox is paused; call resume() or Sandbox.connect() first');
    }
    await this.#refreshConnectionIfNeeded();
    if (!this.#gateway) {
      const url = gatewayUrl(this.#connection, this.#context.gatewayUrl);
      if (!url) {
        throw new ProtocolError('sandbox response does not provide an EnvD endpoint');
      }
      if (url.replace(/^https:\/\//, '').endsWith('.sandbox.devbox.local')) {
        throw new ProtocolError('Manager returned a placeholder EnvD endpoint');
      }
      this.#gateway = new Transport(url, {
        headers: gatewayHeaders(this.#connection),
        timeoutMs: this.#context.requestTimeoutMs,
        dispatcher: this.#context.dispatcher,
        onResponse: (headers) => this.#handleRefreshedConnectToken(headers),
      });
    }
    return this.#gateway;
  }

  async #refreshConnectionIfNeeded(): Promise<void> {
    if (!tokenNeedsRefresh(this.#connection)) {
      return;
    }
    // Single-flight: concurrent callers share one /connect refresh instead
    // of stampeding the Manager with duplicate requests.
    this.#refreshInFlight ??= this.#doRefreshConnection().finally(() => {
      this.#refreshInFlight = undefined;
    });
    await this.#refreshInFlight;
  }

  async #doRefreshConnection(): Promise<void> {
    const oldUrl = gatewayUrl(this.#connection, this.#context.gatewayUrl);
    const payload = await this.#control.request(
      'POST',
      `/sandboxes/${identifier(this.sandboxId)}/connect`,
      { json: { resume: this.#info.lifecycle?.autoResume ?? false } },
    );
    const [info, connection] = sandboxPayload(payload);
    this.#info = info;
    this.#connection = connection;
    if (this.#gateway) {
      if (oldUrl === gatewayUrl(connection, this.#context.gatewayUrl)) {
        this.#gateway.updateHeaders(gatewayHeaders(connection));
      } else {
        await this.#closeGateway();
      }
    }
  }

  async #closeGateway(): Promise<void> {
    if (this.#gateway) {
      await this.#gateway.close();
    }
    this.#gateway = undefined;
  }

  #handleRefreshedConnectToken(headers: Headers): void {
    const connectToken = headers.get(CONNECT_TOKEN_REFRESHED_HEADER);
    if (!connectToken) {
      return;
    }
    const rawExpiration = headers.get(CONNECT_TOKEN_EXPIRATION_HEADER);
    if (rawExpiration === null) {
      throw new ProtocolError('gateway refreshed token without an expiration');
    }
    const tokenExpiration = Number(rawExpiration);
    if (!Number.isSafeInteger(tokenExpiration) || tokenExpiration <= 0) {
      throw new ProtocolError('gateway refreshed token expiration is invalid');
    }
    const envdAccessToken =
      this.#connection.envdAccessToken === this.#connection.connectToken
        ? connectToken
        : this.#connection.envdAccessToken;
    this.#connection = { ...this.#connection, connectToken, envdAccessToken, tokenExpiration };
    this.#gateway?.updateHeaders(gatewayHeaders(this.#connection));
  }
}

function gatewayUrl(connection: SandboxConnection, configuredUrl?: string): string {
  if (!configuredUrl) {
    return connection.domain;
  }
  if (configuredUrl.includes('{tunnel_id}') && !connection.tunnelId) {
    throw new ProtocolError('sandbox response does not provide a tunnel ID');
  }
  return configuredUrl.replaceAll('{tunnel_id}', connection.tunnelId).replaceAll('{port}', '49983');
}

function gatewayHeaders(connection: SandboxConnection): Record<string, string> {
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

function tokenNeedsRefresh(connection: SandboxConnection): boolean {
  return (
    connection.tokenExpiration !== undefined &&
    connection.tokenExpiration <= Math.floor(Date.now() / 1000) + TOKEN_REFRESH_WINDOW_SECONDS
  );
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
    const onTimeout = options.lifecycle.onTimeout ?? 'kill';
    if (options.lifecycle.autoResume && onTimeout !== 'pause') {
      throw new RangeError("lifecycle.autoResume requires onTimeout='pause'");
    }
    body.autoPause = onTimeout === 'pause';
    body.autoResume = { enabled: options.lifecycle.autoResume ?? false };
    body.lifecycle = { onTimeout, autoResume: options.lifecycle.autoResume ?? false };
  }
  if (options.buildId) {
    body.buildID = options.buildId;
  }
  if (options.autoPauseMemory !== undefined) {
    // Aligned with e2b: false persists only the filesystem and cannot be
    // combined with autoResume.
    if (
      options.autoPauseMemory === false &&
      options.lifecycle?.autoResume
    ) {
      throw new RangeError('autoPauseMemory=false cannot be combined with lifecycle.autoResume');
    }
    body.autoPauseMemory = options.autoPauseMemory;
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
  return body;
}

function sandboxPayload(value: unknown): [SandboxInfo, SandboxConnection] {
  const payload = objectValue(value);
  const info = parseSandboxInfo(payload);
  return [info, parseConnection(payload, info.sandboxId)];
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

function metricsTimestamp(value: number | Date): number {
  if (value instanceof Date) {
    const ms = value.getTime();
    if (!Number.isFinite(ms)) throw new TypeError("metrics timestamp is an invalid Date");
    return Math.floor(ms / 1000);
  }
  if (!Number.isFinite(value)) throw new TypeError("metrics timestamp must be a number or Date");
  return Math.floor(value);
}

export { contextFrom, controlTransport };
