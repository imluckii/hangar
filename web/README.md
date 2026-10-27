# Hangar panel

The admin panel for Hangar — a React + Vite SPA, dark instrument-panel look,
built as polished shells over a typed mock API. Every page works today against
fixtures; swapping in the Go backend is a one-file change.

## Dev

```sh
npm install
npm run dev      # http://localhost:5173
npm run build    # type-checks (tsc -b) then bundles to dist/
```

Any password signs in — the mock accepts anything non-empty.

## Embedding (M4)

`npm run build` outputs static assets to `web/dist`. The Go engine embeds that
directory (`go:embed`) and serves it in `internal/server`. Two server
requirements:

1. **SPA history fallback** — the app uses `BrowserRouter`. Serve `dist/index.html`
   for any path that is not under `/api/`, `/v1/`, or a real static asset.
2. Assets are hashed under `dist/assets` — serve them with long cache headers.

## Swapping the mock for the real backend

All panel data flows through `src/api/client.ts`. Method bodies currently
delegate to `src/api/mock.ts`; replace each with a `fetch` (or WebSocket) call
to the path in its doc comment, keeping the signatures and the shapes in
`src/api/types.ts`. No page code changes.

## Admin API contract (what the panel expects)

Auth: password login sets a session cookie; all calls are same-origin with
`credentials: "include"`.

| Method & path | Purpose | Response shape (see `src/api/types.ts`) |
|---|---|---|
| `POST /api/admin/auth/login` | body `{password}`, sets session cookie | `204` |
| `POST /api/admin/auth/logout` | clear session | `204` |
| `POST /api/admin/auth/password` | body `{current, next}` | `204` / `4xx` with message |
| `GET /api/admin/summary` | dashboard + topbar | `Summary` |
| `GET /api/admin/accounts` | fleet list | `Account[]` |
| `POST /api/admin/accounts/login/start` | body `{provider}` → device-flow/OAuth start | `DeviceLogin` |
| `POST /api/admin/accounts/login/poll` | body `{deviceCode}`, poll until complete | `LoginPoll` |
| `POST /api/admin/accounts/{id}/pause` | | `204` |
| `POST /api/admin/accounts/{id}/resume` | | `204` |
| `DELETE /api/admin/accounts/{id}` | | `204` |
| `GET /api/admin/usage?range=24h\|7d\|30d` | charts + tables | `Usage` |
| `WS /api/admin/events/stream` | one JSON `RequestEvent` per proxied request | `RequestEvent` |
| `GET /api/admin/routing` | strategy, weights, failover, affinity | `Routing` |
| `PUT /api/admin/routing` | full `Routing` object | `Routing` |
| `GET /api/admin/keys` | consumer keys | `ApiKey[]` |
| `POST /api/admin/keys` | body `{name, rpm, requestsPerDay}`; returns secret once | `CreatedKey` |
| `DELETE /api/admin/keys/{id}` | revoke | `204` |
| `GET /api/admin/settings` | bind + raw config | `Settings` |
| `PUT /api/admin/settings` | full `Settings` (panel writes config.yaml, hot reload) | `Settings` |

Notes for the backend:

- Errors as JSON `{"error": "message"}` with a 4xx/5xx status; the panel toasts
  the message when it has one.
- Timestamps are ISO 8601 strings; the panel renders relative times client-side.
- `Account.fiveHour` / `weekly` are `{usedPct, resetsAt}` — the panel colors
  bars by threshold (<70 ok, <90 warn, else red).
- `weights` is keyed by account id; accounts missing from the map read as 0.
- The events stream is a plain WebSocket pushing one `RequestEvent` JSON per
  message. The mock also exposes `GET /api/admin/events/recent?n=` for backlog
  seeding — worth implementing, the feed page uses it for instant history.

## Stack

Vite 8 · React 19 · TypeScript · Tailwind CSS 4 (CSS-first tokens in
`src/index.css`) · react-router 7 · framer-motion 14 (crossfades, tickers,
layout animations; reduced-motion respected) · lucide-react icons ·
hand-rolled SVG charts (no chart lib). Fonts self-hosted via Fontsource
(Archivo + IBM Plex Mono) so the embedded build makes zero external requests.
