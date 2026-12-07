/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { Agent, type BodyInit, type Dispatcher, fetch } from 'undici';
import {
  AuthenticationError,
  ConflictError,
  DevBoxError,
  type DevBoxErrorOptions,
  type ErrorDetail,
  NotFoundError,
  PermissionDeniedError,
  ProtocolError,
  RateLimitError,
  RequestTimeoutError,
  ServiceUnavailableError,
  ValidationError,
} from '../errors.js';
import { VERSION } from '../version.js';
import { objectValue, optionalString, type WireObject } from './wire.js';

// Retry count aligned with e2b's default 3 retries (PR #1998).
const RETRY_COUNT = 3;
// Exponential backoff with jitter, aligned with e2b: 100ms doubling to 10s.
const BACKOFF_BASE_MS = 100;
const BACKOFF_MAX_MS = 10_000;
const BACKOFF_JITTER_MIN = 0.5;
// Statuses retried when the response carries no ``Should-Retry`` header
// (e.g. errors from a load balancer in front of the service).
const RETRYABLE_STATUSES = new Set([429, 502, 503, 504]);
const MAX_RETRY_AFTER_SECONDS = 2_147_483;
// Total wall-clock budget for the retry loop, aligned with e2b (60s).
const RETRY_BUDGET_MS = 60_000;
type FetchResponse = Awaited<ReturnType<typeof fetch>>;

/**
 * Delay before retrying a failed response, or undefined when it must not be
 * retried. A present ``Should-Retry`` header is authoritative, including an
 * explicit ``false``; without it only 429/502/503/504 are retried.
 * ``Retry-After`` seconds win over the backoff table.
 */
function responseRetryDelay(response: FetchResponse, attempt: number): number | undefined {
  const shouldRetry = response.headers.get('Should-Retry');
  if (shouldRetry === null) {
    if (!RETRYABLE_STATUSES.has(response.status)) {
      return undefined;
    }
  } else if (shouldRetry.trim().toLowerCase() !== 'true') {
    return undefined;
  }

  const retryAfter = response.headers.get('Retry-After');
  if (retryAfter !== null && /^\d+$/.test(retryAfter.trim())) {
    const seconds = Number(retryAfter.trim());
    if (Number.isSafeInteger(seconds) && seconds <= MAX_RETRY_AFTER_SECONDS) {
      return seconds * 1000;
    }
  }
  return backoffMs(attempt);
}

function backoffMs(attempt: number): number {
  const backoff = Math.min(BACKOFF_BASE_MS * 2 ** attempt, BACKOFF_MAX_MS);
  return backoff * (BACKOFF_JITTER_MIN + Math.random() * (1 - BACKOFF_JITTER_MIN));
}

export type QueryValue = string | number | boolean | null | undefined;
export type Query = Record<string, QueryValue>;

export interface RequestOptions {
  json?: unknown;
  body?: Uint8Array | ReadableStream<Uint8Array>;
  params?: Query;
  headers?: Record<string, string>;
  /** Cooperative cancellation: aborted while the request or stream is in flight. */
  signal?: AbortSignal;
}

interface ResponseValue<T> {
  body: T;
  headers: FetchResponse['headers'];
}

export class ConnectStream implements AsyncIterable<WireObject> {
  readonly #controller = new AbortController();
  readonly #open: () => Promise<FetchResponse>;
  readonly #onClose: () => void;
  #closed = false;

  constructor(open: () => Promise<FetchResponse>, onClose: () => void = (): void => {}) {
    this.#open = open;
    this.#onClose = onClose;
  }

  close(): void {
    if (!this.#closed) {
      this.#closed = true;
      this.#controller.abort();
      this.#onClose();
    }
  }

  async *[Symbol.asyncIterator](): AsyncIterator<WireObject> {
    if (this.#closed) {
      return;
    }
    try {
      yield* this.#read();
    } finally {
      this.close();
    }
  }

  async *#read(): AsyncGenerator<WireObject> {
    const response = await this.#openWithSignal();
    const contentType = response.headers.get('content-type')?.split(';', 1)[0]?.toLowerCase();
    if (contentType !== 'application/connect+json') {
      await response.body?.cancel();
      throw new ProtocolError('EnvD returned an invalid Connect content type');
    }
    if (!response.body) {
      throw new ProtocolError('EnvD returned an empty Connect stream');
    }

    const decoder = new ConnectDecoder();
    const reader = response.body.getReader();
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) {
          break;
        }
        for (const event of decoder.feed(value)) {
          yield event;
        }
      }
      decoder.finish();
    } catch (error) {
      if (this.#closed && isAbort(error)) {
        return;
      }
      throw mapTransportError(error);
    } finally {
      try {
        await reader.cancel();
      } catch {
        // The body may already be aborted or errored; preserve the original failure.
      } finally {
        reader.releaseLock();
      }
    }
  }

  async #openWithSignal(): Promise<FetchResponse> {
    try {
      return await this.#open();
    } catch (error) {
      if (this.#closed && isAbort(error)) {
        throw new RequestTimeoutError('stream was closed');
      }
      throw mapTransportError(error);
    }
  }

  get signal(): AbortSignal {
    return this.#controller.signal;
  }
}

/**
 * Internal data-plane health probe, aligned with e2b's module-private
 * `checkSandboxHealth`: true on 2xx; false on 404 or 502 (the gateway/envd
 * reports the sandbox deleted, stopped or gone); undefined for any other
 * unexpected status; rejects on transport failures (5s probe timeout), so a
 * broken probe surfaces as "the health probe also failed".
 */
export async function checkSandboxHealth(
  transport: Pick<Transport, 'requestRaw'>,
): Promise<boolean | undefined> {
  let response: Awaited<ReturnType<typeof fetch>>;
  try {
    response = await transport.requestRaw('GET', '/health', {
      signal: AbortSignal.timeout(5_000),
    });
  } catch (error) {
    // requestRaw validates and maps non-2xx responses to DevBoxError; recover
    // the status for classification. Transport failures still reject.
    if (!(error instanceof DevBoxError)) {
      throw error;
    }
    return error.statusCode === 404 || error.statusCode === GATEWAY_SANDBOX_GONE_STATUS
      ? false
      : undefined;
  }
  if (response.status === 404 || response.status === GATEWAY_SANDBOX_GONE_STATUS) {
    return false;
  }
  if (response.ok) {
    return true;
  }
  return undefined;
}

export class Transport {
  readonly #baseUrl: string;
  readonly #headers: Record<string, string>;
  readonly #timeoutMs: number;
  readonly #dispatcher: Dispatcher;
  readonly #ownsDispatcher: boolean;
  readonly #onResponse?: (headers: FetchResponse['headers']) => void;
  readonly #errorProbe?: () => Promise<boolean | undefined>;
  // Recursion guard: the probe's own /health request goes through #send, and
  // a failing probe must not re-trigger the classifier.
  #probing = false;
  readonly #streams = new Set<ConnectStream>();

  constructor(
    baseUrl: string,
    options: {
      headers?: Record<string, string>;
      timeoutMs?: number;
      dispatcher?: Dispatcher;
      onResponse?: (headers: FetchResponse['headers']) => void;
      /** Data-plane error classifier, aligned with e2b's checkHealth injection:
       * invoked after connection-level failures to distinguish a gone sandbox
       * from a transient network issue. Only wired on data-plane transports. */
      errorProbe?: () => Promise<boolean | undefined>;
    } = {},
  ) {
    this.#baseUrl = baseUrl.replace(/\/$/, '');
    this.#headers = { 'User-Agent': `devbox-js-sdk/${VERSION}`, ...options.headers };
    this.#timeoutMs = options.timeoutMs ?? 30_000;
    this.#dispatcher = options.dispatcher ?? new Agent();
    this.#ownsDispatcher = !options.dispatcher;
    this.#onResponse = options.onResponse;
    this.#errorProbe = options.errorProbe;
  }

  async request<T = unknown>(
    method: string,
    path: string,
    options: RequestOptions = {},
  ): Promise<T> {
    return (await this.requestWithHeaders<T>(method, path, options)).body;
  }

  async requestWithHeaders<T = unknown>(
    method: string,
    path: string,
    options: RequestOptions = {},
  ): Promise<ResponseValue<T>> {
    try {
      const response = await this.#send(method, path, options);
      return { body: (await responseBody(response)) as T, headers: response.headers };
    } catch (error) {
      throw mapTransportError(error);
    }
  }

  /** Sends a request and returns the raw, unread response for streaming consumption. */
  async requestRaw(
    method: string,
    path: string,
    options: RequestOptions = {},
  ): Promise<FetchResponse> {
    try {
      return await this.#send(method, path, options);
    } catch (error) {
      throw mapTransportError(error);
    }
  }

  async requestBytes(
    method: string,
    path: string,
    options: RequestOptions = {},
  ): Promise<Uint8Array> {
    try {
      const response = await this.#send(method, path, options);
      return new Uint8Array(await response.arrayBuffer());
    } catch (error) {
      throw mapTransportError(error);
    }
  }

  connectUnary<T = unknown>(path: string, body: unknown): Promise<T> {
    return this.request('POST', path, {
      json: body,
      headers: { 'Connect-Protocol-Version': '1', 'Content-Type': 'application/json' },
    });
  }

  connectStream(
    path: string,
    body: unknown,
    timeoutMs?: number,
    extraHeaders: Record<string, string> = {},
    signal?: AbortSignal,
  ): ConnectStream {
    const stream = new ConnectStream(
      async () => {
        const normalizedTimeout = normalizeStreamTimeout(timeoutMs);
        const headers: Record<string, string> = {
          ...this.#headers,
          'Connect-Protocol-Version': '1',
          'Content-Type': 'application/connect+json',
          ...extraHeaders,
        };
        if (normalizedTimeout !== undefined) {
          headers['Connect-Timeout-Ms'] = String(normalizedTimeout);
        }

        const signals: AbortSignal[] = [stream.signal];
        if (normalizedTimeout !== undefined) {
          signals.push(AbortSignal.timeout(normalizedTimeout));
        }
        if (signal) {
          signals.push(signal);
        }
        const response = await fetch(this.#url(path), {
          method: 'POST',
          headers,
          body: connectFrame(body),
          redirect: 'manual',
          signal: AbortSignal.any(signals),
          dispatcher: this.#dispatcher,
        });
        this.#onResponse?.(response.headers);
        await validateResponse(response);
        return response;
      },
      () => this.#streams.delete(stream),
    );
    this.#streams.add(stream);
    return stream;
  }

  async close(): Promise<void> {
    for (const stream of this.#streams) {
      stream.close();
    }
    if (this.#ownsDispatcher && 'close' in this.#dispatcher) {
      await this.#dispatcher.close();
    }
  }

  updateHeaders(headers: Record<string, string>): void {
    Object.assign(this.#headers, headers);
  }

  async #send(method: string, path: string, options: RequestOptions): Promise<FetchResponse> {
    // A consumed stream body cannot be replayed, so streaming requests
    // opt out of the connection-error retry loop.
    const replayable = !(options.body instanceof ReadableStream);
    const started = Date.now();
    const signals: AbortSignal[] = [];
    if (options.signal) {
      signals.push(options.signal);
    }
    signals.push(AbortSignal.timeout(this.#timeoutMs));
    const mergedSignal = AbortSignal.any(signals);
    for (let attempt = 0; ; attempt += 1) {
      try {
        const headers = { ...this.#headers, ...options.headers };
        let body: Uint8Array | string | ReadableStream<Uint8Array> | undefined;
        if (options.json !== undefined) {
          headers['Content-Type'] ??= 'application/json';
          body = JSON.stringify(options.json);
        } else {
          body = options.body;
        }
        const response = await fetch(this.#url(path, options.params), {
          method,
          headers,
          body: body as unknown as BodyInit,
          redirect: 'manual',
          signal: mergedSignal,
          dispatcher: this.#dispatcher,
          ...(body instanceof ReadableStream ? { duplex: 'half' as const } : {}),
        });
        this.#onResponse?.(response.headers);
        try {
          await validateResponse(response);
        } catch (error) {
          // Server-driven retries: a ``Should-Retry: true`` response (e.g. a
          // 409 idempotency_in_progress on sandbox create) and 429/502/503/504
          // without the header are retried with the server's Retry-After or
          // the backoff table. The failed body is released before sleeping.
          const delay = responseRetryDelay(response, attempt);
          if (
            replayable &&
            delay !== undefined &&
            attempt < RETRY_COUNT &&
            !mergedSignal.aborted &&
            // A retry is skipped when its wait would eat the remaining
            // budget (e2b-aligned deadline clamp).
            Date.now() + delay - started < RETRY_BUDGET_MS
          ) {
            void response.body?.cancel().catch(() => {});
            await sleep(delay);
            continue;
          }
          throw error;
        }
        return response;
      } catch (error) {
        if (
          replayable &&
          isConnectionError(error) &&
          attempt < RETRY_COUNT &&
          Date.now() + backoffMs(attempt) - started < RETRY_BUDGET_MS
        ) {
          await sleep(backoffMs(attempt));
          continue;
        }
        if (
          this.#errorProbe &&
          !this.#probing &&
          (isConnectionError(error) ||
            (error instanceof DevBoxError &&
              typeof error.statusCode === 'number' &&
              error.statusCode >= 500))
        ) {
          // e2b-aligned classification: on an ambiguous data-plane failure
          // (connection refused, uncertain 5xx) probe /health once to tell a
          // gone sandbox apart from a transient network issue.
          this.#probing = true;
          try {
            let verdict: boolean | undefined;
            try {
              verdict = await this.#errorProbe();
            } catch (probeError) {
              const probeDetail =
                probeError instanceof Error ? probeError.message : String(probeError);
              throw this.#classify(`the health probe also failed (${probeDetail})`, error);
            }
            if (verdict === false) {
              throw this.#classify(
                'the health probe reports the sandbox is gone; recreate or resume it',
                error,
              );
            }
            if (verdict === true) {
              throw this.#classify(
                'the health probe reports the sandbox is alive (likely a transient envd/proxy issue)',
                error,
              );
            }
          } finally {
            this.#probing = false;
          }
        }
        throw mapTransportError(error);
      }
    }
  }

  #url(path: string, params?: Query): string {
    const url = new URL(path, `${this.#baseUrl}/`);
    for (const [key, value] of Object.entries(params ?? {})) {
      if (value !== undefined && value !== null) {
        url.searchParams.set(key, String(value));
      }
    }
    return url.toString();
  }

  /**
   * Appends the probe verdict to the mapped transport error's message: the
   * type mapping rules stay untouched (DevBoxError passes through unchanged)
   * and the cause chain is preserved, so the probe never masks the failure.
   */
  #classify(probeLine: string, original: unknown): Error {
    const mapped = mapTransportError(original);
    mapped.message = `${mapped.message} - ${probeLine}`;
    return mapped;
  }
}

const MAX_FRAME_BYTES = 16 * 1024 * 1024;

/** Status the gateway answers when the sandbox behind it is gone (killed, paused or expired). */
const GATEWAY_SANDBOX_GONE_STATUS = 502;

export class ConnectDecoder {
  #buffer: Uint8Array<ArrayBufferLike> = new Uint8Array();
  #ended = false;

  feed(chunk: Uint8Array<ArrayBufferLike>): WireObject[] {
    if (this.#ended && chunk.length > 0) {
      throw new ProtocolError('EnvD sent data after the Connect stream ended');
    }
    this.#buffer = concat(this.#buffer, chunk);
    const events: WireObject[] = [];

    while (this.#buffer.length >= 5) {
      const flags = this.#buffer[0] ?? 0;
      const size = new DataView(this.#buffer.buffer, this.#buffer.byteOffset + 1, 4).getUint32(0);
      if (size > MAX_FRAME_BYTES) {
        // A larger advertised size would buffer up to 4 GiB before one frame
        // completes; treat it as a broken or hostile EnvD.
        throw new ProtocolError(
          `EnvD frame size ${size} exceeds the ${MAX_FRAME_BYTES}-byte limit`,
        );
      }
      if (this.#buffer.length < size + 5) {
        break;
      }
      const data = this.#buffer.slice(5, size + 5);
      this.#buffer = this.#buffer.slice(size + 5);
      if ((flags & 1) !== 0) {
        throw new ProtocolError('compressed Connect messages are not supported');
      }
      const payload = decodeObject(data);
      if ((flags & 2) !== 0) {
        this.#ended = true;
        if (payload.error && typeof payload.error === 'object') {
          raiseConnectError(objectValue(payload.error));
        }
        if (this.#buffer.length > 0) {
          throw new ProtocolError('EnvD sent data after the Connect stream ended');
        }
        break;
      }
      events.push(payload);
    }
    return events;
  }

  finish(): void {
    if (this.#buffer.length > 0) {
      throw new ProtocolError('EnvD returned a truncated Connect stream');
    }
    if (!this.#ended) {
      throw new ProtocolError('EnvD closed the Connect stream without a trailer');
    }
  }
}

async function validateResponse(response: FetchResponse): Promise<void> {
  if (response.status >= 300 && response.status < 400) {
    await response.body?.cancel();
    throw new ProtocolError('DevBox service returned an unexpected redirect');
  }
  if (!response.ok) {
    await raiseForResponse(response);
  }
}

async function responseBody(response: FetchResponse): Promise<unknown> {
  if (response.status === 204) {
    return undefined;
  }
  const text = await response.text();
  if (!text) {
    return undefined;
  }
  try {
    return JSON.parse(text);
  } catch (cause) {
    throw new ProtocolError('DevBox returned invalid JSON', { cause });
  }
}

async function raiseForResponse(response: FetchResponse): Promise<never> {
  let payload: WireObject = {};
  try {
    payload = objectValue(await response.json());
  } catch {
    // Some gateways return an empty or plain-text error response.
  }
  const raw = payload.error;
  const error = raw && typeof raw === 'object' ? objectValue(raw) : payload;
  const message = String(
    error.message ?? error.error_message ?? `request failed with status ${response.status}`,
  );
  const code = String(error.error_code ?? error.error ?? error.code ?? response.status);
  const details = errorDetails(error.details);
  const options: DevBoxErrorOptions = {
    code,
    statusCode: response.status,
    target: optionalString(error.target),
    details,
    requestId: response.headers.get('x-request-id') ?? undefined,
    retryAfter: retryAfter(response.headers.get('retry-after')),
  };
  const ErrorType = errorType(response.status);
  throw new ErrorType(message, options);
}

// Map.get, not an object literal: a server-controlled code would otherwise
// inherit Object.prototype members and corrupt the error mapping.
const CONNECT_ERROR_TYPES = new Map<string, [number, typeof DevBoxError]>([
  ['invalid_argument', [400, ValidationError]],
  ['out_of_range', [400, ValidationError]],
  ['unauthenticated', [401, AuthenticationError]],
  ['permission_denied', [403, PermissionDeniedError]],
  ['not_found', [404, NotFoundError]],
  ['already_exists', [409, ConflictError]],
  ['aborted', [409, ConflictError]],
  ['resource_exhausted', [429, RateLimitError]],
  ['deadline_exceeded', [408, RequestTimeoutError]],
  ['unavailable', [503, ServiceUnavailableError]],
  ['internal', [500, ServiceUnavailableError]],
]);

function raiseConnectError(error: WireObject): never {
  const code = String(error.code ?? 'unknown');
  const message = String(error.message ?? 'EnvD request failed');
  const [statusCode, ErrorType] = CONNECT_ERROR_TYPES.get(code) ?? [undefined, DevBoxError];
  throw new ErrorType(message, { code, statusCode });
}

function errorType(status: number): typeof DevBoxError {
  if (status >= 500) {
    return ServiceUnavailableError;
  }
  return (
    {
      400: ValidationError,
      401: AuthenticationError,
      403: PermissionDeniedError,
      404: NotFoundError,
      408: RequestTimeoutError,
      409: ConflictError,
      422: ValidationError,
      429: RateLimitError,
    }[status] ?? DevBoxError
  );
}

function errorDetails(value: unknown): ErrorDetail[] {
  if (!Array.isArray(value)) {
    return [];
  }
  return value.flatMap((item) => {
    if (!item || typeof item !== 'object' || Array.isArray(item)) {
      return [];
    }
    const detail = item as WireObject;
    return [
      {
        code: String(detail.code ?? ''),
        message: String(detail.message ?? ''),
        target: optionalString(detail.target),
      },
    ];
  });
}

function retryAfter(value: string | null): number | undefined {
  if (!value) {
    return undefined;
  }
  const seconds = Number(value);
  if (Number.isFinite(seconds)) {
    return seconds;
  }
  const date = Date.parse(value);
  return Number.isNaN(date) ? undefined : Math.max(0, (date - Date.now()) / 1000);
}

function connectFrame(value: unknown): Uint8Array {
  const data = new TextEncoder().encode(JSON.stringify(value));
  const frame = new Uint8Array(data.length + 5);
  new DataView(frame.buffer).setUint32(1, data.length);
  frame.set(data, 5);
  return frame;
}

function decodeObject(value: Uint8Array): WireObject {
  try {
    return objectValue(
      JSON.parse(new TextDecoder().decode(value)),
      'EnvD returned an invalid Connect message',
    );
  } catch (error) {
    if (error instanceof DevBoxError) {
      throw error;
    }
    throw new ProtocolError('EnvD returned invalid Connect JSON', { cause: error });
  }
}

function normalizeStreamTimeout(value?: number): number | undefined {
  if (value === undefined || value === 0) {
    return undefined;
  }
  if (value < 0) {
    throw new RangeError('timeoutMs must be non-negative');
  }
  return Math.max(1, Math.round(value));
}

function mapTransportError(error: unknown): Error {
  if (error instanceof DevBoxError) {
    return error;
  }
  if (isAbort(error)) {
    return new RequestTimeoutError('request timed out', { cause: error });
  }
  if (error instanceof Error) {
    const detail = error.cause instanceof Error ? error.cause.message : error.message;
    return new ServiceUnavailableError(`DevBox transport failed (${error.name}): ${detail}`, {
      cause: error,
    });
  }
  return new ServiceUnavailableError('unable to reach DevBox service');
}

function isAbort(error: unknown): boolean {
  return error instanceof Error && (error.name === 'AbortError' || error.name === 'TimeoutError');
}

function isConnectionError(error: unknown): boolean {
  if (!(error instanceof TypeError)) {
    return false;
  }
  const cause = error.cause as NodeJS.ErrnoException | undefined;
  return ['ECONNREFUSED', 'ENOTFOUND', 'EAI_AGAIN'].includes(cause?.code ?? '');
}

function concat(left: Uint8Array, right: Uint8Array): Uint8Array {
  const result = new Uint8Array(left.length + right.length);
  result.set(left);
  result.set(right, left.length);
  return result;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
