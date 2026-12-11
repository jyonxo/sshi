# NAS SSH Console — a native UGOS Pro app

A web **terminal** and **file manager** that runs on your UGREEN NAS as an installable UGOS Pro app
(`.upk`). It opens as a window on the UGOS desktop.

- **Terminal:** a real login shell on the NAS. The backend SSHes to the NAS's own sshd on `127.0.0.1`
  with the account you sign in with, so you get that user's real shell (and `sudo`), not the app's
  restricted sandbox.
- **Files:** browse, upload (drag-and-drop), download, rename, delete, new folder over SFTP, streamed
  so large files aren't held in memory.

Built per the [UGREEN developer docs](https://developer.ugnas.com/sg/doc/backend/quick-start/develop):
Go backend + Vite frontend (using UGREEN's `@ugreen-nas/builder-open` plugin and `@ugreen-nas/core`),
packaged with `ugcli`.

## Option A (no UGREEN authorization needed): run it as a container or binary on a PC

The same code also runs **standalone**, outside UGOS. It then serves the UI itself and connects over SSH to
the NAS you name. This avoids the developer-authorization requirement entirely.

```bash
# set NASSSH_TARGET in docker-compose.yml to your NAS (default 192.168.1.2), then:
docker compose up -d --build        # open http://localhost:8022
```

Sign in with your NAS username/password; SSH must be enabled on the NAS (Control Panel -> Terminal).

- **On the NAS itself:** UGREEN doesn't officially support Docker on the DH2300, but if you have installed it
  yourself, use `docker-compose.nas.yml` (host networking, reaches the NAS's own sshd on 127.0.0.1) and see
  the Tailscale notes in that file. Otherwise run it on a PC or other Docker host with `docker-compose.yml`.
- The login page is protected only by your NAS's SSH login. The compose file publishes the port on
  `127.0.0.1` only; if you expose it to your LAN, put it behind a VPN or reverse proxy with auth.
- Without Docker: `cd frontend && npm run build`, build `backend/`, then run with
  `NASSSH_STANDALONE=1 NASSSH_WWW=../frontend/dist NASSSH_TARGET=192.168.1.2 APP_HTTP_PORT=8022 ./nas_ssh_console`.
- Status: the Go tests cover standalone mode and I smoke-tested the binary with these env vars, but the
  **Docker image itself has not been built** (no Docker daemon in my environment).

## Option B: native UGOS app (needs developer authorization)

## Layout

| Path | What |
|---|---|
| `backend/` | Go service (`x/crypto/ssh`, `pkg/sftp`). Listens on a loopback dynamic port; UGOS gateway proxies `/api/*` to it |
| `frontend/` | Vite + xterm.js UI |
| `project.yaml` | UGOS app manifest (`ugcli`) |
| `rootfs_common/`, `rootfs_{amd64,arm64}/` | Package contents (built artefacts are git-ignored) |
| `scripts/build.sh` | Builds frontend + both backends and runs `ugcli check` / `ugcli pack` |

## Build

Needs Linux (so file modes are right), Node 20+, Go (1.26; Go will fetch the toolchain automatically
if yours is older), and [`ugcli`](https://developer.ugnas.com/sg/doc/tools/ugcli).

```bash
./scripts/build.sh 1     # argument = build number
```

Output: `build_dir/pkgs/upk/{amd64,arm64}_nasync_com.personal.jyonxo.sshconsole_0.1.0.0001.upk`

**Your DH2300 uses an RK3576 — that is ARM64, so install the `arm64_…` package** (the `amd64_…` one is for
x86 NAS models). The *build machine* can be amd64; the script cross-compiles both.

## Install on the NAS

1. Firmware must be **UGOS Pro 1.18.0.0000 or later** (dynamic-port apps; check Control Panel → About).
2. Get **developer authorization** for the device ([docs](https://developer.ugnas.com/sg/doc/backend/quick-start/prepare)):
   email UGREEN your serial number, MAC address and admin username; rename the file they return to
   `ugdev.sig`, put it in the admin's Personal Folder, then (1.16+) App Center → Settings → App Development
   Settings → Authorize.
3. Enable SSH: Control Panel → Terminal → Enable SSH Service (port 22).
4. App Center → manual install → pick the `arm64_…upk`.
5. Open **SSH Console**, sign in with your NAS username/password (or paste a private key).

## Security design

- Only UGOS **administrators** can open it (`only_admin`, and the backend rejects any request whose
  gateway-injected `Ugreen-User-Type` isn't `admin`). The backend listens on `127.0.0.1` only, so the
  gateway is the sole way in and the identity headers can't be forged from the network.
- It is **not a general SSH proxy**: the target is hard-wired to the NAS itself (`127.0.0.1`).
- You still authenticate to sshd, so the app grants no access you don't already have via SSH.
- A session token is bound to the UGOS user who created it; other users can't use it.
- sshd's host key is pinned on first use (in the app's data dir); a changed key is refused.
- Credentials live only in memory for the life of the session; nothing is written to disk.
- The package declares `NETWORK.ACCESS_INTERNET` (the platform's permission for opening network
  connections) and shows an install-time risk message.

## Notes on how it works

- The terminal uses **HTTP long-polling** (output buffered server-side by byte offset) rather than
  WebSockets, because the UGOS gateway authenticates via a request header the browser can't attach to a
  WebSocket. Downloads are likewise fetched with the header, then saved.
- Run the UI locally without a NAS: start the backend with `NASSSH_DEV_NOAUTH=1` (port 21010) and
  `cd frontend && npm run dev`. **Never** set that variable in the package.

## Tests

- `cd backend && go test -race ./...` — runs the backend against an in-process SSH + SFTP server:
  auth, non-admin rejection, session hijack protection, 3 MB upload/overwrite/download, rename, delete
  guards, terminal round trip + resume, host-key-change refusal.
- The browser flow (login error, terminal typing, upload, download, rename, delete) was verified with
  Playwright against the real backend and a fake sshd.

## Not yet verified (needs your NAS)

I couldn't install on a real UGOS device from this environment, so these are untested:
- Installation/start under UGOS, and that the sandbox permits connecting to `127.0.0.1:22`
  (if not, the declared permission set may need adjusting).
- That the gateway forwards `/api/...` with the path intact (the backend accepts it with or without the
  `/api` prefix) and sets `Ugreen-User-*` headers as documented.
- The `getThirdToken` login flow inside the UGOS desktop window.
- Whether sshd on UGOS permits password login for your user.
