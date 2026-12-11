// NAS SSH Console backend. Runs on YOUR computer (not on the NAS), bound to localhost only.
// Bridges the browser UI to the NAS over SSH (terminal) and SFTP (files).
import express from 'express';
import { createServer } from 'node:http';
import { randomBytes, createHash, timingSafeEqual } from 'node:crypto';
import { readFileSync, writeFileSync, existsSync, createReadStream } from 'node:fs';
import { homedir } from 'node:os';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import { Client } from 'ssh2';
import { WebSocketServer } from 'ws';

const PORT = Number(process.env.PORT || 8022);
const HOST = '127.0.0.1';
const HOSTS_FILE = process.env.NAS_HOSTS_FILE || join(homedir(), '.nas-ssh-console-hosts.json');
const here = dirname(fileURLToPath(import.meta.url));
const DIST = join(here, '..', 'dist');

const sessions = new Map(); // token -> { conn, sftp, label }

const loadHosts = () => (existsSync(HOSTS_FILE) ? JSON.parse(readFileSync(HOSTS_FILE, 'utf8')) : {});
const saveHost = (k, fp) => writeFileSync(HOSTS_FILE, JSON.stringify({ ...loadHosts(), [k]: fp }, null, 2), { mode: 0o600 });
const fingerprint = (key) => 'SHA256:' + createHash('sha256').update(key).digest('base64').replace(/=+$/, '');
const shq = (s) => `'${String(s).replace(/'/g, `'\\''`)}'`;

// Only allow requests addressed to localhost: blocks DNS-rebinding and cross-site abuse.
const okHost = (h = '') => /^(localhost|127\.0\.0\.1)(:\d+)?$/.test(h);
const okOrigin = (o) => !o || okHost(new URL(o).host);

const app = express();
app.disable('x-powered-by');
app.use((req, res, next) => {
  if (!okHost(req.headers.host) || !okOrigin(req.headers.origin)) return res.status(403).end('forbidden');
  next();
});

const getSession = (req, res, next) => {
  const t = req.headers.authorization?.replace(/^Bearer /, '') || req.query.token;
  const s = t && sessions.get(String(t));
  if (!s) return res.status(401).json({ error: 'not connected' });
  req.sess = s;
  next();
};
const wrap = (fn) => (req, res) => fn(req, res).catch((e) => !res.headersSent && res.status(500).json({ error: e.message }));
const p = (fn, ...a) => new Promise((ok, no) => fn(...a, (e, r) => (e ? no(e) : ok(r))));

app.post('/api/connect', express.json(), (req, res) => {
  const { host, port = 22, username, password, privateKey, passphrase, trust } = req.body || {};
  if (!host || !username) return res.status(400).json({ error: 'host and username required' });
  const hostKey = `${host}:${port}`;
  const conn = new Client();
  let done = false;
  const fail = (code, body) => { if (done) return; done = true; conn.end(); res.status(code).json(body); };
  conn
    .on('ready', async () => {
      try {
        const sftp = await p(conn.sftp.bind(conn));
        const token = randomBytes(24).toString('hex');
        sessions.set(token, { conn, sftp, label: `${username}@${host}` });
        conn.on('close', () => sessions.delete(token));
        done = true;
        res.json({ token, label: `${username}@${host}` });
      } catch (e) { fail(500, { error: 'SFTP unavailable: ' + e.message }); }
    })
    .on('error', (e) => fail(e.level === 'client-authentication' ? 401 : 502, { error: e.message }))
    .connect({
      host, port: Number(port), username, password: password || undefined,
      privateKey: privateKey || undefined, passphrase: passphrase || undefined,
      readyTimeout: 15000, keepaliveInterval: 15000,
      hostVerifier: (key) => {
        const fp = fingerprint(key);
        const known = loadHosts()[hostKey];
        if (known) {
          if (known === fp) return true;
          fail(409, { error: 'HOST KEY CHANGED for ' + hostKey + ' (possible MITM). Expected ' + known + ' got ' + fp });
          return false;
        }
        if (trust === fp) { saveHost(hostKey, fp); return true; }
        fail(412, { needsTrust: true, fingerprint: fp });
        return false;
      },
    });
});

app.post('/api/disconnect', getSession, (req, res) => { req.sess.conn.end(); res.json({ ok: true }); });

app.get('/api/fs/list', getSession, wrap(async (req, res) => {
  const path = String(req.query.path || '.');
  const real = await p(req.sess.sftp.realpath.bind(req.sess.sftp), path);
  const list = await p(req.sess.sftp.readdir.bind(req.sess.sftp), real);
  const entries = list.map((e) => ({
    name: e.filename,
    dir: (e.attrs.mode & 0o170000) === 0o040000,
    link: (e.attrs.mode & 0o170000) === 0o120000,
    size: e.attrs.size, mtime: e.attrs.mtime, mode: e.attrs.mode & 0o7777,
  })).sort((a, b) => b.dir - a.dir || a.name.localeCompare(b.name));
  res.json({ path: real, entries });
}));

app.get('/api/fs/download', getSession, wrap(async (req, res) => {
  const path = String(req.query.path);
  const st = await p(req.sess.sftp.stat.bind(req.sess.sftp), path);
  if ((st.mode & 0o170000) === 0o040000) return res.status(400).json({ error: 'is a directory' });
  res.setHeader('Content-Length', st.size);
  res.setHeader('Content-Type', 'application/octet-stream');
  res.setHeader('Content-Disposition', `attachment; filename*=UTF-8''${encodeURIComponent(path.split('/').pop())}`);
  req.sess.sftp.createReadStream(path).on('error', () => res.destroy()).pipe(res);
}));

// Raw-body upload: streams straight to the NAS, so large files never sit in memory.
app.put('/api/fs/upload', getSession, wrap(async (req, res) => {
  const path = String(req.query.path);
  await new Promise((ok, no) => {
    const w = req.sess.sftp.createWriteStream(path);
    w.on('error', no).on('close', ok);
    req.on('error', no).pipe(w);
  });
  res.json({ ok: true });
}));

app.post('/api/fs/mkdir', getSession, express.json(), wrap(async (req, res) => {
  await p(req.sess.sftp.mkdir.bind(req.sess.sftp), req.body.path);
  res.json({ ok: true });
}));
app.post('/api/fs/rename', getSession, express.json(), wrap(async (req, res) => {
  await p(req.sess.sftp.rename.bind(req.sess.sftp), req.body.from, req.body.to);
  res.json({ ok: true });
}));
app.post('/api/fs/delete', getSession, express.json(), wrap(async (req, res) => {
  const path = String(req.body.path);
  if (['/', '', '.', '..'].includes(path.replace(/\/+$/, '') || '/')) return res.status(400).json({ error: 'refusing' });
  await new Promise((ok, no) => req.sess.conn.exec(`rm -rf -- ${shq(path)}`, (e, st) => {
    if (e) return no(e);
    let err = ''; st.stderr.on('data', (d) => (err += d)); st.resume();
    st.on('close', (code) => (code ? no(new Error(err || 'rm failed')) : ok()));
  }));
  res.json({ ok: true });
}));

if (existsSync(DIST)) app.use(express.static(DIST));

const server = createServer(app);
const wss = new WebSocketServer({ noServer: true });
server.on('upgrade', (req, socket, head) => {
  const url = new URL(req.url, 'http://x');
  const s = sessions.get(url.searchParams.get('token') || '');
  if (url.pathname !== '/ws/term' || !s || !okHost(req.headers.host) || !okOrigin(req.headers.origin)) return socket.destroy();
  wss.handleUpgrade(req, socket, head, (ws) => {
    const cols = Number(url.searchParams.get('cols')) || 80, rows = Number(url.searchParams.get('rows')) || 24;
    let stream = null;
    const queue = [];
    const handle = (m, isBin) => {
      if (isBin) return stream.write(m);
      const msg = JSON.parse(m.toString());
      if (msg.t === 'r') stream.setWindow(msg.rows, msg.cols, 0, 0);
      else if (msg.t === 'd') stream.write(msg.d);
    };
    // Register immediately: the browser may send input before the SSH shell channel is open.
    ws.on('message', (m, isBin) => (stream ? handle(m, isBin) : queue.push([m, isBin])));
    ws.on('close', () => stream?.close());
    s.conn.shell({ term: 'xterm-256color', cols, rows }, (err, st) => {
      if (err) { ws.close(1011, err.message); return; }
      stream = st;
      st.on('data', (d) => ws.readyState === 1 && ws.send(d, { binary: true }));
      st.on('close', () => ws.close());
      queue.splice(0).forEach(([m, b]) => handle(m, b));
    });
  });
});

server.listen(PORT, HOST, () => console.log(`NAS SSH Console on http://localhost:${PORT}`));
