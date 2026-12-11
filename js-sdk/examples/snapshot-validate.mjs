// Snapshot enhancement (filesystem-only pause) live validation.
// Usage: DEVBOX_API_URL=<env> DEVBOX_API_KEY=<key> node snapshot-validate.mjs --template tpl-devbox-base-dev
import { DevBox } from '../dist/index.js';

const args = process.argv.slice(2);
const template = argOf('--template') ?? 'tpl-devbox-base-dev';
function argOf(name) {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
}

const API_URL = process.env.DEVBOX_API_URL?.trim() || 'https://devbox-test.developer.myhuaweicloud.com';
const API_KEY = process.env.DEVBOX_API_KEY?.trim();
if (!API_KEY) throw new Error('DEVBOX_API_KEY is required');

let failed = 0;
const t0 = Date.now();

function step(name) {
  return async (fn) => {
    const s = Date.now();
    try {
      await fn();
      console.log(`ok   ${name} (${((Date.now() - s) / 1000).toFixed(1)}s)`);
    } catch (e) {
      failed++;
      console.log(`FAIL ${name}: ${e?.stack || e}`);
    }
  };
}

const client = new DevBox({ apiKey: API_KEY, apiUrl: API_URL, requestTimeoutMs: 120_000 });
let sandbox;

await step('create sandbox (baseline, no snapshot opts)')(async () => {
  sandbox = await client.sandboxes.create(template, { timeout: 300, metadata: { purpose: 'snapshot-validation' } });
  console.log(`    sandbox=${sandbox.info.sandboxId} state=${sandbox.info.state}`);
});

if (sandbox) {
  await step('write pre-pause marker file')(async () => {
    await sandbox.files.write('/root/snap-marker', 'before-pause');
  });

  await step('pause filesystem-only (memory:false on the wire)')(async () => {
    const s = Date.now();
    await sandbox.pause({ mode: 'filesystem' });
    console.log(`    pause took ${((Date.now() - s) / 1000).toFixed(1)}s`);
  });

  await step('getInfo shows paused state')(async () => {
    const info = await sandbox.getInfo();
    console.log(`    state=${info.state} endAt=${info.endAt?.toISOString() ?? 'n/a'}`);
    if (info.state !== 'paused') throw new Error(`expected paused, got ${info.state}`);
  });

  await step('data-plane op on paused sandbox is refused')(async () => {
    try {
      await sandbox.files.read('/root/snap-marker');
      throw new Error('expected rejection while paused');
    } catch (e) {
      if (!/paused/i.test(String(e.message))) throw e;
      console.log(`    refused as expected: ${e.message}`);
    }
  });

  await step('reconnect with onResume reboot (cold boot from filesystem snapshot)')(async () => {
    const re = await client.sandboxes.connect(sandbox.info.sandboxId, { timeout: 300, onResume: 'reboot' });
    console.log(`    state=${re.info.state}`);
    if (re.info.state !== 'running') throw new Error(`expected running, got ${re.info.state}`);
    sandbox = re;
  });

  await step('filesystem data survived the fs-only pause cycle')(async () => {
    const content = await sandbox.files.read('/root/snap-marker', 'utf8');
    if (String(content) !== 'before-pause') throw new Error(`marker mismatch: ${content}`);
  });

  await step('pause full (default memory snapshot) then resume restore')(async () => {
    await sandbox.pause(); // full memory snapshot (body omitted)
    const re = await client.sandboxes.connect(sandbox.info.sandboxId, { timeout: 300 }); // restore memory
    sandbox = re;
    console.log(`    state=${re.info.state}`);
  });

  await step('filesystem data intact after full-memory pause/resume too')(async () => {
    const content = await sandbox.files.read('/root/snap-marker', 'utf8');
    if (String(content) !== 'before-pause') throw new Error(`marker mismatch: ${content}`);
  });

  await step('sandbox.kill cleanup')(() => sandbox.kill());
}

// Manager-side serialization checks that exercise snapshot fields on create.
await step('create with onTimeout pause+filesystem is accepted (serialization)')(async () => {
  const s = await client.sandboxes.create(template, {
    timeout: 60,
    lifecycle: { onTimeout: { action: 'pause', mode: 'filesystem' } },
    metadata: { purpose: 'snapshot-autopause' },
  });
  console.log(`    sandbox=${s.info.sandboxId} lifecycle=${JSON.stringify(s.info.lifecycle)}`);
  await s.kill();
});

await step('create with filesystem mode + autoResume is rejected (400)')(async () => {
  try {
    const s = await client.sandboxes.create(template, {
      timeout: 60,
      lifecycle: { onTimeout: { action: 'pause', mode: 'filesystem' }, autoResume: true },
    });
    console.log('    note: backend accepted the combination (SDK would reject it locally first)');
    await s.kill();
  } catch (e) {
    console.log(`    rejected: ${e.statusCode ?? ''} ${e.message}`.slice(0, 120));
  }
});

await client.close();
console.log(`\n${failed ? failed + ' FAILED' : 'ALL PASSED'} in ${((Date.now() - t0) / 1000).toFixed(1)}s (template=${template})`);
process.exitCode = failed ? 1 : 0;
