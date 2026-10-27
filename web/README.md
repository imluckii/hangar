# Hangar panel

The admin panel for Hangar — a React + Vite SPA, dark instrument-panel look,
served by the engine itself. `make` at the repo root builds it and embeds it
into the single hangar binary; there is no separate deploy.

## Dev

```sh
npm ci
npm run dev      # http://localhost:5173, proxies /api + /v1 to :8080
npm run build    # type-checks (tsc -b) then bundles to dist/
npm run lint     # oxlint
```

Run `go run ./cmd/hangar serve` (or a locally built binary) next to it; the
dev server proxies engine paths so the session cookie just works.

First run: the engine has no admin password. The panel boots into
**set-the-password** mode (loopback only until that's done), then the normal
login. See `internal/server/bootstrap.go` and `internal/server/admin.go`.

## How the panel talks to the engine

All data flows through `src/api/client.ts` — real `fetch` calls against
`/api/admin/*` (same origin, session cookie) plus an `EventSource` for the
live feed. Shapes live in `src/api/types.ts` and mirror the Go handlers
field-for-field:

| Panel call | Engine endpoint |
|---|---|
| `auth.status` | `GET /api/admin/auth/status` |
| `auth.login` / `logout` | `POST /api/admin/login` / `logout` |
| `auth.setPassword` (first run) / `changePassword` | `POST /api/admin/password` |
| `summary` | `GET /api/admin/summary` |
| `accounts.*` (list/pause/resume/remove) | `GET/POST/DELETE /api/admin/accounts…` |
| `accounts.loginStart` / `loginPoll` / `loginCancel` | `POST /api/admin/accounts/login/{start,poll,cancel}` |
| `usage(range)` | `GET /api/admin/usage?window=&bucket=&group_by=` (joined client-side) |
| `events.recent` / `events.stream` | `GET /api/admin/events/recent` · SSE `/api/admin/events/stream` |
| `routing.get` / `save` | `GET` / `PUT /api/admin/routing` |
| `keys.*` | `GET`/`POST`/`PATCH`/`DELETE /api/admin/keys…` |
| `settings.get` / `save` | `GET` / `PUT /api/admin/settings` |

Errors come back as `{"error":{"message":…}}` and surface as toasts; any 401
routes the app back to the login screen.

## Embedding

`npm run build` outputs static assets to `dist`. `web/embed.go` embeds that
directory (`go:embed`) and `internal/server/static.go` serves it:

1. **SPA history fallback** — the app uses `BrowserRouter`. `index.html` is
   served for any path that is not under `/api/`, `/v1/`, `/health` or an
   asset-looking file.
2. Assets are hashed under `dist/assets` — served with
   `Cache-Control: immutable`; `index.html` itself is `no-cache`.
3. A committed `dist/.placeholder` keeps `go:embed` satisfiable on a fresh
   checkout before the first `make build-web` (such a binary answers the
   panel path with an honest "panel not built" 404).

## Stack

Vite 8 · React 19 · TypeScript · Tailwind CSS 4 (CSS-first tokens in
`src/index.css`) · react-router 7 · framer-motion 14 (crossfades, tickers,
layout animations; reduced-motion respected) · lucide-react icons ·
hand-rolled SVG charts (no chart lib). Fonts self-hosted via Fontsource
(Archivo + IBM Plex Mono) so the embedded build makes zero external requests.
