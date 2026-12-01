/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import { Buffer } from 'node:buffer';
import { CommandExitError, ProtocolError } from '../../errors.js';
import { numberValue, objectValue, pick, pickOr, type WireObject } from '../../internal/wire.js';
import type { CommandResult } from '../../models.js';
import type { Commands, EventSource, OutputHandler } from './index.js';
import { collectEvents } from './index.js';

export interface WaitOptions {
  onStdout?: OutputHandler;
  onStderr?: OutputHandler;
  check?: boolean;
  /** Aborting closes the event stream and rejects the wait. */
  signal?: AbortSignal;
}

/**
 * Handle to a process in the sandbox, created by background `run()`,
 * `connect()` or `pty.start()`; consumes the event stream until exit.
 */

export class CommandHandle {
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
    const result: CommandResult = this.#result;
    if ((options.check ?? true) && result.exitCode !== 0) {
      throw new CommandExitError(result);
    }
    return result;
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

/** @internal */
export function validatePid(pid: number): void {
  if (!Number.isInteger(pid) || pid < 1) {
    throw new RangeError('pid must be a positive integer');
  }
}
