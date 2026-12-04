# Hangar panel

The admin panel for Hangar — a React + Vite SPA, calm dark interface,
served by the engine itself. `make` at the repo root builds it and embeds it
into the single hangar binary; there is no separate deploy.

## Dev

```sh
npm ci
npm run dev      # http://localhost:5173, proxies /api + /v1 to :8099
npm run build    # type-checks (tsc -b) then bundles to dist/
npm run lint     # oxlint
npm test         # the pure lib shaping: fold, series, format, insights, forecast (Node 22+)
```

`npm test` loads `src/lib/*` straight through Node's type stripping, which
resolves imports literally, so those files import a sibling with the
extension spelled out (`./format.ts`). The bundler does not need it; the
test runner does.

Run a separate engine with a copied config bound to `127.0.0.1:8099` and an
isolated data directory. Both dev and preview proxy there, keeping panel
experiments off a production engine on `:8080`. The proxy carries session cookies.

`tests/browser_smoke.py` checks the real login, key mint/revoke and model
visibility flows on `127.0.0.1:8099`, plus keyboard navigation, failed loads,
closed SSE, pending mutations, empty data and long identifiers. It requires
Python with `playwright` and the T3 headless Chrome shell. Set
`HANGAR_TEST_PASSWORD_FILE` to a file containing the dev admin password, then
run `python3 web/tests/browser_smoke.py` from the repo root. It uses a temporary
key and restores model visibility; output goes to `/tmp/hangar-ui-smoke` (or
`HANGAR_TEST_OUTPUT`). Use an isolated dev config and data copy.

`tests/hover_tooltip.py` checks the chart scrub tooltips against mocked usage
rows: a model or provider unused on a day has no row for that day, and a day
nothing measured reads "No data". Same isolated instance and variables; run
`python3 web/tests/hover_tooltip.py` from the repo root.
`tests/tracking_depth_smoke.py` covers the Insights view (streaming quality,
tool usage, plan limits) and the quota forecast under Usage. It needs no
engine, config or password: `tests/mock_panel.py` serves the built `web/dist`
on `127.0.0.1:8198` and answers `/api/admin/*` from fixtures, which also
makes it reach states a live store rarely shows at once — every forecast
verdict, a stale reading, a removed account, the 20-tool cap, both spellings
of a change kind, a failed first read and a failed refresh. Build first,
then run `python3 web/tests/tracking_depth_smoke.py` from the repo root.

`browser_smoke.py`, `usability_regressions.py` and `panel_layout.py` were
written for the pre-rebuild routes (`/accounts`, `/catalog`, a "Dashboard"
heading) and stop at their first expectation on today's panel.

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
| `insights(range)` | `GET /api/admin/insights?window=24h\|7d\|30d\|all` — streaming quality, tool calls, plan-limit history; read on Insights' first showing, a range change, focus, and every five minutes on screen |
| `forecast()` | `GET /api/admin/forecast` — each polled window's burn projection, under the Usage quota rows |
| `events.recent` / `events.stream` | `GET /api/admin/events/recent` · SSE `/api/admin/events/stream` |
| `routing.get` / `save` | `GET` / `PUT /api/admin/routing` |
| `keys.*` | `GET`/`POST`/`PATCH`/`DELETE /api/admin/keys…` |
| `settings.get` / `save` | `GET` / `PUT /api/admin/settings` |

Errors come back as `{"error":{"message":…}}`. Loads show a persistent retry
state; mutations show error feedback. Requests time out after 20 seconds. Any 401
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
`src/index.css`) · hand-rolled SVG charts (no chart lib) · a hand-drawn
line-icon set (`Glyph` in `src/components/ui.tsx`). Fonts are self-hosted
(Inter + IBM Plex Mono, SIL OFL, in `public/assets/fonts`) so the embedded
build makes zero external requests.

## Design

The direction is written at the top of `src/index.css`: cool, exact,
instrument-like, in the Cloudflare-analytics language. A true near-black
page (`canvas`), cards as hairline panels (`card`, `raised`, `float`) and
three text roles (ink, ink-2, ink-3); Inter for everything that is read,
labels, legends and axis text included, with tabular numerals on every
figure; Plex Mono only for literal identifiers (key prefixes, file paths,
raw ids); every size on a 4px step; one easing curve. `tests/contrast.test.ts`
holds the floor: every text token clears 4.5:1 on the card, the raised
surface and the float surface, every series color 3:1.

Color means something and nothing else. One blue is the accent: the chart
line, the bar, the active state, the primary button, the lit lamp; as text
on a card it is `accent-ink`. Green is on, live or healthy; yellow is worth
a look (a tight quota, a stale reading, a paused feed); red is a failure.
Provider hues come from one table (`src/lib/palette.ts`) shared by charts,
dots, badges and legends, so a provider is the same hue everywhere it
appears.

The signature is the KPI strip on Usage: five figures, each over its own
sparkline. The shell is a top bar and a tab strip (no sidebar, no dock);
the range and the chart's "..." card sit in the strip, so there is never a
second range control in a page. The page has one reveal on load: the KPI
figures fade in and the main chart's line draws itself in, once.

Layouts read the width they have, not the viewport: each view is a CSS
container, and the two-column rows (`duo`), quota grids and figure grids
switch on container queries in `src/index.css`. Phones get 44px targets and
the strip's controls on a second row; a sheet is a bottom sheet there and a
dialog on a desk. Error states offer a retry; closed live feeds offer reconnect.
Numeric fields keep typed text until blur or Enter.

Three passes of an unslop by the book ([unslop](https://heydamir.design/unslop)
by Damir Sokolovsky ([@heydamir](https://x.com/heydamir)), CC BY 4.0) shaped
this: the audit, the direction and the nine passes, spacing first, once for
the desk, once for the phone (touch sizing follows the pointer, not the
width, so a tablet keeps the 44px targets in any orientation) and once as a
sweep of every width from 320 to 1920 in 16px steps, breakpoints either side,
landscape phones and tablets included, with every menu, sheet and expanded
board open. Each fix sits under a comment where it lives, mostly
`src/index.css`: a section's controls take their own lines under a 640px
view instead of squeezing beside the title; a quota card is measured by its
own width, so a card in a three-column grid keeps its labels; a dialog
centres on the viewport; a chart tooltip keeps its width near an edge; a sheet title wraps a long name instead of cutting it.
