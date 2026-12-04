/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 *
 * Idempotent sandbox create: key validation, header propagation and the
 * Should-Retry/409 idempotency_in_progress retry protocol.
 */

import { Buffer } from 'node:buffer';
import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it } from 'vitest';
import { Transport } from '../src/internal/transport.js';
import { identifier, resolveIdempotencyKey } from '../src/internal/wire.js';
import { Sandboxes } from '../src/sandbox/index.js';
import { connectBody, mockAgent, sandboxResponse } from './helpers.js';

const BASE = 'https://manager.example.test';

function sbPayload(): string {
  return JSON.stringify(sandboxResponse);
}

describe('idempotent sandbox create', () => {
  let agent: MockAgent | undefined;
  afterEach(async () => {
    await agent?.close();
    agent = undefined;
  });

  it('resolveIdempotencyKey accepts a lowercase UUID and rejects hostile values', () => {
    const uuid = '3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c';
    expect(resolveIdempotencyKey(uuid)).toBe(uuid);
    expect(resolveIdempotencyKey(undefined)).toBeUndefined();
    for (const bad of ['', 'UPPER', 'a_b', 'a b', 'a'.repeat(256), '键']) {
      expect(() => resolveIdempotencyKey(bad), JSON.stringify(bad)).toThrow(TypeError);
    }
  });

  it('identifier() whitelist stays orthogonal to the key pattern', () => {
    expect(() => identifier('..')).toThrow(TypeError);
  });

  it('sends the Idempotency-Key header when the option is set', async () => {
    agent = mockAgent();
    let seenKey: string | undefined;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply((request) => {
        seenKey =
          (request.headers as Record<string, string>)['Idempotency-Key'] ??
          (request.headers as Record<string, string>)['idempotency-key'];
        return {
          statusCode: 201,
          data: sbPayload(),
          responseOptions: { headers: { 'Content-Type': 'application/json' } },
        };
      });
    const sandboxes = new Sandboxes(new Transport(BASE, { dispatcher: agent }), {
      requestTimeoutMs: 30_000,
    });
    const uuid = '3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c';
    await sandboxes.create('default', { idempotencyKey: uuid });
    expect(seenKey).toBe(uuid);
  });

  it('omits the header when no key is given', async () => {
    agent = mockAgent();
    let sawHeader = false;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply(({ headers }) => {
        sawHeader = 'Idempotency-Key' in (headers as Record<string, string>);
        return {
          statusCode: 201,
          data: sbPayload(),
          responseOptions: { headers: { 'Content-Type': 'application/json' } },
        };
      });
    const sandboxes = new Sandboxes(new Transport(BASE, { dispatcher: agent }), {
      requestTimeoutMs: 30_000,
    });
    await sandboxes.create('default');
    expect(sawHeader).toBe(false);
  });

  it('retries a 409 idempotency_in_progress carrying Should-Retry: true', async () => {
    agent = mockAgent();
    let attempts = 0;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply(() => {
        attempts += 1;
        if (attempts === 1) {
          return {
            statusCode: 409,
            data: JSON.stringify({
              error: 'idempotency_in_progress',
              message: 'A create with this Idempotency-Key is in progress',
            }),
            responseOptions: {
              headers: {
                'Content-Type': 'application/json',
                'Should-Retry': 'true',
                'Retry-After': '0',
              },
            },
          };
        }
        return {
          statusCode: 201,
          data: sbPayload(),
          responseOptions: { headers: { 'Content-Type': 'application/json' } },
        };
      })
      .times(2);
    const sandboxes = new Sandboxes(new Transport(BASE, { dispatcher: agent }), {
      requestTimeoutMs: 30_000,
    });
    const sandbox = await sandboxes.create('default', {
      idempotencyKey: '3f2b9c1e-7a4d-4e8b-9c0a-1d2e3f4a5b6c',
    });
    expect(sandbox.sandboxId).toBe('sbx-1');
    expect(attempts).toBe(2);
  });

  it('does not retry a 409 with an explicit Should-Retry: false', async () => {
    agent = mockAgent();
    let attempts = 0;
    agent
      .get(BASE)
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply(() => {
        attempts += 1;
        return {
          statusCode: 409,
          data: JSON.stringify({ error: 'conflict', message: 'plain conflict' }),
          responseOptions: {
            headers: { 'Content-Type': 'application/json', 'Should-Retry': 'false' },
          },
        };
      });
    const sandboxes = new Sandboxes(new Transport(BASE, { dispatcher: agent }), {
      requestTimeoutMs: 30_000,
    });
    await expect(sandboxes.create('default', { idempotencyKey: 'abc-123' })).rejects.toBeInstanceOf(
      Object,
    );
    expect(attempts).toBe(1);
  });
});
