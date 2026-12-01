# Security model

Hangar deliberately fronts paid subscription accounts, so its default
posture is: **a fresh instance is reachable by nobody but the machine it
runs on, until a human says otherwise.**

## Bootstrap: loopback lock

While `admin.password_hash` is empty (first run):

- The panel and admin API are open by definition — that is the only way a
  first-run wizard can work — so the listener is forced to **loopback**
  (`127.0.0.1:<port>`), whatever `server.bind` says.
- The rule cannot be bypassed from the command line: `--bind` may change
  the port or pick another loopback host (`--bind :9999` →
  `127.0.0.1:9999`, `--bind [::1]:9999` works verbatim), but a wide host
  (`--bind 0.0.0.0:1234`) is narrowed to `127.0.0.1:1234`. The flag may
  narrow, never widen.
- The boot log says all of this and prints the exact curl to finish setup.

Setting the password ends the first-run state. On the next start the
configured bind applies verbatim.

## Setting the admin password

Two supported paths, same result (bcrypt hash in `admin.password_hash`):

1. **Interactive wizard** — `hangar serve` on a TTY with no password set
   prompts immediately: type blind, confirm, minimum 8 characters. Three
   failed attempts abort serve rather than start unprotected. After it
   writes the hash, the instance binds as configured.
2. **Headless bootstrap** — start without a TTY (pipe, ssh, systemd):
   loopback-only bind plus a printed one-liner:

   ```sh
   curl -X POST http://127.0.0.1:8080/api/admin/password \
        -H 'Content-Type: application/json' \
        -d '{"password":"<choose-a-password>"}'
   ```

   Reachable only from the machine itself while unlocked. Restart after
   setting it to bind as configured.

The panel login page works immediately after either path. Rotating the
password later happens in the panel (Settings) with the current password
and revokes every other admin session.

## What binds mean

| Bind | Who can reach the panel/API |
|---|---|
| `127.0.0.1:8080` (default) | only processes on the same machine (ssh port-forward to use remotely) |
| `localhost:8080` | same, by name |
| `:8080` / `0.0.0.0:8080` | **every interface** — the LAN/internet, if routed. An explicit opt-in; the boot log warns each time |
| `192.168.x.y:8080` | that one interface |

A non-loopback bind with no consumer keys configured means the `/v1` faces
are open to everyone who can reach the port (lab mode, warned at boot).
Mint keys before exposing.

## Admin surface

- Single admin, bcrypt-hashed password, 24-hour session cookie
  (`hangar_admin_session`, HttpOnly). Failed logins are answered slowly
  (~0.5 s) to blunt brute force.
- Everything under `/api/admin/*` requires the session once a password
  exists; while it does not, the group is open **and the bind is
  loopback-locked** (the two rules close the same hole together).
- `GET /api/admin/auth/status` is intentionally unguarded: it answers only
  "is a password set / is this browser authed" — the login screen needs it
  before any session exists.

## Consumer API keys (`/v1` faces)

- Keys look like `sk-hangar-…`; only their **SHA-256 hash** is stored in
  config.yaml. The raw key is displayed exactly once, at mint time.
- Per-key optional `rpm` limit (429 with `Retry-After` when exceeded) and
  optional account scoping (`accounts: [...]` restricts which pool members
  the key may use).
- An enrolled machine's key (`env-<name>`) is its environment's single
  secret and machine-wide by design: it cannot be account-scoped and cannot
  be deleted on its own. Removing the environment revokes it; re-pairing
  with a fresh enroll token replaces it in place and the old raw key stops
  authenticating at once.
- Presented as `Authorization: Bearer sk-hangar-…`; hash comparison is
  constant-time.
- Zero keys configured = open proxy (lab mode). The boot log calls this
  out, loudly, when it meets a non-loopback bind.

## Credentials and files

- Provider OAuth tokens live in files under `data_dir` (never in
  config.yaml), written with restrictive permissions.
- config.yaml is written atomically at mode `0600` (it holds the password
  hash and key hashes); the previous file is kept as `config.yaml.bak`.
- The systemd unit installed by `hangar service install` sets `UMask=0077`
  so runtime-created files (usage db, auth files) stay owner-only.

## Reporting

Problems → open an issue in the repo once public. Please never post real
keys, tokens or password hashes — hashes of credentials are still
credentials.
