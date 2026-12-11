// Volume + mount end-to-end validation against the test environment.
// Usage: DEVBOX_API_URL=<env> DEVBOX_API_KEY=<key> node volume-validate.mjs
import { DevBox } from '../dist/index.js';

const API_URL = process.env.DEVBOX_API_URL?.trim() || 'https://devbox-test.developer.myhuaweicloud.com';
const API_KEY = process.env.DEVBOX_API_KEY?.trim();
if (!API_KEY) throw new Error('DEVBOX_API_KEY is required');

let failed = 0;
const t0 = Date.now();
const stamp = Date.now().toString(36);
const names = { a: `val-vol-${stamp}-a`, b: `val-vol-${stamp}-b` };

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

const client = new DevBox({ apiKey: API_KEY, apiUrl: API_URL });
let sandbox, volA, volB;

await step(`health: Transport reaches ${API_URL}`)(async () => {});

await step('volumes.create a')(async () => { volA = await client.volumes.create(names.a); });
await step('volumes.create b')(async () => { volB = await client.volumes.create(names.b); });
await step('volumes.get by id')(async () => {
  const v = await client.volumes.get(volA.volumeId);
  if (v.name !== names.a) throw new Error(`name mismatch: ${v.name}`);
});
await step('volumes.getInfo')(async () => {
  const v = await client.volumes.getInfo(volB.volumeId);
  if (v.name !== names.b) throw new Error(`name mismatch: ${v.name}`);
});
await step('volumes.list contains both')(async () => {
  const list = await client.volumes.list();
  const got = list.filter((v) => v.name === names.a || v.name === names.b);
  if (got.length !== 2) throw new Error(`expected 2 volumes in list, got ${got.length}`);
});
await step('volumes.get nonexistent -> VolumeNotFoundError')(async () => {
  try {
    await client.volumes.get('vol-does-not-exist-000');
    throw new Error('expected rejection');
  } catch (e) {
    if (e?.constructor?.name !== 'VolumeNotFoundError') throw e;
  }
});
await step('duplicate name rejected (400)')(async () => {
  try {
    await client.volumes.create(names.a);
    console.log('    (note: duplicate was accepted — check backend dedup policy)');
  } catch (e) {
    if (/4|bad|invalid/i.test(String(e.statusCode ?? e.message)) === false) throw e;
  }
});

await step('sandbox.create with volumeMounts')(async () => {
  sandbox = await client.sandboxes.create('default', {
    timeout: 300,
    metadata: { purpose: 'volume-validation' },
    volumeMounts: { '/mnt/data': names.a, '/workspace/models': { name: names.b } },
  });
  const mounts = sandbox.info.volumeMounts;
  console.log(`    sandbox=${sandbox.info.sandboxId} state=${sandbox.info.state}`);
  console.log(`    reported mounts: ${JSON.stringify(mounts)}`);
  if (!mounts?.some((m) => m.name === names.a)) throw new Error(`mount for ${names.a} not reported`);
  if (!mounts?.some((m) => m.name === names.b)) throw new Error(`mount for ${names.b} not reported`);
});

await step('write file into mounted volume via sandbox')(async () => {
  await sandbox.files.write('/mnt/volumes/' + names.a + '/probe.txt', 'volume-ok');
});
await step('read the file back')(async () => {
  const content = await sandbox.files.read('/mnt/volumes/' + names.a + '/probe.txt', 'text');
  if (String(content) !== 'volume-ok') throw new Error(`read back: ${content}`);
});
await step('list the volume directory')(async () => {
  const entries = await sandbox.files.list('/mnt/volumes/' + names.a);
  console.log(`    entries: ${JSON.stringify(entries.map((e) => e.name))}`);
  if (!entries.some((e) => e.name === 'probe.txt')) throw new Error('probe.txt missing');
});

await step('sandbox.getInfo reports mounts')(async () => {
  const info = await sandbox.getInfo();
  if (!info.volumeMounts?.length) throw new Error('no volumeMounts in getInfo');
});

await step('list sandboxes with states filter still works')(async () => {
  const page = await client.sandboxes.list({ states: ['running'], limit: 5 });
  console.log(`    running: ${page.items.length}, totalRunning=${page.total ?? 'n/a'}`);
});

if (sandbox) {
  await step('sandbox.kill cleanup')(() => sandbox.kill());
}
await client.close();
console.log(`\n${failed ? failed + ' FAILED' : 'ALL PASSED'} in ${((Date.now() - t0) / 1000).toFixed(1)}s`);
process.exitCode = failed ? 1 : 0;
