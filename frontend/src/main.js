import UGOSCore from '@ugreen-nas/core';
import cloudWindow from '@ugreen-nas/core/cloudWindow';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import '@xterm/xterm/css/xterm.css';
import './style.css';

const $ = (s) => document.querySelector(s);
let session = null, ugToken = null, cwd = '/', term, fit, termId = null, alive = false;

// ---- UGOS integration: the gateway authenticates requests that carry Ugreen-Ttk ----
try { UGOSCore.init(); } catch { /* running outside UGOS (dev) */ }
async function refreshToken() {
  // useCapacity never settles outside UGOS (its default timeout is off), so bound it.
  try { ugToken = (await cloudWindow.useCapacity('getThirdToken', undefined, 3000))?.third_token || null; } catch { ugToken = null; }
}

const api = async (path, opts = {}) => {
  const url = '/api' + path + (session ? (path.includes('?') ? '&' : '?') + 's=' + session : '');
  const r = await fetch(url, { ...opts, headers: { ...(opts.headers || {}), ...(ugToken ? { 'Ugreen-Ttk': ugToken } : {}) } });
  if (r.status === 401 && session && !opts._retried) { await refreshToken(); return api(path, { ...opts, _retried: true }); }
  const isJson = r.headers.get('content-type')?.includes('json');
  const j = isJson ? await r.json() : null;
  if (!r.ok) throw new Error(j?.error || r.statusText);
  return opts.raw ? r : j;
};
const post = (path, body) => api(path, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: body ? JSON.stringify(body) : undefined });
const say = (m) => ($('#status').textContent = m);

// ---- login ----
$('#loginForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const f = Object.fromEntries(new FormData(e.target));
  $('#loginMsg').textContent = 'Connecting…';
  try {
    await refreshToken();
    const j = await api('/connect', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...f, port: Number(f.port) }) });
    session = j.session; $('#label').textContent = j.label;
    e.target.reset();
    $('#login').hidden = true; $('#app').hidden = false;
    startTerm(); list('');
  } catch (err) { $('#loginMsg').textContent = err.message; }
});

// ---- terminal (long-poll transport) ----
const b64 = (s) => Uint8Array.from(atob(s), (c) => c.charCodeAt(0));
async function startTerm() {
  term = new Terminal({ cursorBlink: true, fontSize: 14, theme: { background: '#14161a' } });
  fit = new FitAddon(); term.loadAddon(fit);
  $('#term').innerHTML = ''; term.open($('#term')); fit.fit();
  termId = (await api(`/term/open?cols=${term.cols}&rows=${term.rows}`, { method: 'POST' })).id;
  alive = true;
  // Keystrokes are queued and sent in order so fast typing/paste is never reordered.
  let chain = Promise.resolve();
  term.onData((d) => { chain = chain.then(() => api(`/term/write?id=${termId}`, { method: 'POST', body: d })).catch(() => {}); });
  term.onResize(({ cols, rows }) => api(`/term/resize?id=${termId}&cols=${cols}&rows=${rows}`, { method: 'POST' }).catch(() => {}));
  new ResizeObserver(() => $('#term').offsetParent && fit.fit()).observe($('#term'));
  term.focus();
  let from = 0, fails = 0;
  while (alive) {
    try {
      const j = await api(`/term/read?id=${termId}&from=${from}`);
      fails = 0; from = j.next;
      if (j.data) term.write(b64(j.data));
      if (j.closed) { term.write('\r\n[session closed]\r\n'); break; }
    } catch (e) {
      if (++fails > 5 || !alive) { term.write('\r\n[connection lost]\r\n'); break; }
      await new Promise((r) => setTimeout(r, 1000 * fails));
    }
  }
}

document.querySelectorAll('nav button').forEach((b) => b.addEventListener('click', () => {
  document.querySelectorAll('nav button').forEach((x) => x.classList.toggle('on', x === b));
  $('#term').hidden = b.dataset.tab !== 'term'; $('#files').hidden = b.dataset.tab !== 'files';
  if (b.dataset.tab === 'term') { fit.fit(); term.focus(); }
}));
$('#logout').onclick = async () => { alive = false; try { await post('/disconnect'); } catch {} location.reload(); };

// ---- files ----
const join = (a, b) => (a.endsWith('/') ? a : a + '/') + b;
const fmt = (n) => { const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0; while (n >= 1024 && i < 4) { n /= 1024; i++; } return n.toFixed(i ? 1 : 0) + ' ' + u[i]; };
const enc = encodeURIComponent;

async function list(path) {
  try {
    const j = await api('/fs/list?path=' + enc(path));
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
      mk('Rename', async () => { const n = prompt('New name', e.name); if (n && n !== e.name) await run(() => post('/fs/rename', { from: full, to: join(cwd, n) })); });
      mk('Delete', async () => { if (confirm(`Delete ${full}${e.dir ? ' and everything in it' : ''}?`)) await run(() => post('/fs/delete', { path: full })); });
      tr.append(name, sz, mt, act); tb.append(tr);
    }
  } catch (err) { say('Error: ' + err.message); }
}
const run = async (fn) => { try { await fn(); await list(cwd); } catch (e) { say('Error: ' + e.message); } };

// Anchors can't send the auth header, so download via fetch. Where the File System Access API is
// usable the bytes stream straight to disk; otherwise (older browsers, cross-origin iframes such
// as the UGOS desktop window) they are buffered in memory and saved as a blob.
async function download(path) {
  const name = path.split('/').pop();
  try {
    let handle = null;
    if (window.showSaveFilePicker) {
      // Must run first, while the click's user activation is still valid.
      try { handle = await window.showSaveFilePicker({ suggestedName: name }); }
      catch (e) { if (e.name === 'AbortError') return; /* blocked here: fall back to blob */ }
    }
    say(`Downloading ${name}…`);
    const r = await api('/fs/download?path=' + enc(path), { raw: true });
    if (handle) {
      await r.body.pipeTo(await handle.createWritable());
    } else {
      const url = URL.createObjectURL(await r.blob());
      Object.assign(document.createElement('a'), { href: url, download: name }).click();
      setTimeout(() => URL.revokeObjectURL(url), 10000);
    }
    say(`Downloaded ${name}`);
  } catch (e) { say('Download failed: ' + e.message); }
}

async function upload(files) {
  for (const f of files) {
    say(`Uploading ${f.name}…`);
    try { await api('/fs/upload?path=' + enc(join(cwd, f.name)), { method: 'PUT', body: f }); }
    catch (e) { say('Upload failed: ' + e.message); return; }
  }
  await list(cwd); say('Upload complete');
}

$('#up').onclick = () => list(join(cwd, '..'));
$('#refresh').onclick = () => list(cwd);
$('#path').addEventListener('keydown', (e) => e.key === 'Enter' && list(e.target.value));
$('#mkdir').onclick = () => { const n = prompt('Folder name'); if (n) run(() => post('/fs/mkdir', { path: join(cwd, n) })); };
$('#uploadBtn').onclick = () => $('#uploadInput').click();
$('#uploadInput').onchange = (e) => { upload([...e.target.files]); e.target.value = ''; };
const drop = $('#drop');
drop.addEventListener('dragover', (e) => { e.preventDefault(); drop.classList.add('over'); });
drop.addEventListener('dragleave', () => drop.classList.remove('over'));
drop.addEventListener('drop', (e) => { e.preventDefault(); drop.classList.remove('over'); upload([...e.dataTransfer.files]); });
