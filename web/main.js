import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import './style.css';

const $ = (s) => document.querySelector(s);
let token = null, cwd = '/', term, fit, ws;

const api = async (url, opts = {}) => {
  const r = await fetch(url, { ...opts, headers: { ...(opts.headers || {}), Authorization: 'Bearer ' + token } });
  const j = r.headers.get('content-type')?.includes('json') ? await r.json() : null;
  if (!r.ok) throw new Error(j?.error || r.statusText);
  return j;
};
const post = (url, body) => api(url, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
const say = (m) => ($('#status').textContent = m);

async function connect(body) {
  const r = await fetch('/api/connect', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  const j = await r.json();
  if (r.status === 412) {
    if (!confirm(`First connection to ${body.host}.\nHost key fingerprint:\n${j.fingerprint}\n\nTrust this host?`)) throw new Error('Host not trusted');
    return connect({ ...body, trust: j.fingerprint });
  }
  if (!r.ok) throw new Error(j.error);
  return j;
}

$('#loginForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = Object.fromEntries(new FormData(e.target));
  $('#loginMsg').textContent = 'Connecting…';
  try {
    const j = await connect(f);
    token = j.token; $('#label').textContent = j.label;
    $('#login').hidden = true; $('#app').hidden = false;
    f.password = f.privateKey = ''; e.target.reset();
    startTerm(); list('.');
  } catch (err) { $('#loginMsg').textContent = err.message; }
});

function startTerm() {
  term = new Terminal({ cursorBlink: true, fontSize: 14, theme: { background: '#14161a' } });
  fit = new FitAddon(); term.loadAddon(fit);
  $('#term').innerHTML = ''; term.open($('#term')); fit.fit();
  ws = new WebSocket(`ws://${location.host}/ws/term?token=${token}&cols=${term.cols}&rows=${term.rows}`);
  ws.binaryType = 'arraybuffer';
  ws.onmessage = (e) => term.write(new Uint8Array(e.data));
  ws.onclose = () => term.write('\r\n[connection closed]\r\n');
  term.onData((d) => ws.readyState === 1 && ws.send(JSON.stringify({ t: 'd', d })));
  term.onResize(({ cols, rows }) => ws.readyState === 1 && ws.send(JSON.stringify({ t: 'r', cols, rows })));
  new ResizeObserver(() => $('#term').offsetParent && fit.fit()).observe($('#term'));
  term.focus();
}

document.querySelectorAll('nav button').forEach((b) => b.addEventListener('click', () => {
  document.querySelectorAll('nav button').forEach((x) => x.classList.toggle('on', x === b));
  $('#term').hidden = b.dataset.tab !== 'term'; $('#files').hidden = b.dataset.tab !== 'files';
  if (b.dataset.tab === 'term') { fit.fit(); term.focus(); }
}));
$('#logout').onclick = async () => { try { await post('/api/disconnect'); } catch {} location.reload(); };

const join = (a, b) => (a.endsWith('/') ? a : a + '/') + b;
const fmt = (n) => { const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; while (n >= 1024 && i < 4) { n /= 1024; i++; } return n.toFixed(i ? 1 : 0) + ' ' + u[i]; };

async function list(path) {
  try {
    const j = await api('/api/fs/list?path=' + encodeURIComponent(path));
    cwd = j.path; $('#path').value = cwd; say(`${j.entries.length} items`);
    const tb = $('#rows'); tb.innerHTML = '';
    for (const e of j.entries) {
      const tr = document.createElement('tr');
      const full = join(cwd, e.name);
      const name = document.createElement('td'); name.className = 'name';
      name.textContent = (e.dir ? '📁 ' : '📄 ') + e.name;
      name.onclick = () => (e.dir ? list(full) : download(full));
      const sz = Object.assign(document.createElement('td'), { className: 'sz', textContent: e.dir ? '' : fmt(e.size) });
      const mt = Object.assign(document.createElement('td'), { className: 'mt', textContent: new Date(e.mtime * 1000).toLocaleString() });
      const act = document.createElement('td');
      const mk = (t, fn) => { const b = document.createElement('button'); b.textContent = t; b.onclick = fn; act.append(b, ' '); };
      if (!e.dir) mk('Download', () => download(full));
      mk('Rename', async () => { const n = prompt('New name', e.name); if (n && n !== e.name) await run(() => post('/api/fs/rename', { from: full, to: join(cwd, n) })); });
      mk('Delete', async () => { if (confirm(`Delete ${full}${e.dir ? ' and everything in it' : ''}?`)) await run(() => post('/api/fs/delete', { path: full })); });
      tr.append(name, sz, mt, act); tb.append(tr);
    }
  } catch (err) { say('Error: ' + err.message); }
}
const run = async (fn) => { try { await fn(); await list(cwd); } catch (e) { say('Error: ' + e.message); } };
const download = (path) => { const a = document.createElement('a'); a.href = `/api/fs/download?token=${token}&path=${encodeURIComponent(path)}`; a.click(); };

async function upload(files) {
  for (const f of files) {
    say(`Uploading ${f.name}…`);
    try { await api('/api/fs/upload?path=' + encodeURIComponent(join(cwd, f.name)), { method: 'PUT', body: f }); }
    catch (e) { say('Upload failed: ' + e.message); return; }
  }
  say('Upload complete'); list(cwd);
}

$('#up').onclick = () => list(join(cwd, '..'));
$('#refresh').onclick = () => list(cwd);
$('#path').addEventListener('keydown', (e) => e.key === 'Enter' && list(e.target.value));
$('#mkdir').onclick = () => { const n = prompt('Folder name'); if (n) run(() => post('/api/fs/mkdir', { path: join(cwd, n) })); };
$('#uploadBtn').onclick = () => $('#uploadInput').click();
$('#uploadInput').onchange = (e) => { upload([...e.target.files]); e.target.value = ''; };
const drop = $('#drop');
drop.addEventListener('dragover', (e) => { e.preventDefault(); drop.classList.add('over'); });
drop.addEventListener('dragleave', () => drop.classList.remove('over'));
drop.addEventListener('drop', (e) => { e.preventDefault(); drop.classList.remove('over'); upload([...e.dataTransfer.files]); });
