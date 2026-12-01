/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { Buffer } from 'node:buffer';
import { CommandExitError, ConfigurationError, ProtocolError } from './errors.js';
import type { ConnectStream, Transport } from './internal/transport.js';
import { numberValue, objectValue, pick, pickOr, type WireObject } from './internal/wire.js';
import {
  type CommandResult,
  type OutputChunk,
  type ProcessInfo,
  type PtySize,
  parseProcessInfo,
} from './models.js';

const PROCESS = '/process.Process';
type TransportProvider = () => Promise<Transport>;
/** Callback receiving one decoded chunk of process output. */
export type OutputHandler = (value: string) => void | Promise<void>;

/** Options for {@link Commands.run}. */
export interface RunOptions {
  background?: boolean;
  envs?: Record<string, string>;
  cwd?: string;
  user?: string;
  stdin?: boolean;
  timeoutMs?: number | null;
  /** Cooperative cancellation of the start call and the event stream. */
  signal?: AbortSignal;
  onStdout?: OutputHandler;
  onStderr?: OutputHandler;
  check?: boolean;
}

/** Options for {@link CommandHandle.wait}. */
export interface WaitOptions {
  onStdout?: OutputHandler;
  onStderr?: OutputHandler;
  check?: boolean;
  /** Aborting closes the event stream and rejects the wait. */
  signal?: AbortSignal;
}

interface EventSource {
  iterator: AsyncIterator<WireObject>;
  close: () => void;
}

/**
 * Handle to a process started in the sandbox. Created by
 * `commands.run(..., { background: true })`, `commands.connect()` or
 * `pty.start()`. Consumes the process event stream until exit.
 */
export class CommandHandle {
  /** Process ID inside the sandbox. */
  readonly pid: number;
  readonly #commands: Commands;
  readonly #inputStream: 'stdin' | 'pty';
  readonly #reconnectTimeoutMs: number | null;
  #events?: EventSource;
  #result?: CommandResult;

  private constructor(
    pid: number,
    commands: Commands,
    events?: EventSource,
    inputStream: 'stdin' | 'pty' = 'stdin',
    reconnectTimeoutMs: number | null = 60_000,
  ) {
    this.pid = pid;
    this.#commands = commands;
    this.#events = events;
    this.#inputStream = inputStream;
    this.#reconnectTimeoutMs = reconnectTimeoutMs;
  }

  /** @internal */
  static fromProcess(
    pid: number,
    commands: Commands,
    events?: EventSource,
    inputStream: 'stdin' | 'pty' = 'stdin',
    reconnectTimeoutMs: number | null = 60_000,
  ): CommandHandle {
    return new CommandHandle(pid, commands, events, inputStream, reconnectTimeoutMs);
  }

  /** Wait for exit and collect output; throws on a nonzero exit unless check is false. */
  async wait(options: WaitOptions = {}): Promise<CommandResult> {
    if (!this.#result) {
      const events =
        this.#events ?? (await this.#commands.connectEvents(this.pid, this.#reconnectTimeoutMs));
      this.#events = undefined;
      const abort = options.signal;
      const onAbort = (): void => events.close();
      if (abort) {
        if (abort.aborted) {
          events.close();
        } else {
          abort.addEventListener('abort', onAbort, { once: true });
        }
      }
      try {
        this.#result = await collectEvents(
          events.iterator,
          this.pid,
          options.onStdout,
          options.onStderr,
        );
      } catch (error) {
        if (abort?.aborted) {
          throw new ProtocolError('wait aborted by signal', { cause: error });
        }
        throw error;
      } finally {
        abort?.removeEventListener('abort', onAbort);
        events.close();
      }
    }
    if ((options.check ?? true) && this.#result.exitCode !== 0) {
      throw new CommandExitError(this.#result);
    }
    return this.#result;
  }

  /** Write input to this process's stdin or terminal. */
  async sendStdin(data: string | Uint8Array): Promise<void> {
    this.#ensureActive();
    await this.#commands.sendInput(this.pid, data, this.#inputStream);
  }

  /** Send EOF to a non-PTY process. */
  async closeStdin(): Promise<void> {
    this.#ensureActive();
    await this.#commands.closeStdin(this.pid);
  }

  /** Delivers a signal to the process; only `SIGTERM` and `SIGKILL` are supported. */
  async sendSignal(signal: 'SIGTERM' | 'SIGKILL'): Promise<void> {
    this.#ensureActive();
    await this.#commands.sendSignal(this.pid, signal);
  }

  /** Force-kills the process (`SIGKILL`). */
  kill(): Promise<void> {
    return this.sendSignal('SIGKILL');
  }

  /** Close the local output stream without stopping the remote process. */
  disconnect(): void {
    this.#events?.close();
    this.#events = undefined;
  }

  #ensureActive(): void {
    if (this.#result) {
      throw new Error('process has already completed');
    }
  }
}

/**
 * Process operations against a sandbox: start commands, list processes and
 * deliver input/signals by PID. Accessed via {@link Sandbox.commands}.
 */
export class Commands {
  readonly #transport: TransportProvider;

  constructor(transport: TransportProvider) {
    this.#transport = transport;
  }

  /** Start a background command and return its process handle. */
  async run(command: string, options: RunOptions & { background: true }): Promise<CommandHandle>;
  /** Run a foreground command and return its output and exit code. */
  async run(command: string, options?: RunOptions & { background?: false }): Promise<CommandResult>;
  /** Run a command, returning a handle or result according to background. */
  async run(command: string, options: RunOptions): Promise<CommandResult | CommandHandle>;
  /** Implementation of the {@link Commands.run} overloads. */
  async run(command: string, options: RunOptions = {}): Promise<CommandResult | CommandHandle> {
    if (options.background && (options.onStdout || options.onStderr)) {
      throw new TypeError('background output callbacks belong on handle.wait()');
    }
    // No wall-clock cap by default: timeoutMs aborts the whole event stream,
    // so the old 60s default killed legitimate long-running commands at 60s
    // while the remote process kept going. Callers who want a bound pass an
    // explicit timeoutMs (null disables the cap).
    const handle = await this.start(commandBody(command, options), {
      timeoutMs: options.timeoutMs === undefined ? null : options.timeoutMs,
      user: options.user,
      signal: options.signal,
    });
    if (options.background) {
      return handle;
    }
    return handle.wait({
      onStdout: options.onStdout,
      onStderr: options.onStderr,
      check: options.check,
      signal: options.signal,
    });
  }

  /**
   * Subscribe to future output from an existing process without replaying
   * earlier output.
   */
  async connect(
    pid: number,
    options: { timeoutMs?: number | null; signal?: AbortSignal } = {},
  ): Promise<CommandHandle> {
    validatePid(pid);
    // Default to no stream timeout: a reconnect handle follows a long-running
    // process and must not be cut off by a wall-clock abort. Explicit
    // timeoutMs still caps the stream.
    const timeoutMs = options.timeoutMs === undefined ? null : options.timeoutMs;
    return CommandHandle.fromProcess(
      pid,
      this,
      await this.connectEvents(pid, timeoutMs, options.signal),
      'stdin',
      timeoutMs,
    );
  }

  /** Lists all processes in the sandbox with their command lines and state. */
  async list(): Promise<ProcessInfo[]> {
    const payload = objectValue(
      await (await this.#transport()).connectUnary(`${PROCESS}/List`, {}),
    );
    const processes = payload.processes ?? [];
    if (!Array.isArray(processes)) {
      throw new ProtocolError('process response is invalid');
    }
    return processes.map((item) => objectValue(item)).map(parseProcessInfo);
  }

  /** Writes data to the stdin of a running (non-PTY) process. */
  sendStdin(pid: number, data: string | Uint8Array): Promise<void> {
    return this.sendInput(pid, data, 'stdin');
  }

  /** Sends EOF to a running (non-PTY) process so it can finish consuming input. */
  async closeStdin(pid: number): Promise<void> {
    validatePid(pid);
    await (await this.#transport()).connectUnary(`${PROCESS}/CloseStdin`, { process: { pid } });
  }

  /** Delivers `SIGTERM` or `SIGKILL` to a running process. */
  async sendSignal(pid: number, signal: 'SIGTERM' | 'SIGKILL'): Promise<void> {
    validatePid(pid);
    await (await this.#transport()).connectUnary(`${PROCESS}/SendSignal`, {
      process: { pid },
      signal: `SIGNAL_${signal}`,
    });
  }

  /** @internal */
  async start(
    body: WireObject,
    options: {
      timeoutMs: number | null;
      user?: string;
      pty?: PtySize;
      inputStream?: 'stdin' | 'pty';
      signal?: AbortSignal;
    },
  ): Promise<CommandHandle> {
    const headers: Record<string, string> = { 'Keepalive-Ping-Interval': '50' };
    const user = options.user;
    if (user !== undefined) {
      const isBlank = !user || user !== user.trim();
      const hasSeparator = user.includes(':') || user.includes('\0');
      if (isBlank || hasSeparator) {
        throw new ConfigurationError('user must be a non-empty sandbox username');
      }
      headers.Authorization = `Basic ${Buffer.from(`${user}:`, 'utf8').toString('base64')}`;
    }
    const request = { ...body };
    if (options.pty) {
      if (options.pty.rows < 1 || options.pty.cols < 1) {
        throw new RangeError('PTY rows and cols must be positive');
      }
      request.pty = { size: { rows: options.pty.rows, cols: options.pty.cols } };
    }
    const transport = await this.#transport();
    const stream = transport.connectStream(
      `${PROCESS}/Start`,
      request,
      options.timeoutMs ?? undefined,
      headers,
      options.signal,
    );
    const events = eventSource(stream);
    try {
      const pid = await firstPid(events.iterator, 'start process');
      return CommandHandle.fromProcess(pid, this, events, options.inputStream, options.timeoutMs);
    } catch (error) {
      events.close();
      throw error;
    }
  }

  /** @internal */
  async connectEvents(
    pid: number,
    timeoutMs: number | null,
    signal?: AbortSignal,
  ): Promise<EventSource> {
    validatePid(pid);
    const stream = (await this.#transport()).connectStream(
      `${PROCESS}/Connect`,
      { process: { pid } },
      timeoutMs ?? undefined,
      { 'Keepalive-Ping-Interval': '50' },
      signal,
    );
    const events = eventSource(stream);
    try {
      if ((await firstPid(events.iterator, 'connect to process')) !== pid) {
        throw new ProtocolError('EnvD connected to an unexpected process');
      }
      return events;
    } catch (error) {
      events.close();
      throw error;
    }
  }

  /** @internal */
  async sendInput(pid: number, data: string | Uint8Array, stream: 'stdin' | 'pty'): Promise<void> {
    validatePid(pid);
    const bytes = typeof data === 'string' ? Buffer.from(data) : Buffer.from(data);
    await (await this.#transport()).connectUnary(`${PROCESS}/SendInput`, {
      process: { pid },
      input: { [stream]: bytes.toString('base64') },
    });
  }
}

function commandBody(command: string, options: RunOptions): WireObject {
  if (!command.trim()) {
    throw new TypeError('command must not be blank');
  }
  const process: WireObject = {
    cmd: '/bin/bash',
    args: ['-l', '-c', command],
    envs: { ...options.envs },
  };
  if (options.cwd) {
    process.cwd = options.cwd;
  }
  return { process, stdin: options.stdin ?? false };
}

function eventSource(stream: ConnectStream): EventSource {
  return { iterator: stream[Symbol.asyncIterator](), close: () => stream.close() };
}

async function firstPid(events: AsyncIterator<WireObject>, action: string): Promise<number> {
  const response = await events.next();
  if (response.done) {
    throw new ProtocolError(`EnvD did not ${action}`);
  }
  const event = objectValue(pick(response.value, 'event'));
  const start = objectValue(pick(event, 'start'));
  const pid = numberValue(pick(start, 'pid'));
  validatePid(pid);
  return pid;
}

/** Extracts decoded output chunks from a single Connect data frame. */
function extractChunks(
  data: Record<string, unknown>,
  stdoutDecoder: TextDecoder,
  stderrDecoder: TextDecoder,
): OutputChunk[] {
  const chunks: OutputChunk[] = [];
  for (const source of ['stdout', 'stderr', 'pty'] as const) {
    if (!(source in data)) {
      continue;
    }
    const target = source === 'pty' ? 'stdout' : source;
    const decoder = target === 'stdout' ? stdoutDecoder : stderrDecoder;
    const value = decoder.decode(decodeBase64(data[source]), { stream: true });
    if (value) {
      chunks.push({ stream: target, data: value });
    }
  }
  return chunks;
}

/** Dispatches decoded chunks to the output buffers and callbacks. */
async function dispatchChunks(
  chunks: OutputChunk[],
  stdout: string[],
  stderr: string[],
  onStdout?: OutputHandler,
  onStderr?: OutputHandler,
): Promise<void> {
  for (const chunk of chunks) {
    (chunk.stream === 'stdout' ? stdout : stderr).push(chunk.data);
    await (chunk.stream === 'stdout' ? onStdout?.(chunk.data) : onStderr?.(chunk.data));
  }
}

async function collectEvents(
  events: AsyncIterator<WireObject>,
  pid: number,
  onStdout?: OutputHandler,
  onStderr?: OutputHandler,
): Promise<CommandResult> {
  const stdout: string[] = [];
  const stderr: string[] = [];
  const stdoutDecoder = new TextDecoder('utf-8');
  const stderrDecoder = new TextDecoder('utf-8');
  let exitCode: number | undefined;

  while (true) {
    const next = await events.next();
    if (next.done) {
      break;
    }
    const event =
      next.value.event && typeof next.value.event === 'object'
        ? objectValue(next.value.event)
        : undefined;
    if (!event) {
      continue;
    }
    const data = event.data && typeof event.data === 'object' ? objectValue(event.data) : undefined;
    if (data) {
      const chunks = extractChunks(data, stdoutDecoder, stderrDecoder);
      await dispatchChunks(chunks, stdout, stderr, onStdout, onStderr);
    }
    if (event.end && typeof event.end === 'object') {
      const end = objectValue(event.end);
      exitCode = numberValue(pickOr(end, 0, 'exitCode', 'exit_code'));
    }
  }

  const stdoutTail = stdoutDecoder.decode();
  const stderrTail = stderrDecoder.decode();
  if (stdoutTail) {
    stdout.push(stdoutTail);
    await onStdout?.(stdoutTail);
  }
  if (stderrTail) {
    stderr.push(stderrTail);
    await onStderr?.(stderrTail);
  }
  if (exitCode === undefined) {
    throw new ProtocolError('command stream ended without an exit status');
  }
  return { exitCode, stdout: stdout.join(''), stderr: stderr.join(''), pid };
}

function decodeBase64(value: unknown): Uint8Array {
  const text = String(value);
  if (!/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/.test(text)) {
    throw new ProtocolError('EnvD returned invalid process output');
  }
  return Buffer.from(text, 'base64');
}

/** @internal */
export function validatePid(pid: number): void {
  if (!Number.isInteger(pid) || pid < 1) {
    throw new RangeError('pid must be a positive integer');
  }
}
