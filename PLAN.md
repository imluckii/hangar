# Hangar - plan

One endpoint for every AI subscription account. A flock of accounts parked in one hangar, served through one API. Clean-room Go, published open source when polished.

## Locked decisions

| Area | Decision |
|---|---|
| Name | **Hangar** |
| Engine | From-scratch Go clean-room. Upstream (router-for-me/CLIProxyAPI) = protocol reference only, never imported, never forked |
| v1 providers | Codex (ChatGPT plan) + Claude. Gemini = add once understood (key/oauth door, easy). Antigravity = out unless wanted. opencode-go + zai = phase 2, we define these integrations ourselves |
| Publish | Private until polished, then full open source MIT |
| Setup | One-line `curl | sh` install, binary runs anywhere (VPS, home server, laptop, headless), browser first-run wizard writes config |
| API faces | OpenAI-compatible (`/v1/chat/completions`, `/v1/responses`) + native Anthropic `/v1/messages` + native Gemini endpoints |
| Config | YAML file is the truth, the panel edits the file, hot reload. Telemetry/usage/request-log data lives in SQLite (observability only, not config) |
| Panel | Single admin, password auth. Minimal, clean, polished: good animations, smooth navigation, nothing broken, nothing slop. Stack: React + Vite SPA embedded into the binary at build time (release stays one file) |
| Day-one panel | Account manager with in-panel logins (device-flow wizard, add/pause/remove), usage + quota dashboards (per account/model, burn rates, 5h/weekly windows), live request feed (which account served what), routing editor + consumer API keys (weights, failover, session affinity, per-key limits) |
| Milestone shape | Everything in parallel; the fleet (nas/server/desk t3 boxes) is the test bed. cliproxy stays as rollback |

## Architecture sketch

```
hangar/
  cmd/hangar/           main, serve, login subcommands
  internal/config/      yaml load/validate/watch, write-back from panel
  internal/server/      HTTP mux, API faces, admin API, static embed
  internal/pool/        account registry, routing, session affinity, failover, cooldown
  internal/provider/    provider interface + codex/ + claude/ (+ gemini/ later)
  internal/usage/       event ingest, sqlite store, aggregation
  internal/auth/        consumer keys, admin sessions, password
  web/                  React+Vite SPA (embed -> go:embed static)
```

Provider interface shape (informed by what cliproxy got right):
- each provider owns: oauth/login flow, token refresh, model list, wire translation to/from the provider's native protocol
- the pool sees accounts, not protocols: routing picks an account, provider executes
- session affinity keyed on explicit session headers, prompt_cache_key, conversation id - per-thread cache anchoring survives failover
- transient errors (408/5xx/empty stream) fail over per request; quota/auth errors (429/401/invalid_grant) rebind + cooldown
- fill-first strategy default (primary/backup), round-robin optional

## API faces

- `/v1/chat/completions` - universal client support
- `/v1/responses` - codex CLI, opencode codex-driver
- `/v1/messages` - native Anthropic face (claude code etc. can point straight at it)
- native Gemini face - later, with the gemini provider
- admin API under `/api/admin/*` - panel only, password session

## Panel pages

1. Login (password, session cookie)
2. Dashboard: pool health, active accounts, requests/min, error rate, quota windows at a glance
3. Accounts: cards per account (provider, plan, status, burn, last refresh), add via login wizard (device flow for codex, oauth for claude), pause/enable, remove
4. Usage: per account/model charts, burn rates, 5h + weekly windows, exportable
5. Live feed: websocket stream of every request - account served, model, tokens, latency, status
6. Routing: strategy, weights, failover rules, affinity TTL
7. API keys: consumer keys, per-key limits, last-used
8. Settings: server bind, yaml editor (raw view + export/import), password change

## Setup story

```
curl -fsSL https://gethangar.dev/install.sh | sh
```

- static binaries: linux amd64 + arm64 (+ darwin later), single file, panel embedded
- first run: binds :8080 (configurable), prints local URL, browser opens a wizard: set admin password, add first account, done - config.yaml written, hot-reloaded
- optional `hangar service install` for a managed systemd unit
- headless-safe: wizard works over SSH port-forward, prints the URL plainly

## Milestones

- **M0 scaffold**: repo (private `imluckii/hangar`), Go module, config schema + loader + hot reload, HTTP server skeleton, health endpoint
- **M1 codex end-to-end**: device-flow login (CLI + panel), token refresh, single account, `/v1/chat/completions` + `/v1/responses` working. Dogfood: point one t3 codex-driver at it
- **M2 pool**: multi-account, fill-first + round-robin, session affinity, failover + cooldown, consumer API keys. Dogfood: fleet gpt traffic rides it, cliproxy stays warm as rollback
- **M3 claude**: oauth login, `/v1/messages` native face, internal translation so claude accounts serve openai-face clients too. Usage event store (sqlite) + live feed websocket
- **M4 panel**: all 8 pages, embedded build, polished pass on animations/navigation
- **M5 ship story**: install script, release binaries, first-run wizard, systemd helper, docs
- **M6 publish**: license headers, README, docs site, public repo under MIT

## Phase 2 backlog

zai (coding plan), opencode-go (reverse opencode's backend auth), gemini (key + oauth doors), antigravity (only if a real account exists), multi-node/cluster mode, Discord OAuth gate as built-in panel auth option, claude API-key account mode (console keys via /v1/messages - for users without subscriptions; live claude testing skipped per Lucky 2026-10-27 until a subscription exists)

## Open items

- panel stack picked by me (React+Vite) per Lucky's design-direction answer; revisit only if it fights the polish goal
- domain: gethangar.dev assumed, verify availability before M5
- repo stays private through M5; publish decision at M6
