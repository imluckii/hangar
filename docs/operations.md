# Operating Hangar

For operators running an installed Hangar service: verified installs, first-run setup, panel overview, connecting other machines, updates, backups and T3 Code sync.

## First run

The installer leaves a fresh instance loopback-only (`http://127.0.0.1:8080`) until an admin password exists, and prints the SSH tunnel for the host it installed on:

```sh
ssh -N -L 8080:127.0.0.1:8080 <ssh-user>@<server>
```

Open `http://127.0.0.1:8080` in your browser, set the admin password, add an account under **Settings -> Accounts**, and create a consumer key under **Settings -> Keys & devices -> Create key**.

Codex and Claude are on by default since v1.2.0. To add Grok, OpenCode Go or Z.ai, set `providers.<id>.enabled: true` in `/var/lib/hangar/config.yaml` (owned by `hangar:hangar`) and restart with `sudo systemctl restart hangar` first.

Terminal login alternative:

```sh
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

Use `claude`, `grok`, `opencode-go` or `zai` in place of `codex`.

Verify the proxy with your consumer key:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $HANGAR_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-5.2","messages":[{"role":"user","content":"ping"}]}'
```

On a host with a local browser, open the loopback address directly. Never expose the panel over plain HTTP on a network; terminate TLS in a reverse proxy first ([security.md](security.md)).

### Installer options

Without `--version`, `install.sh` installs the latest release and verifies the binary's SHA-256 against the release's `sha256sums` itself.

To verify `install.sh` before running it or pin a specific version:

```sh
TAG=v1.2.0
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh"
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/sha256sums"
grep ' install.sh$' sha256sums | sha256sum -c -
sh install.sh --version "$TAG" --dry-run
sudo sh install.sh --version "$TAG"
```

`--dry-run` resolves the release, verifies the binary's SHA-256, and prints the install plan without touching the binary, config or systemd unit.

Piped installs pass flags through `sh -s --`:

```sh
curl -fsSL "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh" \
  | sh -s -- --version "$TAG" --dry-run
curl -fsSL "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh" \
  | sudo sh -s -- --version "$TAG"
```

Piping verifies the downloaded binary, not the script text itself; download and check `install.sh` first when that matters.

### Private repository access

Against a private fork or repository, the installer and updater read release metadata and assets through the GitHub API with `GITHUB_TOKEN` (`Contents: read`):

```sh
TAG=v1.2.0
gh release download "$TAG" --repo imluckii/hangar \
  --pattern install.sh --pattern sha256sums
grep ' install.sh$' sha256sums | sha256sum -c -
sh install.sh --version "$TAG" --dry-run
sudo env GITHUB_TOKEN="$(gh auth token)" sh install.sh --version "$TAG"
```

The token goes only to the configured GitHub API origin and is not forwarded on cross-origin asset redirects. Public releases work anonymously.

## The panel

Use the top bar to switch views. On phones, tap the current view name.

| Task | Where to go |
|---|---|
| Check traffic, speed, failures or quota | **Usage**. Choose a time range and use **Show details** for definitions and trends. |
| Find accounts near a limit, review stalls or inspect tool use | **Insights**. Open a row for its evidence. |
| Investigate a request | **Live**. Filter by account or search for a model. Open a failure for the request ID. |
| Connect a provider, manage accounts or change routing | **Settings → Accounts** |
| Create a key or connect a machine | **Settings → Keys & devices** |
| Choose which models appear in pickers | **Settings → Models** |
| Check the version, edit configuration or sign out | **Settings → System** |

Panel edits write `config.yaml` and hot-reload on save. An invalid edit keeps the last good snapshot and shows the error. Boot-only fields (`server.bind`, `data_dir`, `usage.retention`, `providers`, `custom_providers`) need a restart; the panel tells you when one is required.

### Custom providers

Use **Settings -> Accounts -> Add account -> Custom provider…** for any OpenAI-compatible gateway, including the official Z.ai metered API, a local server or a migrated Tinygrad endpoint. The same entry in YAML:

```yaml
custom_providers:
  zai-metered:
    label: Z.ai metered
    base_url: https://api.z.ai/api/paas/v4
    auth: bearer          # bearer or x-api-key
    quota: none           # none or openai-headers
    models: [glm-4.6]     # optional allowlist; empty = the gateway catalog
```

`allow_private: true` is a YAML-only opt-in for a trusted private HTTPS endpoint or loopback HTTP. The panel shows **Restart required** after adding one, and **No quota reported** when the gateway sends no quota headers. See [providers.md](providers.md) for provider details and Tinygrad migration.

## Connect another machine

Each machine gets its own key. In **Settings -> Keys & devices -> Connect machine**, mint a single-use token, then run the printed command on that machine:

```sh
curl -fsSL https://<hangar-host>/connect.sh | \
  HANGAR_URL=https://<hangar-host> HANGAR_ENROLL_TOKEN=<token> sh
```

The script writes `${HOME}/.codex-hangar/config.toml` and `${HOME}/.codex-hangar/hangar.env` (directory `0700`, files `0600`). The key stays in `hangar.env` and is never printed. Load it for a shell client:

```sh
set -a; . "$HOME/.codex-hangar/hangar.env"; set +a
printf 'Authorization: Bearer %s\n' "$HANGAR_API_KEY" \
  | curl -fsS -H @- 'https://<hangar-host>/v1/models'
```

Or pass it to a systemd user unit:

```ini
[Service]
EnvironmentFile=/home/<user>/.codex-hangar/hangar.env
```

Then run `systemctl --user daemon-reload` and restart the unit. The script installs no cron job or timer; on macOS it prints shell-profile instructions.

Pass `HANGAR_LOCAL_URL` (for example an `ssh -L` forward) to route model traffic locally while enrollment still uses `HANGAR_URL`. Re-running with `FORCE=1` rotates the key; without it the script refuses before spending the token.

## T3 Code

T3 Code hides models through `providerModelPreferences` in its `settings.json`. Point Hangar at that file and Hangar manages visibility for the provider blocks it fronts:

```yaml
t3:
  settings: /path/to/t3/userdata/settings.json
```

Hangar writes only `hiddenModels`; model ordering and other fields stay untouched. A T3 machine that only reaches Hangar over HTTP can run `scripts/hangar-t3-sync.py` before T3 lists models. T3 reads usage limits from `/v0/management/*`.

## Security summary

- First-run instances stay loopback-only until an admin password exists (`--bind` can narrow, never widen, that bind).
- Consumer keys are SHA-256 hashed, revocable, and optionally RPM-limited or account-scoped. Zero keys opens `/v1` (lab mode), warned at boot.
- Provider tokens live under `data_dir`, never in `config.yaml`; `config.yaml` is written atomically at `0600` with a backup.
- `admin.auth_mode: gateway` requires the reverse proxy to authenticate users, overwrite `X-Forwarded-Proto`, strip any client `X-Hangar-Trust`, inject the secret only after auth, and block direct access to Hangar.
- Remote access requires TLS termination or an encrypted tunnel; plain HTTP is loopback-only.

Full details and secret rotation: [security.md](security.md). Report vulnerabilities through [SECURITY.md](../SECURITY.md).

## Commands

```sh
hangar status                  # service, version, uptime, panel URL, accounts, health
hangar status --health-url-only --config /var/lib/hangar/config.yaml
hangar logs 50                 # journal lines for the unit (default 50)
hangar logs -f                 # follow
sudo hangar logs -p warning --since -1h
hangar notices                 # licence and third-party notices from the binary
sudo hangar update             # verified download, atomic swap, health check, rollback
sudo hangar uninstall          # stop and remove; keeps config and data unless --purge
```

`hangar status` reads the installed unit's config; `--health-url-only` prints the health URL polled by `install.sh` and `hangar update`. `hangar logs` accepts `[n]`, `-f|--follow`, `-p|--priority debug|info|notice|warning|err|crit|alert|emerg` and `--since <journalctl time>`, passing arguments directly to `journalctl` without a shell. Every request carries an `X-Request-Id` that also appears in the panel's Live feed and on each of its log lines, so one call can be followed across the journal. Log lines never contain prompt or response bodies, tokens, cookies, authorization headers, URLs with credentials, source addresses or tool arguments.

### Updates

From v1.2.0, the panel checks GitHub's release list for a newer version and updates with one button in the panel (`updates.check: false` turns checks off; `updates.repo` points at a fork).

From the terminal, `sudo hangar update` backs up the current binary, verifies the new SHA-256 and version, restarts the unit within a 30 s budget, polls `/health`, and rolls back on failure. `--force` skips only the version check. Re-running `install.sh` replaces the binary and restarts the unit without overwriting `config.yaml` or the unit file unless `FORCE=1` (which backs up the unit first).

Against a private repository:

```sh
sudo env GITHUB_TOKEN="$(gh auth token)" hangar update
```

To render or repair the systemd unit:

```sh
sudo hangar service install --config /var/lib/hangar/config.yaml
sudo hangar service install --config /path/config.yaml --exec /usr/local/bin/hangar \
  --unit-path /etc/systemd/system/hangar.service --force
```

The unit runs as `hangar:hangar` with `NoNewPrivileges=yes`, `PrivateTmp=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `UMask=0077` and an empty capability bounding set. State lives in `/var/lib/hangar` (`0700`), `config.yaml` is `0600`, and the binary and unit stay root-owned. Uninstall keeps the data directory unless you pass `--purge`.

### Data, backup and restore

Config, provider auth files and `usage.db` live under `data_dir` (`/var/lib/hangar` in the installed layout). Back up `config.yaml` and `data/` together, and back up SQLite with `.backup` so WAL state stays consistent:

```sh
sudo install -d -m 0700 /var/backups/hangar
sudo cp -a /var/lib/hangar/config.yaml /var/lib/hangar/data /var/backups/hangar/
sudo -u hangar sqlite3 /var/lib/hangar/data/usage.db \
  ".backup '/var/backups/hangar/usage.db'"
```

Keep backups private (`0700` directory, `0600` files). Never copy a live `usage.db` while the service is writing. To restore, stop the unit, copy the config/auth pair and SQLite backup back, then start the unit. `usage.retention` defaults to `720h` (30 days); quota history stays at 30 days independent of request retention.
