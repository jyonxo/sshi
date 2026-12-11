# NAS SSH Console

A browser-based **SSH terminal** and **SFTP file manager** (upload / download / rename / delete / new folder,
drag-and-drop) for a UGREEN NASync **DH2300** running UGOS Pro. Built with Vite + xterm.js + ssh2.

## Research findings (why this is not a UGOS "plugin")

- UGOS Pro has **no public third-party plugin SDK**, and nothing indicates it uses Vite for plugins. Only
  UGREEN's own apps and its Docker/app center exist. I could not find developer docs for a plugin API.
- **SSH is already built in**: UGOS Control Panel → Terminal → *Enable SSH Service* (default port 22), then
  `sudo -i` for root. ([UGREEN guide](https://nas.ugreen.com/blogs/how-to/connect-nas-ssh-root-access))
- The DH2300 is Debian 12 based, and UGREEN says it does **not officially support Docker** and holds many apt
  packages, so installing a server app on the NAS is fragile and could break on firmware updates.

So instead of injecting code into UGOS, this runs on **your PC** and talks to the NAS over standard SSH/SFTP.
Nothing is installed on the NAS and firmware updates can't break it.

## Setup

1. On the NAS: Control Panel → Terminal → enable SSH.
2. On your PC (Node 20+):
   ```bash
   npm install
   npm run build
   npm start        # open http://localhost:8022
   ```
   For development with hot reload: `npm run dev` (UI at http://localhost:5173).
3. Connect to `192.168.1.2`, port 22, with your UGOS admin username and password (or a private key).

## Security

- Listens on `127.0.0.1` only; rejects non-localhost `Host`/`Origin` headers (DNS-rebinding / CSRF).
- Every API call needs a random per-session bearer token; credentials are kept only in memory.
- Host keys: first connect shows the fingerprint to confirm (stored in `~/.nas-ssh-console-hosts.json`);
  a changed key is refused.
- Don't expose port 8022 beyond localhost. Keep SSH on the NAS off the public internet.

## Tests

`npm test` runs an end-to-end test against a fake SSH/SFTP server (needs `python3` + `pip install asyncssh`).
It covers auth, host-key trust/mismatch, 3 MB upload/download, rename, delete and the terminal.
**Not yet tested against a real DH2300** or in a real browser session beyond page load.
