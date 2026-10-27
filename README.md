# Hangar

One endpoint for every AI subscription account. Park a flock of
subscription accounts (ChatGPT plan, Claude Pro/Max, …) in one hangar and
serve them all through a single API — with a built-in admin panel, an
account pool that fails over per request, and usage telemetry for every
served call.

```
clients ──▶ hangar :8080 ──▶ account #1 (codex, ChatGPT plan)
                    └────▶ account #2 (codex)   ── failover / round-robin
                    └────▶ account #3 (claude)  ── native /v1/messages
```

Status: **M5** — engine, panel, install story and release packaging done.
Private until polished, then MIT (see [PLAN.md](PLAN.md)).

## Provider status

| Provider | Login | Serving | Notes |
|---|---|---|---|
| **Codex** (ChatGPT plan) | ✅ device-code flow (CLI + panel) | ✅ live — `/v1/chat/completions`, `/v1/responses`, `/v1/models` | dogfooded on the fleet |
| **Claude** (Pro/Max) | ✅ OAuth (CLI + panel) | ⚠️ implemented (`/v1/messages` native face + openai-face translation), live testing pending a subscription | see [docs/providers.md](docs/providers.md) |
| Gemini, zai, opencode-go | — | — | phase 2 (see PLAN.md backlog) |

## Quickstart

**Install** (release binary, panel embedded — private-repo note: releases
arrive at M6; today build from source):

```sh
curl -fsSL <raw-url>/install.sh | sh      # or: make build
hangar version
```

**Serve** — first run on a terminal walks you through setting the admin
password, then binds as configured:

```sh
hangar serve                              # http://localhost:8080
```

Headless (ssh, systemd): the instance stays loopback-only and journals a
one-line bootstrap curl for the password — see
[docs/security.md](docs/security.md). Want it managed?

```sh
hangar service install                    # systemd unit, enable --now
```

**Add an account** (codex device flow — approve in any browser):

```sh
hangar login codex
# or from the panel: Accounts → Add account
```

**Point a client** at it (OpenAI-compatible):

```sh
curl http://localhost:8080/v1/chat/completions \
  -H 'Authorization: Bearer sk-hangar-…' \
  -H 'Content-Type: application/json' \
  -d '{"model":"gpt-5.2","messages":[{"role":"user","content":"ping"}]}'
```

Faces: `/v1/chat/completions`, `/v1/responses` (codex CLI dialect),
`/v1/models`, `/health`, and native Anthropic `/v1/messages`. Consumer
keys are minted in the panel (API keys page); with none configured the
`/v1` faces stay open (lab mode).

**Panel**: everything above is also drivable from the browser — dashboard,
accounts (in-panel logins), usage charts, live request feed, routing
editor, API keys, settings with a raw YAML view.

## Security model (summary)

- Fresh instance ⇒ **loopback-only bind** until an admin password exists —
  no flag can widen it. One password (bcrypt) unlocks the panel and the
  configured bind.
- Consumer API keys are stored hashed (SHA-256), carry optional RPM limits
  and per-key account scoping.
- Credentials never live in config.yaml; provider tokens sit in files under
  `data/`, config.yaml is written `0600`.

Details: [docs/security.md](docs/security.md).

## Configuration

`config.yaml` is the truth: accounts, routing, consumer keys, provider
endpoints. The panel edits the same file; every change hot-reloads
(invalid edits keep the last good snapshot). Full key reference with
defaults: [docs/configuration.md](docs/configuration.md).

## Build & release

```sh
make build          # panel (npm) + binary with it embedded
make test vet fmt
make release        # linux amd64 + arm64 static binaries -> dist/release/
```

Layout: `cmd/hangar` (CLI: serve, login, service), `internal/config`,
`internal/server` (API faces + admin API + embedded SPA), `internal/pool`,
`internal/provider/{codex,claude}`, `internal/usage` (sqlite),
`internal/auth`, `web/` (React+Vite panel).

Docs: [configuration](docs/configuration.md) · [security](docs/security.md)
· [providers](docs/providers.md) · [PLAN.md](PLAN.md)
