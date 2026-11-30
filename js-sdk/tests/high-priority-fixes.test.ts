/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

/**
 * Verification tests for the PR#7 high-priority review fixes:
 *  1. run()/connect() apply no wall-clock stream timeout by default.
 *  2. Connect frames advertising more than 16 MiB are rejected.
 * Explicit timeoutMs values must still take effect.
 */

import { Buffer } from 'node:buffer';
import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it } from 'vitest';
import { Commands } from '../src/commands.js';
import { Git } from '../src/git.js';
import { DevBoxError, ProtocolError } from '../src/errors.js';
import { Transport } from '../src/internal/transport.js';
import { identifier } from '../src/internal/wire.js';
import { Pty } from '../src/pty.js';
import { connectBody, mockAgent } from './helpers.js';

const BASE = 'https://runtime.example.test';

function okBody(): Buffer {
  return connectBody(
    { value: { event: { start: { pid: 7 } } } },
    { value: { event: { end: { exitCode: 0 } } } },
    { value: {}, trailer: true },
  );
}

describe('high-priority review fixes', () => {
  let agent: MockAgent | undefined;
  afterEach(async () => {
    await agent?.close();
    agent = undefined;
  });

  it('run() applies no stream timeout by default (no Connect-Timeout-Ms header)', async () => {
    agent = mockAgent();
    let timeoutHeader: string | undefined;
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply((request) => {
        timeoutHeader = ((request.headers as Record<string, string>)['Connect-Timeout-Ms'] ?? (request.headers as Record<string, string>)['connect-timeout-ms']) as string | undefined;
        return {
          statusCode: 200,
          data: okBody(),
          responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
        };
      });
    const commands = new Commands(
      async () => new Transport(BASE, { dispatcher: agent }),
    );
    await commands.run('true');
    expect(timeoutHeader).toBeUndefined();
  });

  it('connect() applies no stream timeout by default', async () => {
    agent = mockAgent();
    let timeoutHeader: string | undefined;
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Connect', method: 'POST' })
      .reply((request) => {
        timeoutHeader = ((request.headers as Record<string, string>)['Connect-Timeout-Ms'] ?? (request.headers as Record<string, string>)['connect-timeout-ms']) as string | undefined;
        return {
          statusCode: 200,
          data: connectBody({ value: { event: { start: { pid: 9 } } } }),
          responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
        };
      });
    const commands = new Commands(
      async () => new Transport(BASE, { dispatcher: agent }),
    );
    const handle = await commands.connect(9);
    handle.disconnect();
    expect(timeoutHeader).toBeUndefined();
  });

  it('an explicit timeoutMs still sets Connect-Timeout-Ms', async () => {
    agent = mockAgent();
    let timeoutHeader: string | undefined;
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply((request) => {
        timeoutHeader = ((request.headers as Record<string, string>)['Connect-Timeout-Ms'] ?? (request.headers as Record<string, string>)['connect-timeout-ms']) as string | undefined;
        return {
          statusCode: 200,
          data: okBody(),
          responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
        };
      });
    const commands = new Commands(
      async () => new Transport(BASE, { dispatcher: agent }),
    );
    await commands.run('true', { timeoutMs: 5000 });
    expect(timeoutHeader).toBe('5000');
  });

  it('rejects Connect frames advertising more than 16 MiB', async () => {
    agent = mockAgent();
    const giant = Buffer.alloc(5);
    giant[0] = 0;
    giant.writeUInt32BE(0xfffffff0, 1);
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply(() => ({
        statusCode: 200,
        data: giant,
        responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
      }));
    const commands = new Commands(
      async () => new Transport(BASE, { dispatcher: agent }),
    );
    await expect(commands.run('true')).rejects.toBeInstanceOf(ProtocolError);
  });

  it('identifier() whitelist: path-hostile values are rejected before reaching URLs', () => {
    for (const hostile of ['..', '.', 'a/b', 'a b', '', 'a'.repeat(129), '%2e%2e']) {
      expect(() => identifier(hostile), `identifier(${JSON.stringify(hostile)})`).toThrow(TypeError);
    }
    const uuid = 'b0ab5c24-16c1-4629-ab2f-441d1851bff1';
    expect(identifier(uuid)).toBe(uuid);
    expect(identifier('a'.repeat(128))).toBe('a'.repeat(128));
  });

  it('git methods reject argument/option injection via rejected promises', async () => {
    const commands = new Commands(async () => {
      throw new Error('must not be called');
    });
    const git = new Git(commands);
    // Option injection via url / positional dashes:
    await expect(git.clone('--upload-pack=touch /tmp/x', '/tmp/d')).rejects.toBeInstanceOf(TypeError);
    await expect(git.clone('ext::sh -c touch /tmp/x', '/tmp/d')).rejects.toThrow(/scheme/);
    await expect(git.clone('file:///etc', '/tmp/d')).rejects.toThrow(/scheme/);
    await expect(git.clone('https://ok.test/r.git', '-evil')).rejects.toThrow(/path/);
    await expect(git.checkout('/repo', '--worktree')).rejects.toThrow(/reference/);
    await expect(git.pull('/repo', { remote: '--all' })).rejects.toThrow(/remote/);
    await expect(git.setConfig('/repo', '--global', 'x=y')).rejects.toThrow(/config key/);
    // Legitimate calls still assemble without validation errors:
    await expect(git.clone('https://ok.test/r.git', '/tmp/d')).rejects.toThrow('must not be called');
    // Arguments errors are now Promise rejections, not synchronous throws:
    await expect(git.clone('https://ok.test/r.git', '/tmp/d', { depth: 0 })).rejects.toBeInstanceOf(
      RangeError,
    );
  });

  it('Pty.resize and Commands.connectEvents validate pid', async () => {
    const commands = new Commands(async () => {
      throw new Error('must not be called');
    });
    const pty = new Pty(commands, async () => {
      throw new Error('must not be called');
    });
    await expect(pty.resize(-1, { rows: 10, cols: 10 })).rejects.toBeInstanceOf(RangeError);
    await expect(pty.resize(Number.NaN, { rows: 10, cols: 10 })).rejects.toBeInstanceOf(RangeError);
    await expect(commands.connectEvents(0, null)).rejects.toBeInstanceOf(RangeError);
  });

  it('Connect errors map correctly even for prototype-chain code values', async () => {
    agent = mockAgent();
    const trailer = Buffer.from(
      JSON.stringify({ error: { code: 'constructor', message: 'boom' } }),
    );
    const frame = Buffer.alloc(trailer.length + 5);
    frame[0] = 2;
    frame.writeUInt32BE(trailer.length, 1);
    trailer.copy(frame, 5);
    agent
      .get(BASE)
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply(() => ({
        statusCode: 200,
        data: frame,
        responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
      }));
    const commands = new Commands(async () => new Transport(BASE, { dispatcher: agent }));
    const error = await commands.run('true').catch((e) => e);
    // The original error is preserved instead of being corrupted by a
    // prototype-chain lookup:
    expect(error).toBeInstanceOf(DevBoxError);
    expect((error as { code?: string }).code).toBe('constructor');
    expect((error as Error).message).toBe('boom');
  });
});
