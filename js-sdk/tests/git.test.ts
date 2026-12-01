/**
 * Copyright (c) Huawei Technologies Co., Ltd. 2026-2027. All rights reserved.
 */

import type { MockAgent } from 'undici';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { Transport } from '../src/internal/transport.js';
import { Commands } from '../src/sandbox/commands/index.js';
import { Git } from '../src/sandbox/git/index.js';
import { connectBody, mockAgent } from './helpers.js';

describe('Git', () => {
  let agent: MockAgent | undefined;
  afterEach(async () => agent?.close());

  it('preserves an explicit unlimited timeout for network operations', async () => {
    const commands = new Commands(async () => {
      throw new Error('transport should not be used');
    });
    const run = vi.spyOn(commands, 'run').mockResolvedValue({
      pid: 11,
      exitCode: 0,
      stdout: '',
      stderr: '',
    });
    const git = new Git(commands);
    try {
      await git.clone('https://example.test/repo.git', '/tmp/repo', { timeoutMs: null });
      await git.pull('/tmp/repo', { timeoutMs: null });
      await git.push('/tmp/repo', { timeoutMs: null });
      expect(run).toHaveBeenCalledTimes(3);
      for (const call of run.mock.calls) {
        expect(call[1]?.timeoutMs).toBeNull();
      }
    } finally {
      run.mockRestore();
    }
  });

  it('passes credentials through environment variables instead of command arguments', async () => {
    agent = mockAgent();
    agent
      .get('https://runtime.example.test')
      .intercept({ path: '/process.Process/Start', method: 'POST' })
      .reply(({ body }) => {
        const request = JSON.parse(connectRequestBody(body as Uint8Array));
        const process = request.process;
        expect(process.args.join(' ')).not.toContain('secret-token');
        expect(process.envs).toMatchObject({
          DEVBOX_GIT_USERNAME: 'git-user',
          DEVBOX_GIT_PASSWORD: 'secret-token',
          GIT_TERMINAL_PROMPT: '0',
        });
        return {
          statusCode: 200,
          data: connectBody(
            { value: { event: { start: { pid: 11 } } } },
            { value: { event: { end: { exitCode: 0 } } } },
            { value: {}, trailer: true },
          ),
          responseOptions: { headers: { 'Content-Type': 'application/connect+json' } },
        };
      });

    const transport = new Transport('https://runtime.example.test', { dispatcher: agent });
    const git = new Git(new Commands(async () => transport));
    await git.clone('https://example.test/repo.git', '/tmp/repo', {
      credentials: { username: 'git-user', password: 'secret-token' },
    });
  });
});

function connectRequestBody(value: Uint8Array): string {
  const body = Buffer.from(value);
  return body.subarray(5, 5 + body.readUInt32BE(1)).toString();
}
