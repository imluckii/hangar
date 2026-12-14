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

`tests/update_smoke.py` covers the Update strip: the offer and its one
button, the engine's refusal, a click followed through the restart to its
outcome, a failure with the helper's reason, and the Settings switch. Like
the tracking suite it needs no engine: `mock_panel.py` answers
`/api/admin/update` from fixtures it rewrites step by step. Build first, then
run `python3 web/tests/update_smoke.py` from the repo root.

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
| `updateStatus` / `requestUpdate` / `setUpdateCheck` | `GET` / `POST /api/admin/update` · `PUT /api/admin/update/settings` — the release check and the Update button (`lib/update.ts`, `lib/useUpdate.ts`, `components/UpdateStrip.tsx`) |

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
`src/index.css`, the rest of the stylesheet in `src/styles/*.css`) ·
hand-rolled SVG charts (no chart lib) · a hand-drawn line-icon set (`Glyph`
in `src/components/ui.tsx`). Fonts are self-hosted (Funnel Sans + Spline Sans
Mono, SIL OFL, in `public/assets/fonts`) so the embedded build makes zero
external requests.

## Design

The direction is written at the top of `src/index.css`: night ops. A
control room after dark: a graphite shell, white type, and light only where
it means something. In the five lines a redlines pass reads:

- Product: the control panel for a pool of AI provider accounts, for the one
  person who runs it: where the tokens went, how each account's quota stands,
  and every request as it lands.
- Character: night-shift, exact, unflappable.
- World: a control room after dark, with its instruments and lamps, its strip
  board, and a hangar with its door light on.
- Moments: the main chart (a span of tokens as stacked provider columns, the
  bucket still filling drawn as an outline) and the figure band (each figure
  with its own series as micro-bars); on Live, the board itself.
- Signature: the mark, a short vertical bar in a provider's hue on the leading
  edge of everything that is its provider's; a round lamp for a state.

- Four surface steps, each deliberate: `page`, `card` (a panel: one step up,
  a lit top edge, no outline), `float` (what covers the page: menus, sheets,
  tooltips), `raised` (what is pressed, hovered or chosen). Three text
  roles: `ink`, `ink-2`, `ink-3`; each clears 4.5:1 on the lightest surface
  (`tests/contrast.test.ts` holds the floor, with 3:1 for every series
  color and status fill).
- The shell is ink on near-black and carries no hue. Its one signal is ink
  white: the primary button, a switch that is on, a selected day. The one
  brand hue is the door light in the mark (the favicon's).
- Color is data. A provider is a vertical mark at the leading edge of what
  belongs to it (a bar, never a blob); a state is a round lamp. Bar =
  provider, dot = state, everywhere. Green is on, live or healthy; yellow is
  worth a look (a tight quota, a stale reading, a paused feed); red is a
  failure. A quota meter carries no hue until it needs a look. Provider hues
  come from one table (`src/lib/palette.ts`) shared by charts, marks, rows
  and legends.
- Type: Funnel Sans (drawn for dashboards; tabular numerals on every
  figure) for everything that is read; Spline Sans Mono for the small figures
  a chart or a ledger sets (an axis tick, a legend's value, a percent, a
  status code) and for machine strings (ids, hashes, the config file, a
  command). Sentence case throughout, no caps, no mono labels. Nine steps
  and nothing set between them (`--text-tick` to `--text-hero`), tracking 0.
- Bars are the unit: micro-bars under a figure, stacked bars in the main
  chart, horizontal bars in a board, a meter for a quota. The chart's axes
  are a ruler (a vertical rule, ticks, a whisper of a line per level); the
  bucket still filling in is an outline; a scrub keeps the bar under the
  pointer at full strength and steps the others back.

The shell is a rail of four destinations and a bar on a desk, a bar and a
dock on a phone. The range and the chart's "..." sit in the bar, so there is
never a second range control in a page. Usage opens on one figure band (a
single panel divided by hairlines, never five cards), the chart, Reliability
with Errors beside it, Quota as a row of account panels, then the boards.
Settings is a grid of panels; Live is a strip board (each strip's leading
edge is its provider).

Loading states are the shape of what arrives at the height it will have
(`src/components/Boot.tsx` and the skeleton rules): a figure cell shows a
label and a figure block, a list its rows, a chart a ghost of its plot, so
nothing moves when the read lands. One reveal per page load, and it is the
page's own: the figure cells settle in with the bars they hold, and the
chart's bars rise out of the baseline. Nothing else moves uninvited (no scroll reveals, no
hover lifts). What does move answers a change: figures count, bars morph,
legend chips and list rows FLIP, a fold opens in place, a banner rises and
the content under it follows, a sheet or a menu opens from its trigger and
closes the same way.

Layouts read the width they have, not the viewport: each view is a CSS
container. The shell switches at 768px; the twelve-column rows (`duo`,
`span-3` to `span-12`) at a view 880px wide; the figure band at 1164px
(five in a row) and 760px (a hero row over four), so a cell is never narrower
than its caption says in two lines; Insights' aligned columns at 760px. Under a coarse pointer every control is a 44px target; a sheet is a
bottom sheet on a phone and a dialog on a desk. Error states offer a retry;
closed live feeds offer reconnect. Numeric fields keep typed text until blur
or Enter.

Words follow the same rule as marks: each thing is said once, in the
shortest honest form. A control's own face is its label, so nothing repeats
it beside it: the main chart is titled "Over time" (its metric is the
pressed option), and the bar's range button names the range (a caption adds
only the days it cannot show). A label that already names a figure's unit
does not say it again ("Tool calls" over "1,484"), and a read's reason for
failing is said once per page, at the first section it leaves blank. The
name of a measurement is said where it is read: under 920px of panel Live's
strips print their three figures alone, under the three names the column
head keeps. A sentence stays only where a newcomer needs it: a definition
beside its term (a stall, a cycle), an empty state's reason, the one way
back from an error. A model is its id on every view, as the engine reports
it, and a duration is written one way (`412ms`, `1.42s`). A short visible
string never ends with a period: its sentences are separated with one, and
only what a screen reader hears is punctuated as a sentence. The suites
assert these strings; a rewording changes the assertion with it.

Craft rules the last pass left behind, which `scripts/design-audit.py` and
the suites hold: every padding, gap and fixed size on a 4px grid (a 2px step
only inside a small control, and the odd value that exactly centers one
thing); one icon size (16, and 18 in the rail and the dock) at one stroke
(1.5), except the two glyphs that are dots; one easing curve and four
durations (`--motion-fast`, `--motion-base`, `--motion-data`, `--motion-slow`,
the same four in `src/lib/motion.ts`: nothing springs or overshoots); a tone
lives on a leading edge and its glyph, never on a ring; a control that
inverts its label and its surface (the primary button, an end of a range)
flips and never cross-fades, which passes through grey on grey.

Lineage: the panel before this one ran the Cloudflare-analytics language
(true near-black, one blue accent, Inter, five KPI cards); its design lead's
record and the unslop passes that shaped it are in the git history;
`docs/design-system.md` is the current styling guide. `scripts/responsive-check.mjs` was written against it
(the tab strip, an 88px KPI card, a 40px ledger row) and reads its session
from a proxy outside this repository, so it is superseded:
`python3 web/scripts/design-audit.py` serves the build through the mock
engine with a fuller fleet and measures, at ten widths from 320 to 1920,
what the new markup must hold: no overflow, no clipped text, 44px targets
under a coarse pointer, text at 4.5:1 and every lamp, mark and fill at 3:1.
