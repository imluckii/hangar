# Hangar

Hangar is a self-hosted proxy that puts every AI subscription account you
own behind one OpenAI-compatible API. It ships with a built-in admin panel,
an account pool that fails over per request, and usage + quota tracking for
every served call.

```
your machines ──▶ hangar :8080 ──▶ account #1 (codex, ChatGPT plan)
   (one API key        │  └─────▶ account #2 (codex)   ── failover / fill-first
    per machine)       │  └─────▶ account #3 (claude)  ── native /v1/messages
                      panel: accounts, usage, keys, routing — in the browser
```

## Install — one command

Any Linux box with systemd (x86_64 or arm64):

```sh
curl -fsSL https://raw.githubusercontent.com/imluckii/hangar/main/install.sh | sh
```

That installs the binary to `/usr/local/bin/hangar`, writes
`/var/lib/hangar/config.yaml` (port 8080) and a systemd unit, and starts
it. Re-running is safe; nothing existing is touched unless `FORCE=1`.
Already running a hangar? It serves the identical script:
`curl -fsSL https://<that-host>/install.sh | sh`.

Want to see the plan first?
`curl -fsSL ... | sh -s -- --dry-run`. No GitHub release for your platform?
The script says so and builds from source when `go`, `git`, `make` and
`npm` are present — or lists exactly what is missing.

## First run — 60 seconds

1. **Open the panel**: `http://<host>:8080` — it asks you to set the admin
   password (until then hangar stays reachable from localhost only; that is
   deliberate, see [security](docs/security.md)).
2. **Add an AI account**: panel → Accounts → Add account
   (or `hangar login codex` — approve in any browser).
3. **Make an API key**: panel → API keys → Create key (`sk-hangar-…`).

Point anything OpenAI-compatible at it:

```sh
curl http://<host>:8080/v1/chat/completions \
  -H 'Authorization: Bearer sk-hangar-…' -H 'Content-Type: application/json' \
  -d '{"model":"gpt-5.2","messages":[{"role":"user","content":"ping"}]}'
```

Faces: `/v1/chat/completions`, `/v1/responses`, `/v1/models`, `/health`,
plus native Anthropic `/v1/messages`.

## Connect a machine

Each machine gets its own key. Panel → Environments → Add environment,
then run the one-liner it prints **on that machine**:

```sh
curl -fsSL https://<hangar-host>/connect.sh | \
  HANGAR_URL=https://<hangar-host> HANGAR_ENROLL_TOKEN=<token> sh
```

The token is single-use; the machine's key is minted on enroll and shown
exactly once.

## Lifecycle — one command each

```sh
hangar status            # service, version, uptime, panel URL, accounts, health
hangar logs 50           # last 50 log lines      (hangar logs -f to follow)
sudo hangar update       # newest release → verified download → atomic binary
                         #   swap → service restart → /health check,
                         #   automatic rollback to the previous binary on failure
sudo hangar uninstall    # stop + remove service and binary; asks before
                         #   deleting config/data (default: keep, path printed)
```

`hangar update` works with the unit install.sh wrote, with
`hangar service install`, and with a hand-rolled `hangar.service`.

## How it works

- **CLI → hangar → upstream.** Clients speak OpenAI (or Anthropic) to
  hangar; hangar holds the subscription OAuth tokens and forwards to
  ChatGPT/Claude, spreading load over the account pool and failing over
  per request.
- **One key per machine.** Keys are stored hashed, can be rate-limited and
  scoped to accounts, and environments (connected machines) are just keys
  with a heartbeat — revoke one, that machine is off.
- **`config.yaml` is the truth.** Accounts, routing, keys and provider
  settings live in one file, hot-reloaded on change; the panel edits the
  same file.
- **Panel auth.** One admin password unlocks it. Prefer gating it behind
  your Discord server instead? That's the advanced `admin.auth_mode:
  gateway` setting — see [configuration](docs/configuration.md#admin).

## Security model (summary)

- Fresh instance ⇒ **loopback-only bind** until an admin password exists —
  no flag can widen it.
- Consumer API keys are stored hashed (SHA-256), carry optional RPM limits
  and per-key account scoping.
- Credentials never live in config.yaml; provider tokens sit in files under
  `data/`, config.yaml is written `0600`.

Details: [docs/security.md](docs/security.md).

## Provider status

| Provider | Login | Serving | Notes |
|---|---|---|---|
| **Codex** (ChatGPT plan) | ✅ device-code flow (CLI + panel) | ✅ live — `/v1/chat/completions`, `/v1/responses`, `/v1/models` | production-tested |
| **Claude** (Pro/Max) | ✅ OAuth (CLI + panel) | ⚠️ implemented (`/v1/messages` native face + openai-face translation), live testing pending a subscription | see [docs/providers.md](docs/providers.md) |
| **Grok** (CLI subscription) | Reuses the Grok CLI login, or device code (CLI + panel) | ✅ live, `/v1/chat/completions` and merged `/v1/models` | verified against `cli-chat-proxy.grok.com` |
| **OpenCode Go** | Static API key (CLI) | `/v1/chat/completions`, merged `/v1/models` | Go subscription models and configured pay-per-token Zen models |
| Gemini, zai | — | — | planned, see [roadmap](#roadmap) |

## Configuration

`config.yaml` is the truth: accounts, routing, consumer keys, provider
endpoints. The panel edits the same file; every change hot-reloads
(invalid edits keep the last good snapshot). Full key reference with
defaults: [docs/configuration.md](docs/configuration.md).

## Build & release

The panel requires Node.js 22.12+ (or 20.19+); Go requirements are in
`go.mod`. Build the web bundle before the Go binary so embedded assets
match the source. Run `npm --prefix web test` for panel API regressions.

```sh
make build          # panel (npm) + binary with it embedded
make test vet fmt
make release        # linux amd64 + arm64 static binaries + sha256sums -> dist/release/
```

Publishing: attach everything in `dist/release/` (both binaries **and**
`sha256sums`) to a GitHub release — that is what makes `install.sh` and
`hangar update` fully one-command for strangers. Until a release exists
(the repo may still be private), install.sh says so plainly and falls back
to a source build.

Layout: `cmd/hangar` (CLI: serve, login, service, update, status, logs,
uninstall), `internal/config`, `internal/server` (API faces + admin API +
embedded SPA), `internal/pool`, `internal/provider/{codex,claude,grok,opencodego}`,
`internal/usage` (sqlite), `internal/auth`, `web/` (React+Vite panel).

Docs: [configuration](docs/configuration.md) · [security](docs/security.md)
· [providers](docs/providers.md)

## Roadmap

Phase 2, in no particular order: a Gemini provider (key + OAuth doors),
zai (coding plan), a Claude
API-key account mode (console keys via `/v1/messages`, for users without a
subscription), a Discord OAuth gate as a built-in panel auth option, and
multi-node/cluster mode.

Hangar is dogfooded daily on a small fleet of boxes: one instance per
machine, every agent a connected environment. Nothing above depends on
that setup; it is just the deployment the code is tested hardest on.
