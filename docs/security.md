# Security model

Hangar fronts paid provider accounts, so its default posture is: **a fresh
instance is reachable by nobody but the machine it runs on, until a human
says otherwise.**

## Bootstrap: loopback lock

While `admin.password_hash` is empty (first run):

- The panel and admin API are open by definition (that is the only way a
  first-run wizard can work), so the listener is forced to **loopback**
  (`127.0.0.1:<port>`), whatever `server.bind` says.
- The rule cannot be bypassed from the command line: `--bind` may change the
  port or pick another loopback host (`--bind :9999` becomes
  `127.0.0.1:9999`; `--bind [::1]:9999` works verbatim), but a wide host
  (`--bind 0.0.0.0:1234`) is narrowed to `127.0.0.1:1234`. The flag may
  narrow, never widen.
- The boot log says all of this and prints the exact curl to finish setup.

Setting the password ends the first-run state. On the next start the
configured bind applies verbatim.

## Setting the admin password

Two supported paths, same result (bcrypt hash in `admin.password_hash`):

1. **Interactive wizard**: `hangar serve` on a TTY with no password set
   prompts immediately: type blind, confirm, minimum 8 characters. Three
   failed attempts abort serve rather than start unprotected. After it writes
   the hash, the instance binds as configured.
2. **Headless bootstrap**: start without a TTY (pipe, SSH, systemd):
   loopback-only bind plus a printed one-liner:

   ```sh
   curl -X POST http://127.0.0.1:8080/api/admin/password \
        -H 'Content-Type: application/json' \
        -d '{"password":"<choose-a-password>"}'
   ```

   Reachable only from the machine itself while unlocked. Restart after
   setting it to bind as configured.

The panel login page works immediately after either path. Rotating the
password later happens in the panel (Settings) with the current password and
revokes every other admin session.

## Login rate limiting

Failed admin password attempts are limited per **transport peer address**,
not per presented username and not by a `Forwarded-For` header:

- the first mistype is free;
- the next wrong password opens a 500 ms backoff that doubles up to 30 s;
- ten consecutive failures lock that address out for 10 minutes;
- a block answers `429` with `Retry-After`; the wait is enforced by refusing
  the next attempt before bcrypt runs, not by sleeping the request goroutine;
- a successful login clears the entry.

Because the key is the peer address, every user behind one reverse proxy or
one NAT shares the same bucket. That is deliberate: a spoofable
`X-Forwarded-For` would let an attacker rotate buckets. If the panel is
proxied for several people, the proxy should do its own authentication and
run Hangar in `gateway` mode, or expose the panel to one operator only.

## What binds mean

| Bind | Who can reach the panel/API |
|---|---|
| `127.0.0.1:8080` (default) | only processes on the same machine (SSH port-forward to use remotely) |
| `localhost:8080` | same, by name |
| `:8080` / `0.0.0.0:8080` | **every interface**: the LAN/internet, if routed. An explicit opt-in; the boot log warns each time |
| `192.168.x.y:8080` | that one interface |
| `[::1]:8080` | IPv6 loopback only |

A non-loopback bind with no consumer keys configured means the `/v1` faces
are open to everyone who can reach the port (lab mode, warned at boot). Mint
keys before exposing.

## Remote access and TLS

Plain HTTP is loopback-only. For any remote access, terminate TLS in a
reverse proxy (or use an encrypted tunnel) and put the engine on a
loopback/private hop:

```text
client --HTTPS--> TLS proxy --HTTP or HTTPS on a private link--> hangar:8080
```

The proxy owns the integrity of the client's scheme. It must overwrite
`X-Forwarded-Proto` rather than pass a client value through; Hangar uses that
header to mark the admin session cookie `Secure` when the client leg is
HTTPS.

Do not expose a gateway-protected engine directly. `admin.auth_mode: gateway`
accepts a request that carries `X-Hangar-Trust` equal to
`admin.gateway_secret`; the check is constant-time but does not know which
proxy sent it. A direct client that learns the secret can impersonate the
gateway. The required proxy contract is:

1. authenticate the human;
2. strip any client-supplied `X-Hangar-Trust`;
3. overwrite `X-Forwarded-Proto` (and any scheme/forwarding metadata it
   trusts);
4. inject `X-Hangar-Trust: <secret>` only after successful authentication,
   for the correct destination;
5. make the engine port unreachable except from that proxy.

Rotate `admin.gateway_secret` if it leaks or when a proxy is replaced.
Switching back to `password` mode clears it automatically.

## Admin surface

- Single admin, bcrypt-hashed password, 24-hour session cookie
  (`hangar_admin_session`, `HttpOnly`, `SameSite=Lax`, `Secure` when the
  client leg is HTTPS). Failed logins are rate-limited as above. Sessions
  live in memory and a restart ends them, with one exception: the session
  that asked for an update from the panel is carried across that single
  restart (see "The panel's Update button"), until the expiry it already
  had.
- Everything under `/api/admin/*` requires the session once a password
  exists; while it does not, the group is open **and the bind is
  loopback-locked** (the two rules close the same hole together).
- `GET /api/admin/auth/status` is intentionally unguarded: it answers only
  "is a password set / is this browser authed", which the login screen needs
  before any session exists.

## Consumer API keys (`/v1` faces)

- Keys look like `sk-hangar-...`; only their **SHA-256 hash** is stored in
  `config.yaml`. The raw key is displayed exactly once, at mint time.
- Per-key optional `rpm` limit (`429` with `Retry-After` when exceeded) and
  optional account scoping (`accounts: [...]` restricts which pool members
  the key may use).
- An enrolled machine's key (`env-<name>`) is its environment's single
  secret and machine-wide by design: it cannot be account-scoped and cannot
  be deleted on its own. Removing the environment revokes it; re-pairing with
  a fresh enroll token replaces it in place and the old raw key stops
  authenticating at once.
- Presented as `Authorization: Bearer sk-hangar-...`; hash comparison is
  constant-time.
- Zero keys configured = open proxy (lab mode). The boot log calls this out,
  loudly, when it meets a non-loopback bind.
- The connect script writes the machine key to a private `hangar.env`
  (`0600` inside a `0700` directory), never prints it, never puts it in
  `argv`, and installs no recurring job. Re-running with `FORCE=1` rotates
  the key.

## Provider credentials and eligibility

Provider tokens live in auth files under `data_dir`, not in `config.yaml`.
They are written with restrictive permissions by the engine, and the unit's
`UMask=0077` keeps runtime-created files owner-only.

Codex and Claude are on by default in this release; Grok, OpenCode Go and
Z.ai stay off until the operator enables them. See
[providers](providers.md) for the credential posture of each. The
`providers.<id>.enabled` flag is an operator compliance decision, not proof
that the upstream terms permit the flow. Claude's subscription OAuth path is
kept under an accepted-risk decision; the official Console API key is the
supported alternative. Do not describe any of these flows as authorized.

Provider `429` responses are relayed or used for cooldown according to
`routing.failover`; they are not a license to retry a restricted credential
in a different client identity.

## Files and service ownership

- Provider OAuth tokens live in files under `data_dir`, written with
  restrictive permissions.
- `config.yaml` is written atomically at mode `0600` (it holds the password
  hash and key hashes); the previous file is kept as `config.yaml.bak`.
- The installed service is `hangar:hangar`. `/var/lib/hangar` is `0700`, the
  config is `0600`, the binary and unit are root-owned.
- The unit sets `NoNewPrivileges=yes`, `PrivateTmp=yes`,
  `ProtectSystem=strict`, `ProtectHome=yes`, `UMask=0077`, an empty
  capability bounding set and explicit writable state directories. Under
  `/run`, which is read-only for the service, it owns exactly one directory:
  `RuntimeDirectory=hangar` (`/run/hangar`), where its update request flag
  goes.
- A custom source install must use a system path the hardened unit can read
  and write. `hangar service install` rejects home-only locations and
  group/world-writable state directories with a specific error.
- Uninstall keeps `config.yaml`, `data/` and `usage.db` unless `--purge` is
  passed. Treat the data directory as credential material.

## Backup, restore and rotation

Back up the config and provider auth files as a pair, and back up SQLite
through its own consistent mechanism (`.backup` or the backup API), not by
copying a live WAL database:

```sh
sudo install -d -m 0700 /var/backups/hangar
sudo cp -a /var/lib/hangar/config.yaml /var/lib/hangar/data /var/backups/hangar/
sudo -u hangar sqlite3 /var/lib/hangar/data/usage.db \
  ".backup '/var/backups/hangar/usage.db'"
```

Keep the backup directory `0700` and the files `0600`. Restore with the unit
stopped: put back the matching config/auth pair and the SQLite file, then
start the unit. After restoring old YAML and an old binary, restore both
together before restarting.

Rotate a leaked consumer key from the panel (mint a new one, disable the old
one), rotate the admin password in Settings, rotate
`admin.gateway_secret` with the proxy, and re-login a provider whose auth
file leaked. Deleting a provider auth file without removing the account
makes that account unavailable, not silently anonymous.

## Update and install integrity

`install.sh` and `hangar update` fetch release metadata and assets over
HTTPS/TLS 1.2+, verify the SHA-256 against the release's `sha256sums`, refuse
missing, duplicate or mismatched entries, and only then replace the binary.
The updater authenticates only to the configured API origin and does not
forward the token to another origin. It backs up the old binary and rolls
back if restart or `/health` fails. The checksum verifies the bytes came from
that release origin; it does not identify the publisher. Detached publisher
signatures are deferred. Only one updater runs at a time: `hangar update`
holds an advisory lock beside the unit's config, so the terminal and the
panel cannot swap the same binary at once.

## The panel's Update button

The dashboard can ask for an update to the newest release. The service
itself stays unprivileged and cannot swap its binary or restart its unit;
what it can do is ask the helper for it, two ways, either one being enough:

- **The direct start.** `POST /api/admin/update` runs
  `systemctl start --no-block hangar-update.service` as its own user. Where
  the service user may start that unit the helper is on its way at once; on
  an install.sh box systemd refuses (no polkit rule is granted), the
  refusal is logged, and the flag below is what starts the helper there.
- **The request flag.** The same request writes
  `/run/hangar/update-request`, inside the runtime directory systemd gives
  the service. The file names only an id and what the panel saw when it
  asked; nothing in it decides what gets installed.
- **The path unit.** `hangar-update.path` (`PathExists=/run/hangar/update-request`)
  starts `hangar-update.service` the moment the flag exists. systemd does
  the watching and the starting: no polkit, no sudo, no setuid. A path unit
  that has died fails silently, which is why it is no longer the only way.
- **The helper.** `hangar-update.service` is a root oneshot that runs the
  binary the main unit's `ExecStart` names, as `hangar update --requested`:
  the same checksum-verified, health-checked, rolling-back update the
  terminal runs. It is sandboxed like the service where that costs nothing
  (`ProtectSystem=strict` with exactly three writable directories: beside
  the binary, beside the config, and the flag's directory; `ProtectHome`,
  `PrivateTmp`, `NoNewPrivileges`, one architecture, no namespaces).
- **The status file.** The helper records each run in
  `update-status.json` beside the unit's config, which the service reads
  back (`GET /api/admin/update`): the release it aimed for, what `/health`
  answers now, and why it failed if it did. Only root writes that file,
  world-readable, into the service's directory by an atomic rename that
  never follows a planted symlink; the service only reads it.

The trust boundary is the helper's unit file. The service user can write the
flag and `config.yaml`, so the helper takes the API origin and the repository
from its own `Environment=` lines (`HANGAR_REPO`, `HANGAR_API`, set by
`hangar service install` or `hangar update` from the root shell that runs
them) or from the built-in defaults, never from the flag or the config. A
compromise of the service can ask for "the newest release of the configured
repository" and nothing else. A private repository's read token goes, if
anywhere, in `/etc/hangar/update.env` (root-owned, `0600`), which the helper
reads as an optional `EnvironmentFile`; it is never written by the installer.

`hangar service install` writes the two helper units and enables the path
unit; `hangar update`, run as root, writes them for an install that predates
them and gives an older main unit the runtime directory through a drop-in
(`hangar.service.d/hangar-update.conf`) rather than a rewrite. Both commands
restart the unit anyway. Until then, or on a host without systemd, the panel
says in one sentence what to run instead of offering the button.

`sh scripts/update-rehearsal.sh --old <build> --new <build> --yes` walks the
whole path on a throwaway Linux machine running systemd (it refuses one that
has a hangar on it): install, a panel-requested update through the restart,
a rollback, a request nothing picks up, and the uninstall.

Three failure modes are answered rather than left to hang: a request nothing
comes for (the direct start was refused and no path unit is running) is
dropped after 30 seconds and reported as never picked up, with the refusal; a run recorded as started and never finished is reported as
such after 15 minutes; and a request filed twice within a minute is dropped
by the helper, with the reason written under the second request's id.

An update restarts the service, which ends every admin session. So that the
page that clicked can also be the page that sees the outcome, the session
that made the request is written to `data_dir/update-session.json`
(`0600`, with the expiry it already had), the next start admits that one
session back and deletes the file. Any other restart still signs everyone
out. The page itself re-reads the status every two seconds while a request
is pending and treats the failed reads of the restart as expected.

The release check is separate and outbound only in one direction:
`updates.check` (on unless `false`) has the service read the repository's
release list from GitHub anonymously, at most every six hours and never
twice within two minutes, sending back the reply's `ETag` as
`If-None-Match`. The request carries no version, name or address of this
install. Its result is cached in `data_dir/update-check.json`; a failure is
recorded and shown on the Settings page, never raised.

## Reporting

Report vulnerabilities through GitHub private vulnerability reporting, not a
public issue. See [SECURITY.md](../SECURITY.md). Never post real keys, tokens,
password hashes, auth files or `config.yaml` contents; hashes of credentials
are still credentials.
