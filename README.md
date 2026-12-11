# Hangar

**One OpenAI-compatible API for the AI accounts you operate.**

Hangar is a self-hosted proxy: it holds provider logins once, serves
`/v1/chat/completions`, `/v1/responses`, `/v1/models` and native
`/v1/messages`, fails over between accounts per request, and records what
every call used. A React panel runs the accounts, keys, routing, model
visibility and usage views.

Hangar does not grant access to an upstream service. Each provider row in this
release is **opt-in and carries accepted risk**; read
[provider eligibility](#providers) before enabling one. An operator remains
responsible for the terms that apply to the credentials they connect.

## Quick start

A release install needs Linux with systemd (x86_64 or arm64), POSIX `sh`,
`curl`, `jq`, `sha256sum`, and root or sudo. It does not need Go or Node.
Source builds have their own requirements (see [Build](#build-and-release)).

### Public release download

Download the pinned installer and checksum file, verify the installer, review
it, then run it:

```sh
TAG=v1.1.0
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh"
curl -fsSLO "https://github.com/imluckii/hangar/releases/download/$TAG/sha256sums"
grep ' install.sh$' sha256sums | sha256sum -c -
sh install.sh --version "$TAG" --dry-run
sudo sh install.sh --version "$TAG"
```

`--dry-run` resolves the release, verifies its SHA-256, and prints the plan
without touching the binary, config or unit. `sudo sh install.sh --version
"$TAG"` installs `/usr/local/bin/hangar`, provisions the `hangar:hangar`
service user, writes a `0600` config bound to `127.0.0.1:8080` and a hardened
systemd unit, starts it and waits for `/health`.

Piped use is supported. The `sh -s --` form is required when the script comes
from stdin:

```sh
curl -fsSL "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh" \
  | sh -s -- --version "$TAG" --dry-run
curl -fsSL "https://github.com/imluckii/hangar/releases/download/$TAG/install.sh" \
  | sudo sh -s -- --version "$TAG"
```

Piping verifies the release assets the installer fetches, not the script text
itself; download and check the file first when that distinction matters.

### Private repository access

While the repository is private, use your authorized GitHub access and the
`gh` CLI. The installer and updater read release metadata and assets through
the GitHub API with `GITHUB_TOKEN` (Contents: read):

```sh
TAG=v1.1.0
gh release download "$TAG" --repo imluckii/hangar \
  --pattern install.sh --pattern sha256sums
grep ' install.sh$' sha256sums | sha256sum -c -
sh install.sh --version "$TAG" --dry-run
sudo env GITHUB_TOKEN="$(gh auth token)" sh install.sh --version "$TAG"
```

The token is used only against the configured GitHub API origin; it is not
forwarded to asset redirects on another origin. A public release works
anonymously.

### Finish setup over SSH

The installer leaves a fresh instance loopback-only until an admin password
exists. It prints the exact tunnel for the host it installed on:

```sh
ssh -N -L 8080:127.0.0.1:8080 <ssh-user>@<server>
```

Open `http://127.0.0.1:8080` on your machine, set the admin password, then
enable and add the provider you are allowed to use. The installed config is
`/var/lib/hangar/config.yaml`, owned by `hangar:hangar`:

```sh
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

Use `claude`, `grok`, `opencode-go` or `zai` in place of `codex` for those
providers. A provider must also be enabled in the config (see
[Providers](#providers)); the engine reads that flag at boot, so set it and
restart before login when a fresh install defaults it off.

Create a consumer key in **API keys**, then make the first call:

```sh
curl http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer $HANGAR_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-5.2","messages":[{"role":"user","content":"ping"}]}'
```

A host with a browser on the server can use the actual loopback port directly.
Do not expose the panel over plain HTTP to a network; terminate TLS in a
reverse proxy first (`docs/security.md`).

## Connect another machine

Each machine gets its own key. In **Environments -> Add environment**, mint a
single-use token, then run the printed command on that machine:

```sh
curl -fsSL https://<hangar-host>/connect.sh | \
  HANGAR_URL=https://<hangar-host> HANGAR_ENROLL_TOKEN=<token> sh
```

The script writes `${HOME}/.codex-hangar/config.toml` and a private
`${HOME}/.codex-hangar/hangar.env` (directory `0700`, files `0600`). The key is
in that env file only and is never printed. Load it for a foreground client,
or point a systemd user unit at it:

```sh
set -a; . "$HOME/.codex-hangar/hangar.env"; set +a
printf 'Authorization: Bearer %s\n' "$HANGAR_API_KEY" \
  | curl -fsS -H @- 'https://<hangar-host>/v1/models'
```

Systemd user unit:

```ini
[Service]
EnvironmentFile=/home/<user>/.codex-hangar/hangar.env
```

Then `systemctl --user daemon-reload` and restart the unit. The script
installs no cron job or timer. On macOS it prints shell-profile instructions.
Machines behind a slow public hop can pass `HANGAR_LOCAL_URL` (for example an
`ssh -L` forward); model traffic then uses that origin while enrollment still
uses `HANGAR_URL`. Re-running with `FORCE=1` rotates the key; without it the
script refuses before spending the token.

## Providers

Built-in provider IDs are `codex`, `claude`, `grok`, `opencode-go` and `zai`.
**All five are off by default in this release.** Enable one explicitly with
its `enabled` flag; a missing or `false` flag means unavailable:

```yaml
providers:
  codex:
    enabled: true
```

This is a boot-time registry decision; changing it needs a restart. The flag
is the operator's own compliance decision, not a statement that the upstream
terms permit the flow.

| Provider | Credential flow | Release posture | Supported alternative |
|---|---|---|---|
| Codex (`codex`) | ChatGPT-plan device code or CLI/login store | Opt-in. Upstream terms restrict sharing and limit avoidance; the integration's eligibility is unresolved. | Official OpenAI API key through a Custom provider. |
| Claude (`claude`) | claude.ai OAuth | Opt-in. Accepted risk: Anthropic's current terms restrict this credential flow and enforcement has been observed. Kept by owner decision, not authorized. | Anthropic Console API key through a Custom provider. |
| Grok (`grok`) | Grok CLI subscription login or device code | Opt-in. CLI credentials and transport carry sharing/suspension limits. | Documented xAI API with a metered key through Custom. |
| OpenCode Go (`opencode-go`) | Static `oc_sk_` key | Opt-in. Hosted-inference terms restrict sharing and circumvention; one operator's own use is the documented scope. | A direct model-provider API key under that provider's terms. |
| Z.ai (`zai`) | Coding-plan API key | Opt-in. The coding plan restricts use to supported tools; Hangar is outside that list. | Official metered API at `https://api.z.ai/api/paas/v4` with a Console key, as a Custom provider. |

Tinygrad is no longer a built-in picker entry. Existing `providers.tinygrad`
blocks, `tinygrad` account rows and history still parse for one release and
can be migrated to an explicit `custom_providers.tinygrad` entry; the panel's
custom-provider flow is the supported replacement. Routing precedence is
Codex, Claude, Grok, OpenCode Go, then other providers unless a visible model
has a provider-qualified hidden/context entry.

### Custom providers

Use **Settings -> Accounts -> Custom provider…** for any gateway that is not
a built-in, including the official Z.ai metered API, an OpenAI-compatible
local server, or a migrated Tinygrad endpoint. The same thing in YAML:

```yaml
custom_providers:
  zai-metered:
    label: Z.ai metered
    base_url: https://api.z.ai/api/paas/v4
    auth: bearer          # bearer or x-api-key
    quota: none           # none or openai-headers
    models: [glm-4.6]     # optional allowlist; empty = the gateway catalog
```

`allow_private: true` is a YAML-only opt-in for a trusted private HTTPS
endpoint or a loopback HTTP endpoint. The panel shows **Restart required**
after adding one, and **No quota reported** when the gateway publishes no
quota headers. See [docs/providers.md](docs/providers.md) for login
walkthroughs, wire behavior and migration rules.

## The panel

- **Accounts**: provider rows, quota windows, pause/resume, login flows,
  custom provider creation.
- **Live**: the request feed with request IDs, outcomes and token counts.
- **Usage** and **Insights**: tokens, speed, latency, errors, rejections,
  quota forecasts, per model, account and environment.
- **API keys** and **Environments**: scoped consumer keys and per-machine
  enrollment.
- **Routing** and **Models**: fill order, failover, and what every client is
  allowed to see.
- **Settings**: config editing with credentials redacted, gateway/password
  mode, and backups.

Everything the panel edits is `config.yaml`, hot-reloaded on save. An invalid
edit keeps the last good snapshot and reports the error. A few registry
settings (provider enablement, log level) need a restart; the panel says so.

### T3 Code

T3 Code hides models through `providerModelPreferences` in its
`settings.json`. Point Hangar at it and Hangar owns those instances:

```yaml
t3:
  settings: /path/to/t3/userdata/settings.json
```

The picker then shows exactly what Hangar serves on the provider blocks
Hangar fronts, and hides anything else t3 discovers. Hangar writes only
`hiddenModels`; ordering and other fields stay as t3 wrote them. A t3 machine
that only reaches Hangar over HTTP runs `scripts/hangar-t3-sync.py` before t3
lists models. The `/v0/management/*` surface is what t3 reads limits from.

## Security

- The listener is forced to loopback until an admin password exists. `--bind`
  can narrow, never widen, that first-run bind.
- Consumer keys are SHA-256 hashed, optionally RPM-limited and account-scoped,
  and revocable. Zero keys means an open `/v1` face (lab mode), warned at boot.
- Provider tokens live in files under `data_dir`, never in `config.yaml`;
  config is written atomically at `0600` with a backup.
- `admin.auth_mode: gateway` trusts a header only after your proxy
  authenticates the user. The proxy must overwrite the forwarded scheme and
  strip any client-supplied `X-Hangar-Trust`, then inject it after successful
  auth for the correct destination. The gateway-protected origin must not be
  directly reachable.
- Remote access needs TLS termination or an encrypted proxy-to-engine hop.
  Plain HTTP is for loopback only.

Full details, including backup/restore and secret rotation:
[docs/security.md](docs/security.md). Report vulnerabilities through the
private channel in [SECURITY.md](SECURITY.md).

## Operating it

```sh
hangar status                  # service, version, uptime, panel URL, accounts, health
hangar status --health-url-only --config /var/lib/hangar/config.yaml
hangar logs 50                 # journal lines for the unit (default 50)
hangar logs -f                 # follow
sudo hangar logs -p warning --since -1h
hangar notices                 # licence and third-party notices from the binary
sudo hangar update             # newest release, verified download, atomic swap,
                               # health check, automatic rollback on failure
sudo hangar uninstall          # stop and remove; config and data are kept unless purged
```

`hangar status` reads the installed unit's config; `--health-url-only` prints
just the URL the installer and updater poll and fails when the config is
unreadable. `hangar logs` accepts `[n]`, `-f|--follow`, `-p|--priority
debug|info|notice|warning|err|crit|alert|emerg` and `--since <journalctl
time>`; it passes argv to `journalctl` without a shell. See
[docs/observability.md](docs/observability.md) for the event and log contract.

For a private repository, give the updater a token:

```sh
sudo env GITHUB_TOKEN="$(gh auth token)" hangar update
```

`hangar update` uses the unit written by `install.sh` or `hangar service
install`, backs up the current binary, verifies the new checksum and version,
restarts within a 30 s budget, checks `/health` and rolls back on failure.
`--force` skips only the version comparison. Re-running the installer replaces
the binary and restarts the unit; it never rewrites an existing config or unit
unless `FORCE=1`, which backs the unit up first.

To render or repair the unit yourself:

```sh
sudo hangar service install --config /var/lib/hangar/config.yaml
sudo hangar service install --config /path/config.yaml --exec /usr/local/bin/hangar \
  --unit-path /etc/systemd/system/hangar.service --force
```

The unit runs as `hangar:hangar` with `NoNewPrivileges=yes`,
`PrivateTmp=yes`, `ProtectSystem=strict`, `ProtectHome=yes`, `UMask=0077` and
an empty capability bounding set. State lives in `/var/lib/hangar` (`0700`),
config is `0600`, the binary and unit stay root-owned. Uninstall keeps the
data directory unless you pass `--purge`.

### Data, backup and restore

Config, provider auth files and `usage.db` live under `data_dir`
(`/var/lib/hangar` in the installed layout). Back up the config and auth files
as a pair, and back up SQLite with its own backup mechanism so WAL state is
consistent:

```sh
sudo install -d -m 0700 /var/backups/hangar
sudo cp -a /var/lib/hangar/config.yaml /var/lib/hangar/data /var/backups/hangar/
sudo -u hangar sqlite3 /var/lib/hangar/data/usage.db \
  ".backup '/var/backups/hangar/usage.db'"
```

Keep the backup private (`0700` directory, `0600` files). Restore by stopping
the unit, putting the pair back, restoring the SQLite file, then starting the
unit. Do not copy a live `usage.db` while the service is writing; use
`.backup` or the SQLite backup API. `usage.retention` defaults to 720h (30
days); quota history remains 30 days independent of request retention.

## Build and release

The panel needs Node `^20.19 || >=22.12`; Go requirements are in `go.mod`
(Go 1.27.5+). The web bundle is built before the binary so the embedded assets
match the source. Release binaries are static and come in amd64 and arm64.

```sh
make build          # panel (npm) + binary with it embedded
make test vet fmt
make release        # linux amd64 + arm64 static binaries + sha256sums in dist/release
```

`make release` refuses an untagged or dirty tree and takes its version from a
stable `vX.Y.Z` tag. Publishing means pushing that tag: CI runs the same
checks for the exact SHA, builds and verifies both architectures, hashes the
payload files, and attaches them to a GitHub release. The release contains the
two binaries, `install.sh`, `LICENSE`, `NOTICE`, `THIRD-PARTY.md` and
`sha256sums`. The hash verifies the bytes came from that release origin; it
does not identify the publisher. Detached publisher signatures are deferred.
Private installs need authorized GitHub access; public installs work
anonymously. See [docs/releasing.md](docs/releasing.md).

## Docs

[Configuration](docs/configuration.md) - [Providers](docs/providers.md) -
[Security](docs/security.md) - [Observability](docs/observability.md) -
[Releasing](docs/releasing.md) - [Design system](docs/design-system.md) -
[Third-party notices](THIRD-PARTY.md) - [Security policy](SECURITY.md)
