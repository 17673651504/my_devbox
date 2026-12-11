/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it } from 'vitest';
import { DevBox } from '../src/client.js';
import { NotFoundError, ValidationError, VolumeNotFoundError } from '../src/errors.js';
import { Volume } from '../src/volume.js';
import { mockAgent } from './helpers.js';

describe('volumes', () => {
  let agent: MockAgent | undefined;

  afterEach(async () => {
    await agent?.close();
    agent = undefined;
  });

  function devbox(): DevBox {
    return new DevBox({
      apiKey: 'key',
      apiUrl: 'https://manager.example.test',
      dispatcher: agent,
    });
  }

  it('creates, lists and gets volumes over the wire contract', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager.intercept({ path: '/volumes', method: 'POST' }).reply(({ body }) => {
      expect(JSON.parse(String(body))).toEqual({ name: 'data' });
      return { statusCode: 201, data: { volumeID: 'vol-1', name: 'data' } };
    });
    manager
      .intercept({ path: '/volumes', method: 'GET' })
      .reply(200, [{ volumeID: 'vol-1', name: 'data' }]);
    manager.intercept({ path: '/volumes/vol-1', method: 'GET' }).reply(200, {
      volumeID: 'vol-1',
      name: 'data',
    });

    const client = devbox();
    try {
      await expect(client.volumes.create('data')).resolves.toEqual({
        volumeId: 'vol-1',
        name: 'data',
      });
      await expect(client.volumes.list()).resolves.toEqual([{ volumeId: 'vol-1', name: 'data' }]);
      await expect(client.volumes.get('vol-1')).resolves.toEqual({
        volumeId: 'vol-1',
        name: 'data',
      });
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('surfaces duplicate names as a validation error', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/volumes', method: 'POST' })
      .reply(400, { error: 'already_exists', message: 'volume name is taken' });
    const client = devbox();
    try {
      await expect(client.volumes.create('data')).rejects.toBeInstanceOf(ValidationError);
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('rejects unknown volume ids with VolumeNotFoundError', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/volumes/vol-404', method: 'GET' })
      .reply(404, { error: 'not_found', message: 'volume not found' });
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/volumes/vol-404', method: 'GET' })
      .reply(404, { error: 'not_found', message: 'volume not found' });
    const client = devbox();
    try {
      const error = (await client.volumes.get('vol-404').catch((e) => e)) as VolumeNotFoundError;
      expect(error).toBeInstanceOf(VolumeNotFoundError);
      expect(error).toBeInstanceOf(NotFoundError);
      expect((error as { cause?: unknown }).cause).toBeInstanceOf(NotFoundError);
      expect(error.code).toBe('not_found');
      await expect(client.volumes.getInfo('vol-404')).rejects.toBeInstanceOf(VolumeNotFoundError);
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('getInfo aliases get', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/volumes/vol-1', method: 'GET' })
      .reply(200, { volumeID: 'vol-1', name: 'data' });
    const client = devbox();
    try {
      await expect(client.volumes.getInfo('vol-1')).resolves.toEqual({
        volumeId: 'vol-1',
        name: 'data',
      });
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('Volume.create returns a Volume handle via the injected client', async () => {
    agent = mockAgent();
    agent
      .get('https://manager.example.test')
      .intercept({ path: '/volumes', method: 'POST' })
      .reply(201, { volumeID: 'vol-2', name: 'models' });
    const client = devbox();
    try {
      const volume = await Volume.create('models', { client });
      expect(volume).toBeInstanceOf(Volume);
      expect(volume.name).toBe('models');
      expect(volume.volumeId).toBe('vol-2');
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it('Volume.list and Volume.getInfo forward to the client', async () => {
    agent = mockAgent();
    const manager = agent.get('https://manager.example.test');
    manager
      .intercept({ path: '/volumes', method: 'GET' })
      .reply(200, [{ volumeID: 'vol-1', name: 'data' }]);
    manager.intercept({ path: '/volumes/vol-1', method: 'GET' }).reply(200, {
      volumeID: 'vol-1',
      name: 'data',
    });
    const client = devbox();
    try {
      await expect(Volume.list({ client })).resolves.toEqual([{ volumeId: 'vol-1', name: 'data' }]);
      await expect(Volume.getInfo('vol-1', { client })).resolves.toEqual({
        volumeId: 'vol-1',
        name: 'data',
      });
      agent.assertNoPendingInterceptors();
    } finally {
      await client.close();
    }
  });

  it.each(['bad name', '', 'data!', '名称'])('rejects invalid volume names: %s', async (name) => {
    agent = mockAgent();
    const client = devbox();
    try {
      await expect(client.volumes.create(name)).rejects.toThrow(
        'volume name must be 1+ characters of [a-zA-Z0-9_-]',
      );
    } finally {
      await client.close();
    }
  });
});
