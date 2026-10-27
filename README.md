# Hangar

One endpoint for every AI subscription account. A flock of accounts parked in
one hangar, served through one API.

Status: **M0 + M1** — engine scaffold + codex (ChatGPT plan) provider.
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
