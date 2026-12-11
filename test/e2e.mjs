// End-to-end test: backend <-> fake SSH/SFTP server. Run with: npm test (needs python3 + asyncssh)
import { spawn } from 'node:child_process';
import { mkdtempSync, writeFileSync, readFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import WebSocket from 'ws';
import assert from 'node:assert/strict';

const dir = mkdtempSync(join(tmpdir(), 'nas-'));
const env = { ...process.env, PORT: '18022', NAS_HOSTS_FILE: join(dir, 'hosts.json') };
const procs = [spawn('python3', ['test/fake_nas.py', '12222'], { stdio: ['ignore', 'pipe', 'inherit'] }), spawn('node', ['server/index.js'], { env, stdio: 'inherit' })];
const done = (c) => { procs.forEach((p) => p.kill()); process.exit(c); };
await new Promise((r) => procs[0].stdout.once('data', r));
await new Promise((r) => setTimeout(r, 800));

const B = 'http://localhost:18022';
const J = (path, body, tok) => fetch(B + path, { method: 'POST', headers: { 'Content-Type': 'application/json', ...(tok && { Authorization: 'Bearer ' + tok }) }, body: JSON.stringify(body) });
try {
  const creds = { host: '127.0.0.1', port: 12222, username: 'admin', password: 'secret' };
  let r = await J('/api/connect', creds); assert.equal(r.status, 412, 'unknown host needs trust');
  const { fingerprint } = await r.json();
  r = await J('/api/connect', { ...creds, password: 'bad', trust: fingerprint }); assert.equal(r.status, 401, 'bad password rejected');
  r = await J('/api/connect', { ...creds, trust: fingerprint }); assert.equal(r.status, 200);
  const { token } = await r.json();
  const H = { Authorization: 'Bearer ' + token };

  const base = join(dir, 'remote'); await J('/api/fs/mkdir', { path: base }, token);
  const payload = Buffer.alloc(3_000_000, 'abc');
  r = await fetch(`${B}/api/fs/upload?path=${encodeURIComponent(base + '/big.bin')}`, { method: 'PUT', headers: H, body: payload }); assert.equal(r.status, 200);
  assert.equal(readFileSync(base + '/big.bin').length, payload.length, 'upload landed intact');
  const ls = await (await fetch(`${B}/api/fs/list?path=${encodeURIComponent(base)}`, { headers: H })).json();
  assert.deepEqual(ls.entries.map((e) => e.name), ['big.bin']);
  const dl = Buffer.from(await (await fetch(`${B}/api/fs/download?token=${token}&path=${encodeURIComponent(base + '/big.bin')}`)).arrayBuffer());
  assert.ok(dl.equals(payload), 'download matches');
  await J('/api/fs/rename', { from: base + '/big.bin', to: base + '/r.bin' }, token); assert.ok(existsSync(base + '/r.bin'));
  assert.equal((await J('/api/fs/delete', { path: '/' }, token)).status, 400);
  await J('/api/fs/delete', { path: base }, token); assert.ok(!existsSync(base), 'delete works');

  const ws = new WebSocket(`ws://localhost:18022/ws/term?token=${token}`);
  let out = ''; ws.on('message', (d) => (out += d));
  await new Promise((r) => ws.on('open', r));
  ws.send(JSON.stringify({ t: 'd', d: 'hello\r' }));
  await new Promise((r) => setTimeout(r, 800));
  assert.match(out, /got:hello/, 'terminal round trip');

  // changed host key must be refused
  writeFileSync(env.NAS_HOSTS_FILE, JSON.stringify({ '127.0.0.1:12222': 'SHA256:wrong' }));
  r = await J('/api/connect', creds); assert.equal(r.status, 409, 'MITM detection');
  console.log('ALL TESTS PASSED'); done(0);
} catch (e) { console.error(e, JSON.stringify(typeof out!=='undefined'?out:'')); done(1); }
