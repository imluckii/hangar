# Hangar

One endpoint for every AI subscription account. A flock of accounts parked in
one hangar, served through one API.

Status: **M0–M3 in progress** — engine scaffold, codex (ChatGPT plan) and
claude providers, real account pool, consumer keys, usage store, admin API.
Private until polished, then MIT.

## Run

```
hangar serve                     # binds :8080 (config.yaml), hot-reloads it
hangar login codex               # device-code flow; you approve in browser
```

Then point OpenAI-compatible clients at it:

```
POST /v1/chat/completions
POST /v1/responses               # codex CLI / opencode codex-driver dialect
GET  /v1/models
GET  /health
```

`/v1/*` requires a consumer API key (`Authorization: Bearer sk-hangar-…`)
once keys exist; with none configured the proxy stays open (lab mode).
The pool routes across every logged-in account: fill-first (label/filename
order) or round-robin, session affinity (explicit session headers, then
`prompt_cache_key`/`session_id`, then a derived conversation identity;
TTL defaults to 24h), transient failover per request (408/5xx/empty
stream) with the binding intact, and 429/401 → cooldown + rebind.

The admin API (session-cookie gated, `POST /api/admin/login` with the
admin password) drives the panel: `GET /api/admin/summary`, accounts with
`pause`/`resume`, `GET|PUT /api/admin/routing`, consumer key CRUD at
`/api/admin/keys`, usage aggregation at `/api/admin/usage` and the live
request feed at `/api/admin/events/recent` (+ SSE `/stream`).

Every served request lands in `data/usage.db` (SQLite, WAL): account,
model, key, tokens in/out/cache, latency, TTFT, status, error kind.
Retention defaults to 30 days (`usage.retention`).

## Config

`config.yaml` is the truth: accounts (referencing credential files under
`data/`), routing (fill-first / round-robin, session affinity, failover +
cooldown), consumer API keys, provider settings. Edits hot-reload; invalid
edits keep the last good snapshot.

## Build

```
make build test vet fmt
```

Layout: `cmd/hangar` (CLI), `internal/config`, `internal/server`,
`internal/pool`, `internal/provider` (+ `provider/codex`), `internal/usage`,
`internal/auth`, `web/` (panel SPA, separate track).

See [PLAN.md](PLAN.md) for the full architecture and milestones.
