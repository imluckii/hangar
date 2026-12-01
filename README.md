# Hangar

**Every AI subscription you pay for, behind one OpenAI-compatible API.**

Hangar is a self-hosted proxy that pools your ChatGPT, Claude, Grok and
OpenCode accounts, fails over between them per request, and shows you what
every call used. One API key per machine, one panel to run it all.

```
your machines --> hangar :8080 --> account #1 (ChatGPT plan)
  (one API key        |  `-----> account #2 (Claude)      -- failover / fill-first
   per machine)       |  `-----> account #3 (Grok)        -- native /v1/messages
                     panel: accounts, usage, quota, keys, routing, models
```

## Why

- **Subscriptions are per seat, tools are per machine.** Codex CLI, Claude
  Code, OpenCode, t3 and your own scripts each want their own login.
  Hangar holds the logins once; everything else speaks OpenAI to it.
- **Limits hit at the worst time.** A 429 on one account moves the request
  to the next; cooldowns, retries and streaming resumes are handled for you.
- **You cannot see what you are not measuring.** Every served call is
  recorded: tokens, time to first byte, output speed, errors, quota windows
  and forecasts, per account, model and environment.
- **One switch for every picker.** Hide a model on the panel and it
  disappears from every T3 Code picker Hangar fronts, with no restart.

## Quick start

Any Linux box with systemd (x86_64 or arm64):

```sh
curl -fsSL https://raw.githubusercontent.com/imluckii/hangar/main/install.sh | sh
```

That installs `/usr/local/bin/hangar`, writes `/var/lib/hangar/config.yaml`
(port 8080) and a systemd unit, and starts it. Re-running is safe; nothing
existing is touched unless `FORCE=1`. Add `-- --dry-run` to see the plan
first. Already running a Hangar? It serves the identical script:
`curl -fsSL https://<that-host>/install.sh | sh`.

Then, in the panel at `http://<host>:8080`:

1. **Set the admin password.** Until then Hangar stays reachable from
   localhost only, on purpose.
2. **Add an account.** Accounts -> Add account, pick a provider, approve the
   login in any browser (or run `hangar login <provider>` on the box).
3. **Create an API key.** API keys -> Create key (`sk-hangar-...`),
   optionally rate-limited or scoped to specific accounts.

Point anything OpenAI-compatible at it:

```sh
curl http://<host>:8080/v1/chat/completions \
  -H "Authorization: Bearer $HANGAR_KEY" -H 'Content-Type: application/json' \
  -d '{"model":"gpt-5.2","messages":[{"role":"user","content":"ping"}]}'
```

Faces: `/v1/chat/completions`, `/v1/responses` (streams and websockets),
`/v1/models`, `/health`, and native Anthropic `/v1/messages`.

### Connect your other machines

Each machine gets its own key. Panel -> Environments -> Add environment,
then run the one-liner it prints **on that machine**:

```sh
curl -fsSL https://<hangar-host>/connect.sh | \
  HANGAR_URL=https://<hangar-host> HANGAR_ENROLL_TOKEN=<token> sh
```

The token is single-use and the machine's key is minted on enroll, shown
exactly once. Revoke the environment and that machine is off. The script
writes the codex CLI's config and prints the remaining steps. Machines that
sit behind a slow public hop can pass a local forward instead:

```sh
curl -fsSL https://<hangar-host>/connect.sh | \
  HANGAR_URL=https://<hangar-host> HANGAR_ENROLL_TOKEN=<token> \
  HANGAR_LOCAL_URL=http://127.0.0.1:14096 sh
```

Then model traffic rides that forward (an `ssh -L` tunnel or a local
proxy on the machine) while enroll and the heartbeat keep using the
public URL.

## Providers

| Provider | Login | Served | Notes |
|---|---|---|---|
| **Codex** (ChatGPT plan) | device code, CLI or panel | `/v1/chat/completions`, `/v1/responses`, `/v1/models` | production-tested; usage-window headers relayed so the CLI keeps its own limits view |
| **Claude** (Pro/Max) | OAuth, CLI or panel | native `/v1/messages` plus OpenAI-face translation | implemented; live verification pending a subscription |
| **Grok** (CLI subscription) | reuses the Grok CLI login, or device code | `/v1/chat/completions`, merged `/v1/models` | verified against the CLI proxy |
| **OpenCode Go** | static API key | Go-plan models plus pay-per-token Zen models | one key, both catalogs |
| **Z.AI** (coding plan) | coding-plan API key | GLM models on every face | |
| **tinygrad** (tiny corp gateway) | API key | GLM and Qwen models | |

Routing is per model: each model id belongs to the provider whose catalog
lists it, with a merge order (Codex, Claude, Grok, OpenCode Go, then the
rest) for ids more than one account could serve. Details and walkthroughs:
[docs/providers.md](docs/providers.md).

## The panel

Accounts and their quota windows, live request feed, usage by model,
account and environment (tokens, speed, latency, errors), quota forecasts,
API keys and environments, routing strategy, and a Models page that decides
what every client is allowed to see. Everything it edits is `config.yaml`,
hot-reloaded the moment it is saved; an invalid edit keeps the last good
snapshot and says so.

### T3 Code, driven from the panel

T3 Code hides models natively through `providerModelPreferences` in its
`settings.json` and hot-reloads that file. Point Hangar at it:

```yaml
t3:
  settings: /root/.t3/userdata/settings.json
```

From then on Hangar owns those instances: the picker shows exactly what
Hangar serves, on every provider it fronts (the opencode blocks and the
codex and grok instances), and anything else the CLIs list is hidden as
soon as t3 discovers it. Hangar only writes those instances'
`hiddenModels`; your ordering and everything else stay as t3 wrote them.
A t3 machine that only reaches Hangar over the API runs
`scripts/hangar-t3-sync.py` before t3 lists models; it applies the same
payload from `GET /v1/t3-model-preferences`.

The `/v0/management/*` surface (cliproxy-compatible) is what t3 reads
usage limits from.

## Configuration

`config.yaml` is the truth: accounts, routing, consumer keys, provider
endpoints, the hidden-model list. Full reference with defaults:
[docs/configuration.md](docs/configuration.md).

## Security model

- A fresh instance binds to **loopback only** until an admin password
  exists, and no flag can widen that.
- Consumer keys are stored hashed (SHA-256), carry optional RPM limits and
  per-key account scoping, and can be revoked from the panel.
- Provider tokens live in files under `data/`, never in `config.yaml`;
  the config file is written `0600`.
- Prefer your own SSO in front of the panel? `admin.auth_mode: gateway`
  trusts a header your gateway injects after authenticating the user.

Details: [docs/security.md](docs/security.md).

## Operating it

```sh
hangar status            # service, version, uptime, panel URL, accounts, health
hangar logs 50           # last 50 log lines (hangar logs -f to follow)
sudo hangar update       # newest release, verified download, atomic swap,
                         # health check, automatic rollback on failure
sudo hangar uninstall    # stop and remove; config and data are kept unless asked
```

`hangar update` works with the unit `install.sh` wrote, with
`hangar service install`, and with a hand-rolled `hangar.service`.

## Build and release

The panel needs Node.js 22.12+ (or 20.19+); Go requirements are in
`go.mod`. The web bundle is built before the binary so the embedded assets
match the source.

```sh
make build          # panel (npm) + binary with it embedded
make test vet fmt
make release        # linux amd64 + arm64 static binaries + sha256sums -> dist/release/
```

Publishing means attaching everything in `dist/release/` (both binaries
**and** `sha256sums`) to a GitHub release; that is what makes `install.sh`
and `hangar update` one command for strangers. Until a release exists the
installer says so plainly and builds from source instead.

Layout: `cmd/hangar` (CLI), `internal/config`, `internal/server` (API
faces, admin API, embedded SPA), `internal/pool`, `internal/provider/*`,
`internal/usage` (sqlite), `internal/auth`, `web/` (React + Vite panel).

## Docs

[Configuration](docs/configuration.md) - [Security](docs/security.md) -
[Providers](docs/providers.md) - [Design system](docs/design-system.md)
