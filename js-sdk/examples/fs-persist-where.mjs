// Differential probe: where does fs-only data survive? /tmp (tmpfs?) vs /root (rootfs) vs syncfs.
const { DevBox } = await import('../dist/index.js');
const c = new DevBox({
  apiKey: process.env.DEVBOX_API_KEY,
  apiUrl: process.env.DEVBOX_API_URL,
  requestTimeoutMs: 120_000,
});
const tpl = 'tpl-devbox-base-dev';
let s = await c.sandboxes.create(tpl, { timeout: 600 });
console.log('sandbox:', s.info.sandboxId);
// write markers to several locations
await s.files.write('/root/mark-root', 'R');
await s.files.write('/tmp/mark-tmp', 'T');
await s.files.write('/home/mark-home', 'H');
// verify they exist pre-pause
for (const p of ['/root/mark-root', '/tmp/mark-tmp', '/home/mark-home']) {
  console.log('pre :', p, '=', JSON.stringify(await s.files.read(p)));
}
// envd syncfs if available (POST /syncfs from the envd feature)
try {
  await s.commands.run('sync || true');
} catch {}
await s.pause({ mode: 'filesystem' });
console.log('paused fs-only');
const r = await c.sandboxes.connect(s.info.sandboxId, { timeout: 600, onResume: 'reboot' });
console.log('cold boot:', r.info.state);
for (const p of ['/root/mark-root', '/tmp/mark-tmp', '/home/mark-home']) {
  try {
    const v = await r.files.read(p);
    console.log('post:', p, '=', JSON.stringify(v));
  } catch (e) {
    console.log('post:', p, 'MISSING (' + e.statusCode + ')');
  }
}
await r.kill().catch(() => {});
await c.close();
