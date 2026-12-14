# Hangar design system

For contributors building or styling the Hangar web panel (`web/`). Design tokens live in `web/src/index.css`, provider colors in `web/src/lib/palette.ts`, and component styles in `web/src/styles/*.css`.

## 1. Direction

Hangar uses a dark, high-contrast "night ops" interface: a near-black graphite shell with white type and color reserved for data.

- **Chrome carries no hue.** Surfaces, hairlines, buttons, fields and navigation stay neutral graphite and white. Ink white (`#f3f4f6`) is the chrome's signal for primary actions, active switches and selected dates. The single brand hue (`#4d8df5`) appears only in the hangar mark's door light and favicon.
- **Color is data.** A vertical bar on the leading edge (`.edge`) identifies a provider; a round 8px lamp (`.dot`) shows state. Bar = provider, dot = state, everywhere.
- **Bars are the unit.** Micro-bars under figures, stacked columns in charts, horizontal bars in ranked boards and meters for quota windows share one visual grammar.
- **Words say each thing once.** Sentence case everywhere, no all-caps eyebrows, no monospace UI labels, and no trailing periods on short visible labels.
- **Honest data.** Missing data renders empty or `—`, never zero. Failed refreshes keep the last good values and label them stale.

## 2. Color

### Surfaces and hairlines

Four stepped opaque surfaces plus a sunken well for code/config inputs (`web/src/index.css`):

| Token | Value | Role |
|---|---|---|
| `--color-page` (`--color-canvas`) | `#090a0c` | Page background, top bar, dock |
| `--color-card` | `#101216` | Panels and cards (lit 1px top edge, no heavy outline) |
| `--color-float` | `#15191e` | Sheets, menus, tooltips and overlays |
| `--color-raised` | `#1c2127` | Hovered rows, pressed states, active selection thumbs |
| `--color-well` | `#0b0c0f` | Sunken wells: `config.yaml` editor, commands, minted keys |
| `--color-line` | `rgb(255 255 255 / 0.07)` | Inset row dividers, panel grid hairlines |
| `--color-line-2` | `rgb(255 255 255 / 0.12)` | Bar hairlines, borders on secondary buttons and sheets |
| `--color-fill` / `--color-fill-2` | white at `0.05` / `0.09` | Tracks, quiet fills, active taps |

### Ink and signals

| Token | Value | Role |
|---|---|---|
| `--color-ink` | `#f3f4f6` | Primary text, figures, active navigation |
| `--color-ink-2` | `#a9b0ba` | Secondary text, qualifiers, captions |
| `--color-ink-3` | `#828b97` | Quiet metadata, timestamps, axis ticks |
| `--color-accent` / `--color-on-accent` | `#f3f4f6` / `#0a0b0d` | Primary button fill and dark ink on it |
| `--color-brand` | `#4d8df5` | Door light in the mark and favicon only |
| `--color-ok` | `#3fc98a` | Live, healthy, active |
| `--color-warn` | `#f0b94b` | Worth a look: quota >= 50%, stale reading, paused/connecting feed |
| `--color-bad` / `--color-bad-ink` | `#e5544e` / `#f27570` | Failure, quota >= 90%, destructive confirm fill / error text |

### Provider series palette

Defined once in `web/src/lib/palette.ts` and shared by charts, leading-edge marks, rows and legends:

| Provider | Token | Hex |
|---|---|---|
| `codex` | `--color-series-blue` | `#4d8df5` |
| `claude` | `--color-series-slate` | `#7d94a6` |
| `grok` | `--color-series-pink` | `#e8619f` |
| `opencode-go` | `--color-series-yellow` | `#f2c14e` |
| `zai` | `--color-series-purple` | `#8f6fe8` |
| `tinygrad` | `--color-series-teal` | `#3fbfb2` |
| Custom / unknown | `--color-series-slate` | `#7d94a6` |

Custom and unknown provider IDs always take neutral slate and never borrow another provider's hue.

## 3. Typography

Both fonts are self-hosted variable WOFF2 files in `web/public/assets/fonts/` (SIL OFL) so the embedded panel makes zero external requests:

- **Funnel Sans** (300–800): all UI copy, headings, labels and large figures (tabular numerals via `.tnum`).
- **Spline Sans Mono** (300–700): machine identifiers (model IDs, request IDs, key fingerprints, hashes, `config.yaml`, commands) and compact chart/ledger figures (percentages, status codes, device sign-in codes).

Nine type steps, tracking `0`, with nothing set between them:

| Token | Size / line height | Use |
|---|---|---|
| `--text-tick` | 11px / 12px | Rail and dock labels |
| `--text-caption` | 12px / 16px | Captions, legends, axis labels, metadata |
| `--text-body` (`--text-footnote`) | 13px / 20px | Default body, rows, buttons, card headers |
| `--text-lead` | 15px / 20px | Section titles, sheet titles, summary findings |
| `--text-display` | 18px / 24px | View and auth headings |
| `--text-figure` | 20px / 24px | Section figures |
| `--text-code` | 24px / 32px | Monospace device sign-in code |
| `--text-kpi` | 28px / 32px | KPI band figures |
| `--text-hero` | 36px / 40px | Lead KPI figure |

## 4. Spacing, radii and layout

- **Grid:** every padding, gap and fixed size sits on a 4px grid (2px only inside small controls or for exact centering).
- **Radii:** `--radius-tag` 4px, `--radius-ctrl` 6px (buttons, fields, segments), `--radius-menu` 8px, `--radius-card` 10px, `--radius-panel` 12px (desktop dialogs), `--radius-pill` 999px.
- **View container (`.view`):** `container: view / inline-size`, max-width `1320px`, `padding: 20px 28px` on desktop (`12px 16px` under 768px with bottom clearance for the dock).
- **Sections (`.sec`):** separated by 32px on desktop (24px mobile); a section header sits 8px above its panels.
- **Columns (`.duo`):** 12-column CSS grid (`.span-3` to `.span-12`, 16px gap) at `@container view (width >= 880px)`; single column below that. Panels align to `start` so shorter columns never stretch into empty space.

## 5. Navigation

Four views on hash routes (`web/src/App.tsx`, `web/src/styles/shell.css`): **Usage** (`#/`), **Insights** (`#/insights`), **Settings** (`#/settings`) and **Live** (`#/live`).

- **Desktop and tablet (`>= 768px`):** 64px sticky left rail (`.rail`) with the mark, four 52px labelled tiles, a sliding active surface (`.rail-thumb`) with a leading-edge tick, and the live feed lamp at the foot. A sticky 56px top bar (`.topbar`) carries the view name and view controls (the single range picker on Usage and Insights, and the chart options menu on Usage).
- **Phone (`< 768px`):** 52px sticky top bar (brand mark, view name, live lamp, range picker) and fixed bottom dock (`.dock`) holding the same four destinations with a sliding selection thumb and safe-area padding.
- **View and sheet state:** visited views stay mounted so switching back preserves data without refetching. Opening a sheet pushes a history entry so browser or phone Back closes the sheet before leaving the view.

## 6. Motion

One arrival curve (`--ease-out: cubic-bezier(0.22, 1, 0.36, 1)`) and its exit mirror (`cubic-bezier(0.5, 0, 0.75, 0.6)` in `web/src/lib/motion.ts`). Nothing springs or overshoots.

| Token | Duration | Use |
|---|---|---|
| `--motion-fast` | 140ms | Hovers, presses, scrub dimming, view wipe-out |
| `--motion-base` | 200ms | Menus, tooltips, travelling selection thumbs |
| `--motion-data` | 300ms | Number tweens, bar morphs, folds, sheets |
| `--motion-slow` | 420ms | Initial view entrance |

Rules:

- **One reveal per view load:** figure cells settle in and chart bars rise from the baseline; subsequent polls and range switches morph existing content in place. No scroll reveals or hover lifts.
- **Shape-matched skeletons:** loading skeletons (`web/src/components/Boot.tsx`) match the final layout height and dissolve behind arriving content so nothing shifts.
- **Loops:** only the live feed dot (`live-breathe`, 2.6s while connected and unpaused), loading skeletons (`sk-breathe`) and the range-update progress bar (`range-progress`) loop; all stop under reduced motion.
- **No grey-on-grey cross-fade:** primary buttons flip cleanly between disabled and enabled ink/surface pairs rather than animating color and background through low contrast.
- **Reduced motion:** `@media (prefers-reduced-motion: reduce)` and `reducedMotion()` disable transitions, keyframes and scripted motion.

## 7. Data presentation

- **Formatting (`web/src/lib/format.ts`):** compact counts above 10k (`455k`, `961M`), latencies in one unit (`412ms`, `1.42s`), rates with only meaningful decimals (`<0.01`, `3.22`, `41.7`, `128`), percentages without trailing `.0`, local calendar stamps (`Nov 22`, `Nov 22 20:55`).
- **Charts (`web/src/charts/`):** hand-rolled SVG (`StackChart`, `LineChart`, `Sparkline`) with four horizontal ruler levels, no vertical grid lines, a vertical y-rule with ticks, and dynamic left gutters sized to the widest label (`axisLeft`).
- **In-progress buckets:** the currently filling bucket in `StackChart` renders as an outline rather than a solid fill.
- **Scrubbing:** hovering or dragging dims non-active buckets and positions the tooltip inside chart bounds (`tipPlacement`).
- **Quota meters (`quotaLamp` in `web/src/lib/palette.ts`):** neutral `--color-ink-2` below 50% used, `--color-warn` from 50%, `--color-bad` from 90%.

## 8. Components

Shared primitives live in `web/src/components/ui.tsx` and `web/src/styles/kit.css`:

- **Panel (`.card`):** `#101216` surface, 10px radius, 1px lit top edge, optional 3px `.edge` provider or status mark on the left.
- **Rows (`.row`):** 40px minimum height with inset top hairlines; names wrap (`overflow-wrap: anywhere`) rather than truncating with an ellipsis so mobile readers never lose text.
- **Figure band (`.kpi-grid`):** one divided panel with 1px hairlines, never separate detached cards.
- **Buttons (`.btn`):** 32px height desktop (28px `.btn-sm`), 6px radius. One `.btn-primary` (ink white) per surface; `.btn-secondary` for normal actions; `.btn-quiet-danger` turns red only on hover/focus; `.btn-confirm-danger` fills red only inside a confirmation sheet.
- **Controls:** segmented controls (`.seg`) with a measured sliding thumb, switches, chips, text/search fields, popover menus (`MenuButton`, `KebabMenu`) and `RangePicker`.
- **Sheets (`.sheet-panel`):** centered modal dialog on desktop (`456px`, or `680px` `.wide`), draggable bottom sheet on phones; stacked sheets step back (`scale(0.96)`) behind a dark veil.
- **Icons (`Glyph`):** hand-drawn 24px-grid line icons at 1.5px stroke, 16px default (18px in the rail and dock), inheriting row text color.
- **States:** `Empty` (plain reason), `Failed` (error message + Retry button), `Notice`, `ToastHost` and `Boot.tsx` skeletons.

## 9. Pages

- **Usage (`#/`):** five-figure KPI band, stacked token/request chart (provider/model/key/account grouping, optional cumulative mode), Reliability and Errors side by side, Quota account panels with burn forecasts, and ranked boards.
- **Insights (`#/insights`):** own range selector (defaults to 24h), top reading summary, Plan limits (30-day history), Streaming quality and Tool usage. Each section loads, fails and retries independently.
- **Settings (`#/settings`):** panel grid for Accounts (add, pause/resume, re-authenticate, remove, custom providers), Routing (strategy, fill order, session affinity, failover, earliest reset), API keys (mint, scope, RPM, disable/revoke), Environments (connect and re-pair machines), Models (search and visibility toggles), Access (auth mode, address, version, uptime, sign-out and, from v1.2.0, Updates) and Config file (`config.yaml` editor).
- **Live (`#/live`):** search and filter strip above a live SSE request board; each strip carries a provider leading edge, status lamp, timings, token counts, expandable failure details and copyable request ID, plus pause/resume with buffered count.
- **Auth gates (`Login.tsx`, `Splash`):** single centered column (`max-width: 360px`) for first-run admin password setup, password sign-in, gateway notice or offline retry.

## 10. Responsive priorities

- **Container-driven layouts:** views query their own width (`container: view / inline-size`), not the viewport.
- **Breakpoints:** rail/dock switches at `768px`; 12-column `.duo` grid at view width `>= 880px`; figure band switches at `>= 1164px` (five in a row), `760px–1163px` (lead hero row over four) and `< 760px` (lead hero row over 2×2); Insights aligned columns at `760px`.
- **Touch targets (`web/src/styles/touch.css`):** under `@media (pointer: coarse)`, interactive controls grow to at least 44px; passive board rows stay 40px.
- **Mobile inputs:** under `768px`, inputs, selects and textareas set `font-size: 16px` to prevent iOS Safari zoom.
- **Visual audit:** `python3 web/scripts/design-audit.py` checks overflow, clipping, touch target sizes and contrast across ten widths from 320px to 1920px.

## 11. Accessibility floor

- **Contrast (`web/tests/contrast.test.ts`):** `npm --prefix web test` enforces >= 4.5:1 for all text tokens across `page`, `card`, `float` and `raised`, and >= 3:1 for all status fills, accents and provider series colors.
- **Focus:** visible `2px solid var(--color-ink)` `:focus-visible` outline with `2px` offset on interactive elements.
- **Semantics:** `aria-current="page"` and `aria-pressed` on navigation, `role="status"` and `role="alert"` on status/error regions, `inert` page behind open sheets, screen-reader tables (`table.sr-only`) backing charts, and explicit confirmation sheets for destructive actions.
- **Reduced motion:** respected in both CSS (`motion.css`) and JS (`reducedMotion()`).
