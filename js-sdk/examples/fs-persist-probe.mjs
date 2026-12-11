// Precise fs-only data-persistence probe: write -> read -> fs-only pause -> cold boot -> read/list.
const { DevBox } = await import('../dist/index.js');
const c = new DevBox({
  apiKey: process.env.DEVBOX_API_KEY,
  apiUrl: process.env.DEVBOX_API_URL,
  requestTimeoutMs: 120_000,
});
const tpl = 'tpl-devbox-base-dev';
let s = await c.sandboxes.create(tpl, { timeout: 600 });
console.log('sandbox:', s.info.sandboxId);
await s.files.write('/tmp/snap-marker', 'before-pause');
const pre = await s.files.read('/tmp/snap-marker');
console.log('1) read after write (running):', JSON.stringify(String(pre)));
await s.pause({ mode: 'filesystem' });
console.log('2) paused fs-only');
const r = await c.sandboxes.connect(s.info.sandboxId, { timeout: 600, onResume: 'reboot' });
console.log('3) cold boot state:', r.info.state);
try {
  const post = await r.files.read('/tmp/snap-marker', 'text');
  console.log('4) read after fs-only cycle:', JSON.stringify(String(post)));
} catch (e) {
  console.log('4) read after fs-only cycle FAILED:', e.statusCode, e.message.slice(0, 100));
}
try {
  const ls = await r.files.list('/tmp');
  console.log('5) /tmp listing:', JSON.stringify(ls.map((x) => x.name)));
} catch (e) {
  console.log('5) list err:', e.message.slice(0, 80));
}
// also compare full-memory path on a second sandbox
let s2 = await c.sandboxes.create(tpl, { timeout: 600 });
await s2.files.write('/tmp/snap-marker', 'before-pause');
await s2.pause(); // full memory
const r2 = await c.sandboxes.connect(s2.info.sandboxId, { timeout: 600 });
try {
  const post2 = await r2.files.read('/tmp/snap-marker');
  console.log('6) read after FULL-memory cycle:', JSON.stringify(String(post2)));
} catch (e) {
  console.log('6) read after full cycle FAILED:', e.statusCode, e.message.slice(0, 100));
}
await r.kill().catch(() => {});
await r2.kill().catch(() => {});
await c.close();
