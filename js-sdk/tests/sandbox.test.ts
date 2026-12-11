/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it } from 'vitest';
import { DevBox } from '../src/client.js';
import { ConflictError, ProtocolError } from '../src/errors.js';
import { parseConnection, SandboxState } from '../src/models.js';
import { Volume } from '../src/volume.js';
import { connectBody, mockAgent, sandboxResponse } from './helpers.js';

describe('sandboxes', () => {
  let agent: MockAgent | undefined;
  afterEach(async () => {
    await agent?.close();
    agent = undefined;
  });

  const metricsPoint = {
    timestamp: '2026-11-18T08:00:00Z',
    timestampUnix: 1_794_988_800,
    cpuCount: 2,
    cpuUsedPct: 12.5,
    memTotal: 2_700_000_000,
    memUsed: 300_000_000,
    memCache: 500_000_000,
    diskTotal: 10_737_418_240,
    diskUsed: 1_073_741_824,
    cpuPossible: 2,
    cpuTarget: 2,
    cpuTargetAttempts: 1,
    cpuWritePendingMs: 0,
    envdVersion: '0.3.0',
  };

  it('fetches the historical metrics series with optional bounds', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager
      .intercept({ path: '/sandboxes/sbx-1/connect', method: 'POST' })
      .reply(201, sandboxResponse);
    manager
      .intercept({ path: '/sandboxes/sbx-1/metrics', method: 'GET' })
      .reply(200, [metricsPoint]);
    manager
      .intercept({ path: '/sandboxes/sbx-1/metrics?start=1000&end=2000', method: 'GET' })
      .reply(200, [metricsPoint]);
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    try {
      const sandbox = await client.sandboxes.connect('sbx-1');
      const series = await sandbox.getMetrics();
      expect(series).toHaveLength(1);
      const point = series.at(0);
      if (!point) {
        throw new Error('expected one metrics point');
      }
      expect(point.timestampUnix).toBe(1_794_988_800);
      expect(point.cpuUsedPct).toBe(12.5);
      expect(point.timestamp).toEqual(new Date('2026-11-18T08:00:00Z'));
      expect(point.cpuPossible).toBe(2);
      expect(point.cpuWritePendingMs).toBe(0);
      expect(point.envdVersion).toBe('0.3.0');

      const bounded = await sandbox.getMetrics({ start: 1000, end: 2000 });
      expect(bounded).toHaveLength(1);
      expect(bounded.at(0)?.timestampUnix).toBe(1_794_988_800);
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it.each([true, false])('serializes public traffic %s and full pause', async (publicTraffic) => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    const pauses: unknown[] = [];
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body)).network).toEqual({ allowPublicTraffic: publicTraffic });
      return { statusCode: 201, data: sandboxResponse };
    });
    pool
      .intercept({ path: '/sandboxes/sbx-1/pause', method: 'POST' })
      .reply(({ body }) => {
        pauses.push(body ? JSON.parse(String(body)) : undefined);
        return { statusCode: 204 };
      })
      .persist();
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    try {
      const sandbox = await client.sandboxes.create('default', {
        network: { allowPublicTraffic: publicTraffic },
      });
      await sandbox.pause({ mode: 'full' });
      expect(pauses).toEqual([undefined]);
      await expect(sandbox.pause({ mode: 'invalid' as unknown as 'full' })).rejects.toThrow(
        "mode must be 'full' or 'filesystem'",
      );
      await sandbox.pause({ mode: 'filesystem' });
      expect(pauses).toEqual([undefined, { memory: false }]);
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('sends wire memory flags for cold boots and validates onResume', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager.intercept({ path: '/sandboxes/sbx-1/connect', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ timeout: 300, memory: false });
      return { statusCode: 201, data: sandboxResponse };
    });
    manager.intercept({ path: '/sandboxes/sbx-1/resume', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ timeout: 300, memory: false });
      return { statusCode: 201, data: { ...sandboxResponse, connectToken: 'new-token' } };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    try {
      const sandbox = await client.sandboxes.connect('sbx-1', { onResume: 'reboot' });
      await sandbox.resume({ onResume: 'reboot' });
      await expect(
        client.sandboxes.connect('sbx-1', { onResume: 'invalid' as unknown as 'reboot' }),
      ).rejects.toThrow("onResume must be 'restore' or 'reboot'");
      await expect(sandbox.resume({ onResume: 'invalid' as unknown as 'reboot' })).rejects.toThrow(
        "onResume must be 'restore' or 'reboot'",
      );
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('pauses and resumes with fresh runtime credentials', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager.intercept({ path: '/sandboxes', method: 'POST' }).reply(201, sandboxResponse);
    manager.intercept({ path: '/sandboxes/sbx-1/pause', method: 'POST' }).reply(204);
    manager.intercept({ path: '/sandboxes/sbx-1/resume', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ timeout: 600 });
      return { statusCode: 201, data: { ...sandboxResponse, connectToken: 'new-token' } };
    });
    const runtime = agent.get('https://runtime.example.test');
    for (const token of ['connect-token', 'new-token']) {
      runtime
        .intercept({
          path: '/files?path=%2Ftmp%2Fproof',
          method: 'GET',
          headers: { cookie: `relay_token=${token}` },
        })
        .reply(200, 'proof');
    }
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create();
    try {
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      await sandbox.pause();
      expect(sandbox.info.state).toBe(SandboxState.Paused);
      await expect(sandbox.files.read('/tmp/proof')).rejects.toThrow('sandbox is paused');
      expect(await sandbox.resume({ timeout: 600 })).toBe(sandbox);
      expect(sandbox.info.state).toBe(SandboxState.Running);
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      agent.assertNoPendingInterceptors();
    } finally {
      await sandbox.close();
      await client.close();
    }
  });

  it.each(['', 'bad; other=value', 'bad\r\nX-Test: value', 'bad\n'])(
    'rejects missing or unsafe connect tokens',
    async (connectToken) => {
      agent = mockAgent();
      agent
        .get('https://manager.example.test')
        .intercept({ path: '/sandboxes', method: 'POST' })
        .reply(201, { ...sandboxResponse, connectToken, envdAccessToken: 'obsolete-token' });
      const client = new DevBox({
        apiKey: 'key',
        apiUrl: 'https://manager.example.test',
        dispatcher: agent,
      });
      const sandbox = await client.sandboxes.create();
      try {
        await expect(sandbox.files.read('/tmp/proof')).rejects.toBeInstanceOf(ProtocolError);
      } finally {
        await sandbox.close();
        await client.close();
      }
    },
  );

  it('uses the relay cookie for files and streamed commands', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply(201, sandboxResponse);
    const pool = agent.get('https://runtime.example.test');
    const headers = { cookie: 'relay_token=connect-token', 'e2b-sandbox-id': 'sbx-1' };
    pool
      .intercept({ path: '/files?path=%2Ftmp%2Fproof', method: 'GET', headers })
      .reply(200, 'proof');
    pool
      .intercept({ path: '/process.Process/Start', method: 'POST', headers })
      .reply(
        200,
        connectBody(
          { value: { event: { start: { pid: 7 } } } },
          { value: { event: { end: { exitCode: 0 } } } },
          { value: {}, trailer: true },
        ),
        { headers: { 'Content-Type': 'application/connect+json' } },
      );
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create();
    try {
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      expect((await sandbox.commands.run('true')).exitCode).toBe(0);
      agent.assertNoPendingInterceptors();
    } finally {
      await sandbox.close();
      await client.close();
    }
  });

  it('refreshes an expiring connect token before opening the gateway', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager.intercept({ path: '/sandboxes', method: 'POST' }).reply(201, {
      ...sandboxResponse,
      connectToken: 'old-token',
      tokenExpiration: 1,
    });
    manager.intercept({ path: '/sandboxes/sbx-1/connect', method: 'POST' }).reply(200, {
      ...sandboxResponse,
      connectToken: 'new-token',
      tokenExpiration: 4_000_000_000,
    });
    agent
      .get('https://runtime.example.test')
      .intercept({
        path: '/files?path=%2Ftmp%2Fproof',
        method: 'GET',
        headers: { cookie: 'relay_token=new-token', 'e2b-sandbox-id': 'sbx-1' },
      })
      .reply(200, 'proof');

    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create();
    try {
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      agent.assertNoPendingInterceptors();
    } finally {
      await sandbox.close();
      await client.close();
    }
  });

  it('updates the connect token from gateway response headers', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/sandboxes', method: 'POST' })
      .reply(201, {
        ...sandboxResponse,
        connectToken: 'old-token',
        envdAccessToken: 'old-token',
      });
    const runtime = agent.get('https://runtime.example.test');
    runtime
      .intercept({
        path: '/files?path=%2Ftmp%2Fproof',
        method: 'GET',
        headers: {
          cookie: 'relay_token=old-token',
          'e2b-sandbox-id': 'sbx-1',
          'x-access-token': 'old-token',
        },
      })
      .reply(200, 'proof', {
        headers: {
          'X-Devbox-Connect-Token-Refreshed': 'new-token',
          'X-Devbox-Connect-Token-Expiration': '4000000000',
        },
      });
    runtime
      .intercept({
        path: '/files?path=%2Ftmp%2Fproof',
        method: 'GET',
        headers: {
          cookie: 'relay_token=new-token',
          'e2b-sandbox-id': 'sbx-1',
          'x-access-token': 'new-token',
        },
      })
      .reply(200, 'proof');

    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create();
    try {
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
      agent.assertNoPendingInterceptors();
    } finally {
      await sandbox.close();
      await client.close();
    }
  });

  it('parses the manager tunnel connection contract', () => {
    expect(parseConnection(sandboxResponse, 'sbx-1')).toEqual({
      sandboxId: 'sbx-1',
      domain: 'https://runtime.example.test',
      tunnelId: 'aaaadysa',
      connectToken: 'connect-token',
      tokenExpiration: 4_000_000_000,
    });
  });

  it('does not infer token expiration from tunnel expiration', () => {
    const connection = parseConnection({ tunnelExpiration: 1_788_946_515 }, 'sbx-1');
    expect(connection.connectToken).toBe('');
    expect(connection.tokenExpiration).toBeUndefined();
  });

  it('creates a sandbox using the manager wire contract', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool
      .intercept({
        path: '/sandboxes',
        method: 'POST',
        headers: { 'X-API-Key': 'devbridge_test' },
      })
      .reply(({ body }) => {
        const request = JSON.parse(String(body));
        expect(request).toMatchObject({
          templateID: 'default',
          timeout: 600,
          envVars: { MODE: 'test' },
        });
        expect(request).not.toHaveProperty('network');
        expect(request).not.toHaveProperty('allow_internet_access');
        return { statusCode: 200, data: sandboxResponse };
      });

    const client = new DevBox({
      apiKey: 'devbridge_test',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create('default', {
      timeout: 600,
      envs: { MODE: 'test' },
    });

    expect(sandbox.sandboxId).toBe('sbx-1');
    expect(sandbox.info.state).toBe(SandboxState.Running);
    await client.close();
  });

  it('serializes auto-resume lifecycle and lets paused traffic reach the gateway', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toMatchObject({
        lifecycle: { onTimeout: 'pause', autoResume: true },
      });
      return {
        statusCode: 201,
        data: {
          ...sandboxResponse,
          state: 'paused',
          lifecycle: { onTimeout: 'pause', autoResume: true },
        },
      };
    });
    agent
      .get('https://runtime.example.test')
      .intercept({ path: '/files?path=%2Ftmp%2Fproof', method: 'GET' })
      .reply(200, 'proof');
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create('default', {
      lifecycle: { onTimeout: 'pause', autoResume: true },
    });
    expect(await sandbox.files.read('/tmp/proof')).toBe('proof');
    agent.assertNoPendingInterceptors();
    await sandbox.close();
    await client.close();
  });

  it('rejects auto-resume without pause', async () => {
    agent = mockAgent();
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await expect(
      client.sandboxes.create('default', {
        lifecycle: { onTimeout: 'kill', autoResume: true },
      }),
    ).rejects.toThrow('requires');
    await client.close();
  });

  it('serializes object onTimeout with filesystem mode', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toMatchObject({
        autoPause: true,
        autoPauseMemory: false,
        lifecycle: { onTimeout: 'pause', autoResume: false },
      });
      return { statusCode: 201, data: sandboxResponse };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await client.sandboxes.create('default', {
      lifecycle: { onTimeout: { action: 'pause', mode: 'filesystem' } },
    });
    agent.assertNoPendingInterceptors();
    await client.close();
  });

  it('serializes object onTimeout with full mode', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toMatchObject({ autoPauseMemory: true });
      return { statusCode: 201, data: sandboxResponse };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await client.sandboxes.create('default', {
      lifecycle: { onTimeout: { action: 'pause', mode: 'full' } },
    });
    agent.assertNoPendingInterceptors();
    await client.close();
  });

  it('omits autoPauseMemory for the bare pause string', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      const parsed = JSON.parse(String(body));
      expect(parsed.autoPause).toBe(true);
      expect('autoPauseMemory' in parsed).toBe(false);
      return { statusCode: 201, data: sandboxResponse };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await client.sandboxes.create('default', {
      lifecycle: { onTimeout: 'pause' },
    });
    agent.assertNoPendingInterceptors();
    await client.close();
  });

  it('object onTimeout kill omits pause fields', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      const parsed = JSON.parse(String(body));
      expect(parsed.autoPause).toBe(false);
      expect('autoPauseMemory' in parsed).toBe(false);
      return { statusCode: 201, data: sandboxResponse };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await client.sandboxes.create('default', {
      lifecycle: { onTimeout: { action: 'kill' } },
    });
    agent.assertNoPendingInterceptors();
    await client.close();
  });

  it.each([
    ['unknown action', { onTimeout: { action: 'hibernate' } }],
    ['mode on kill', { onTimeout: { action: 'kill', mode: 'full' } }],
    ['invalid mode', { onTimeout: { action: 'pause', mode: 'snapshot' } }],
  ] as const)('rejects invalid onTimeout: %s', async (_label, lifecycle) => {
    agent = mockAgent();
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await expect(
      client.sandboxes.create('default', { lifecycle: lifecycle as never }),
    ).rejects.toThrow();
    await client.close();
  });

  it('rejects autoResume combined with filesystem mode', async () => {
    agent = mockAgent();
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await expect(
      client.sandboxes.create('default', {
        lifecycle: { onTimeout: { action: 'pause', mode: 'filesystem' }, autoResume: true },
      }),
    ).rejects.toThrow('cannot be combined');
    await client.close();
  });

  it('connects to a sandbox with explicit options', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes/sbx-1/connect', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ timeout: 600 });
      return { statusCode: 200, data: sandboxResponse };
    });

    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.connect('sbx-1', { timeout: 600 });

    expect(sandbox.sandboxId).toBe('sbx-1');
    await client.close();
  });

  it('supports lifecycle timeouts up to 24 hours', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(201, sandboxResponse);
    pool.intercept({ path: '/sandboxes/sbx-1/timeout', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ timeout: 7200 });
      return { statusCode: 204, data: '' };
    });
    pool.intercept({ path: '/sandboxes/sbx-1/refreshes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ duration: 86400 });
      return { statusCode: 204, data: '' };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create();
    await sandbox.setTimeout(7200);
    await sandbox.refresh(86400);
    await expect(sandbox.setTimeout(90000)).rejects.toThrow('86400');
    agent.assertNoPendingInterceptors();
    await client.close();
  });

  it.each(['already_killed', 'another_conflict'])('handles kill conflict %s', async (code) => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(201, sandboxResponse);
    pool
      .intercept({ path: '/sandboxes/sbx-1', method: 'DELETE' })
      .reply(409, { error: code, message: 'conflict' });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    try {
      const sandbox = await client.sandboxes.create();
      if (code === 'already_killed') {
        await expect(sandbox.kill()).resolves.toBe(false);
        expect(sandbox.info.state).toBe(SandboxState.Stopped);
      } else {
        await expect(sandbox.kill()).rejects.toBeInstanceOf(ConflictError);
      }
    } finally {
      await client.close();
    }
  });

  it('serializes volume mounts and parses the response echo', async () => {
    agent = mockAgent();
    const pool = agent.get('https://manager.example.test');
    pool.intercept({ path: '/sandboxes', method: 'POST' }).reply(({ body }) => {
      const parsed = JSON.parse(String(body));
      expect(parsed.volumeMounts).toEqual([
        { name: 'data', path: '/mnt/data' },
        { name: 'models', path: '/workspace/models' },
        { name: 'cache', path: '/cache' },
      ]);
      return {
        statusCode: 201,
        data: {
          ...sandboxResponse,
          volumeMounts: [
            { name: 'data', path: '/mnt/volumes/data' },
            { name: 'models', path: '/mnt/volumes/models' },
            { name: 'cache', path: '/mnt/volumes/cache' },
          ],
        },
      };
    });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    const sandbox = await client.sandboxes.create('default', {
      volumeMounts: {
        '/mnt/data': 'data',
        '/workspace/models': { name: 'models' },
        '/cache': new Volume({ volumeId: 'vol-cache', name: 'cache' }),
      },
    });
    try {
      expect(sandbox.info.volumeMounts).toEqual([
        { name: 'data', path: '/mnt/volumes/data' },
        { name: 'models', path: '/mnt/volumes/models' },
        { name: 'cache', path: '/mnt/volumes/cache' },
      ]);
      agent.assertNoPendingInterceptors();
    } finally {
      await sandbox.close();
      await client.close();
    }
  });

  it.each([
    ['bad name', { '/mnt/data': 'bad name' }],
    ['extra keys', { '/mnt/data': { name: 'data', extra: true } }],
  ])('rejects invalid volumeMounts values: %s', async (_label, volumeMounts) => {
    agent = mockAgent();
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await expect(
      client.sandboxes.create('default', { volumeMounts: volumeMounts as never }),
    ).rejects.toThrow(TypeError);
    await client.close();
  });

  it('parses pagination headers', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/sandboxes?limit=10', method: 'GET' })
      .reply(200, [sandboxResponse], {
        headers: { 'X-Next-Token': 'next', 'X-Total-Running': '1' },
      });
    const client = new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
    await expect(client.sandboxes.list({ limit: 10 })).resolves.toMatchObject({
      items: [{ sandboxId: 'sbx-1' }],
      nextToken: 'next',
      total: 1,
    });
    await client.close();
  });
});
