/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 *
 * Streaming / concurrency scenario tests: frame-splitting decoder, the
 * single-flight credential refresh, and kill terminal semantics.
 */

import { Buffer } from 'node:buffer';
import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it } from 'vitest';
import { Commands } from '../src/commands.js';
import { ConnectDecoder } from '../src/internal/transport.js';
import { Sandbox, type SandboxContext } from '../src/sandbox.js';
import { Transport } from '../src/internal/transport.js';
import { connectBody, mockAgent, sandboxResponse } from './helpers.js';

const BASE = 'https://runtime.example.test';
const FRESH_EXPIRATION = Math.floor(Date.now() / 1000) + 3600;
const EXPIRED_EXPIRATION = Math.floor(Date.now() / 1000) - 10;

function okStreamBody(): Buffer {
  return connectBody(
    { value: { event: { start: { pid: 7 } } } },
    { value: { event: { end: { exitCode: 0 } } } },
    { value: {}, trailer: true },
  );
}

function freshPayload(): string {
  return JSON.stringify({ ...sandboxResponse, tokenExpiration: FRESH_EXPIRATION });
}

describe('streaming / concurrency scenarios', () => {
  let agent: MockAgent | undefined;
  afterEach(async () => {
    await agent?.close();
    agent = undefined;
  });

  it('decoder reassembles a frame delivered across arbitrary chunk boundaries', () => {
    const full = connectBody(
      { value: { event: { start: { pid: 7 } } } },
      { value: { event: { end: { exitCode: 0 } } } },
      { value: {}, trailer: true },
    );
    const decoder = new ConnectDecoder();
    const events = [
      ...decoder.feed(full.subarray(0, 2)),
      ...decoder.feed(full.subarray(2, 17)),
      ...decoder.feed(full.subarray(17, 40)),
      ...decoder.feed(full.subarray(40)),
    ];
    // Frames only complete as their bytes arrive: the start event decodes
    // from the final chunk, and the trailer (the Connect end-of-stream
    // marker) terminates the stream without being emitted as an event.
    expect(events).toHaveLength(2);
    expect(events[0]).toEqual({ event: { start: { pid: 7 } } });
    expect(events[1]).toEqual({ event: { end: { exitCode: 0 } } });
  });

  it('single-flight: concurrent calls share one credential refresh', async () => {
    agent = mockAgent();
    let refreshCalls = 0;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes/sbx-1/connect', method: 'POST' })
      .reply(() => {
        refreshCalls += 1;
        return {
          statusCode: 200,
          data: freshPayload(),
          responseOptions: { headers: { 'Content-Type': 'application/json' } },
        };
      })
      .times(1);
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply(() => ({
        statusCode: 200,
        data: okStreamBody(),
        responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
      }))
      .times(2);
    const control = new Transport(BASE, { dispatcher: agent });
    const context: SandboxContext = { requestTimeoutMs: 30_000, dispatcher: agent };
    const sandbox = Sandbox.fromConnection(
      control,
      { sandboxId: 'sbx-1', templateId: 'default', state: 'running', metadata: {} },
      {
        sandboxId: 'sbx-1',
        domain: BASE,
        tunnelId: 't-1',
        connectToken: 'stale-token',
        tokenExpiration: EXPIRED_EXPIRATION,
      },
      context,
    );
    const [a, b] = await Promise.all([
      sandbox.commands.run('echo one'),
      sandbox.commands.run('echo two'),
    ]);
    expect(a.exitCode).toBe(0);
    expect(b.exitCode).toBe(0);
    // Both concurrent starters shared one /connect refresh:
    expect(refreshCalls).toBe(1);
  });

  it('kill is terminal: a second kill reports false without another DELETE', async () => {
    agent = mockAgent();
    let deletes = 0;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes/sbx-1', method: 'DELETE' })
      .reply(() => {
        deletes += 1;
        return { statusCode: 204, data: '' };
      })
      .times(1);
    const control = new Transport(BASE, { dispatcher: agent });
    const sandbox = Sandbox.fromConnection(
      control,
      { sandboxId: 'sbx-1', templateId: 'default', state: 'running', metadata: {} },
      {
        sandboxId: 'sbx-1',
        domain: BASE,
        tunnelId: 't-1',
        connectToken: 'token',
        tokenExpiration: FRESH_EXPIRATION,
      },
      { requestTimeoutMs: 30_000 },
    );
    await expect(sandbox.kill()).resolves.toBe(true);
    await expect(sandbox.kill()).resolves.toBe(false);
    expect(deletes).toBe(1);
  });

  it('a pre-aborted signal cancels the stream connection', async () => {
    agent = mockAgent();
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Connect', method: 'POST' })
      .reply(() => ({
        statusCode: 200,
        data: connectBody({ value: { event: { start: { pid: 7 } } } }),
        responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
      }));
    const commands = new Commands(async () => new Transport(BASE, { dispatcher: agent }));
    const controller = new AbortController();
    controller.abort();
    await expect(commands.connect(7, { signal: controller.signal })).rejects.toThrow();
  });

  it('wait() aborts and rejects when the signal fires on a consumed stream', async () => {
    agent = mockAgent();
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Connect', method: 'POST' })
      .reply(() => ({
        statusCode: 200,
        data: connectBody({ value: { event: { start: { pid: 7 } } } }),
        responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
      }));
    const commands = new Commands(async () => new Transport(BASE, { dispatcher: agent }));
    const controller = new AbortController();
    const handle = await commands.connect(7);
    controller.abort();
    await expect(handle.wait({ signal: controller.signal })).rejects.toThrow(
      'wait aborted by signal',
    );
  });
});
