/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { ConflictError, NotFoundError, ProtocolError } from '../errors.js';
import { checkSandboxHealth, Transport } from '../internal/transport.js';
import { checkedTimeout, identifier, objectItems, objectValue } from '../internal/wire.js';
import {
  parseMetrics,
  parseSandboxInfo,
  type SandboxConnection,
  type SandboxInfo,
  type SandboxMetrics,
  SandboxState,
} from '../models.js';
import { Commands } from './commands/index.js';
import { Pty } from './commands/pty.js';
import { Filesystem } from './filesystem/index.js';
import { Git } from './git/index.js';
import {
  type ConnectSandboxOptions,
  type CreateSandboxOptions,
  contextFrom,
  controlTransport,
  gatewayHeaders,
  gatewayUrl,
  type PauseSandboxOptions,
  type SandboxContext,
  Sandboxes,
  sandboxPayload,
  tokenNeedsRefresh,
} from './sandboxApi.js';

export type { SandboxContext };

import { type DevBoxOptions, resolveConfig } from '../connectionConfig.js';

const TOKEN_REFRESH_WINDOW_SECONDS = 300;
const CONNECT_TOKEN_REFRESHED_HEADER = 'X-Devbox-Connect-Token-Refreshed';
const CONNECT_TOKEN_EXPIRATION_HEADER = 'X-Devbox-Connect-Token-Expiration';

export type { PauseSandboxOptions } from './sandboxApi.js';

export class Sandbox {
  readonly commands: Commands;
  readonly files: Filesystem;
  readonly pty: Pty;
  readonly git: Git;
  readonly #control: Transport;
  readonly #context: SandboxContext;
  #info: SandboxInfo;
  #connection: SandboxConnection;
  #gateway?: Transport;
  // In-flight /connect refresh promise: single-fights concurrent token
  // refreshes so parallel requests share one Manager call.
  #refreshInFlight?: Promise<void>;
  // Terminal-state flags: a closed or killed handle no longer owns its
  // transports, so entry points refuse to run instead of rebuilding them.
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
   * Shortcut that creates a sandbox with its own control transport; accepts
   * `apiKey` alongside {@link CreateSandboxOptions}.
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
   * Shortcut that connects with its own control transport; accepts `apiKey`
   * alongside {@link ConnectSandboxOptions}.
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
      });
    } catch (error) {
      await transport.close();
      throw error;
    }
  }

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

  /** Fetches this sandbox's downsampled historical resource metrics. */
  async getMetrics(
    options: { start?: number | Date; end?: number | Date } = {},
  ): Promise<SandboxMetrics[]> {
    const params: Record<string, number> = {};
    if (options.start !== undefined) {
      params.start = metricsTimestamp(options.start);
    }
    if (options.end !== undefined) {
      params.end = metricsTimestamp(options.end);
    }
    const payload = await this.#control.request(
      'GET',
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
    if (options.memory === false || options.mode === 'filesystem') {
      throw new RangeError('Only full memory snapshots are supported');
    }
    if (options.memory !== undefined && typeof options.memory !== 'boolean') {
      throw new TypeError('memory must be a boolean');
    }
    if (options.mode !== undefined && options.mode !== 'full') {
      throw new RangeError('mode must be full');
    }
    await this.#control.request('POST', `/sandboxes/${identifier(this.sandboxId)}/pause`, {
      json:
        options.memory !== undefined || options.mode !== undefined ? { memory: true } : undefined,
    });
    this.#info = { ...this.#info, state: SandboxState.Paused };
    await this.#closeGateway();
  }

  /** Resume this sandbox and replace the handle's previous connect token. */
  async resume(options: ConnectSandboxOptions = {}): Promise<this> {
    this.#ensureUsable();
    const payload = await this.#control.request(
      'POST',
      `/sandboxes/${identifier(this.sandboxId)}/resume`,
      {
        json: { timeout: checkedTimeout(options.timeout ?? 300) },
      },
    );
    const [info, connection] = sandboxPayload(payload);
    await this.#closeGateway();
    this.#info = info;
    this.#connection = connection;
    return this;
  }

  /**
   * Kills the sandbox. Returns false (instead of throwing) when it was already
   * gone; a gateway close failure never overrides the DELETE outcome.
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
      // Best-effort local teardown: a close failure must not override the
      // kill() return or mask the DELETE outcome.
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
   * Releases this handle's transports (the control one only when the handle
   * owns it); does not stop the sandbox, and the handle is terminal afterwards.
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
   * Guards entry points: a closed or killed handle no longer owns its
   * transports, and rebuilding them would leak connections.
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
        // Data-plane error classifier: the probe reads the live gateway
        // transport off this handle, so it never fires before construction
        // completes. Manager control transports get no probe.
        errorProbe: () => {
          const gateway = this.#gateway;
          return gateway ? checkSandboxHealth(gateway) : Promise.resolve(undefined);
        },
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

export type {
  ConnectSandboxOptions,
  CreateSandboxOptions,
  ListSandboxesOptions,
} from './sandboxApi.js';

export { Sandboxes };

function metricsTimestamp(value: number | Date): number {
  if (value instanceof Date) {
    const ms = value.getTime();
    if (!Number.isFinite(ms)) {
      throw new TypeError('metrics timestamp is an invalid Date');
    }
    return Math.floor(ms / 1000);
  }
  if (!Number.isFinite(value)) {
    throw new TypeError('metrics timestamp must be a number or Date');
  }
  return Math.floor(value);
}
