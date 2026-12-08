# Hangar design system (M21 revamp)

> Superseded twice. Since 2026-12-08 the panel runs the "night ops"
> language (an ink shell with no hue, provider marks on the leading edge,
> stacked bars on a ruler, Funnel Sans, a rail and a dock); that direction
> is written at the top of `web/src/index.css` and in `web/README.md`. Before
> it, shipped 2026-12-06, came the Cloudflare-analytics language (true
> near-black, one blue accent, Inter, a KPI strip). The document below is
> the earlier M21 system, kept as the record of the rules and review notes
> that preceded both. The provider hues and status roles it fixes
> (`lib/palette.ts`, the ok / warn / err lamps) still hold.

Design lead: GLM 5.3 Flash (design sub-agent), 2026-11-14. The owner chose the
color *roles* and the references; every hex, type rule, motion spec and
page layout below is this document's decision, reviewed against the four
reference images before finalizing.

The pixel references are the spec:
- ref-1 (settings/nav): quiet icon rail, grouped list, soft selection pill.
- ref-2 (usage analytics): title + one-line purpose, segmented controls,
  one huge hero figure, thin provider bars, one main chart, quiet stat
  strip, secondary charts below the fold.
- ref-3 (composite crops, one page): tooltip anatomy, dot+label legends,
  stat strip anatomy (value / label / sub-line), smooth area charts.
- ref-4 (quota burn): big %-of-% hero, recorded-vs-projected dashed line,
  provider chips with counts, reset countdowns, burn rate.

---

## 1. Direction

Hangar is an ops instrument: a dark, quiet hangar floor where the one lit
thing is the gauge that matters. The design spends its boldness in exactly
one place per screen — on the Dashboard that is the pooled-remaining hero
with its drain line and dashed projection; everywhere else the chrome stays
graphite and hairline-quiet, and amber appears only as a *point* (the
active number, the active nav item, the live dot, the chart lead line).

Principles:

1. **Data first, chrome silent.** If a pixel doesn't carry data or help
   operate, it is graphite.
2. **One hero per screen**, with a plain purpose line (standing rule).
3. **Amber is a point, never a surface.** Only interactive primary actions
   and "the number that matters" get amber; never panels, never decoration.
4. **Honesty about data.** Absent windows are absent, not zero. Projections
   are labeled and gated. Counts say how many accounts reported.
5. **Same product at 390px and 1440px** — the mobile layout is the same
   hierarchy, restacked.

### Review pass (defaults considered and revised)

- Pale-blue accent (status quo) → **rejected**; brief pins the amber
  signal direction. Final accent `#F2A93B` with disambiguation rules below.
- Ref-2's ALL-CAPS eyebrow label above the hero → **rejected** (generated
  page tell); sentence-case 13px label carries the hierarchy instead.
- Settings search field (ref-1 has one) → **dropped**: the page has four
  sections; rule: add search only when a list passes 8 items.
- Grid of identical account cards (SaaS tell) → **rows in one list**.
- Provider chips on the pooled chart (ref-4 has them) → **restricted to
  the account list**; the quota endpoint is not provider-scoped, so a
  provider filter on the aggregate would fabricate data. Standing brief
  rule, kept.
- An always-on projection line → **gated + caveated** (see §7): real
  series contain reset jumps and idle-gap drain spikes (a live sample
  showed 300%/h between two sparse points and −2.09%/h after a refill).

---

## 2. Color — 60 / 30 / 10

### 60% base (page)

| Token | Hex | Role |
|---|---|---|
| `--color-bg0` | `#101214` | Page base, rail, tab bar, inputs' surround |
| `--color-bg1` | `#191D20` | Panels, cards, lists |
| `--color-bg2` | `#23292E` | Raised: selection pills, inputs, hover, tooltip body |
| `--color-bg3` | `#2B3339` | Highest: chip tracks, bar tracks, pressed |
| `--color-line` | `#30373D` | Hairlines, card borders, grid lines |
| `--color-line2` | `#43515B` | Strong hairline: input borders, crosshair, dividers |

Ink ladder (on graphite; all AA-checked):

| Token | Hex | bg0 | bg1 | bg2 | bg3 |
|---|---|---|---|---|---|
| `--color-hi` | `#EDF1F3` | 16.52 | 14.93 | 12.94 | 11.30 |
| `--color-mid` | `#B0BAC2` | 9.52 | 8.60 | 7.46 | 6.51 |
| `--color-low` | `#98A5AF` | 7.45 | 6.73 | 5.84 | 5.10 |

(WCAG sRGB contrast ratios recalculated against the final hexes. Every
ink/surface pair clears 4.5:1, including `low` on bg3.)

### 10% signal accent

| Token | Hex | Role |
|---|---|---|
| `--color-accent` | `#F2A93B` | The point: hero number, active nav, live dot, chart lead, primary button, focus ring |
| `--color-accent-hi` | `#FFC15A` | Hover/active on accent, brighter chart state |
| `--color-accent-wash` | `rgb(242 169 59 / 0.08)` | Area fill under the lead line (flat, no gradient) |
| `--color-accent-dim` | `rgb(242 169 59 / 0.6)` | Projection dashes, secondary emphasis |

Accent contrast: 9.4:1 on bg0, 8.5 on bg1, 7.4 on bg2, 6.4 on bg3 (text AA
everywhere). Dark ink `#101214` on accent: 9.4:1 — this is how primary
buttons and the "of totalPct" adjacency stay readable.

Accent discipline (rules, not vibes):

- Amber **never marks status**. Status is ok/warn/err. Cooldown stays warn.
- Warn (`#E7C17E`, pale buff, 41° hue, low saturation) vs accent (37°,
  saturated signal): adjacent only in the legend-free stat strip; warn is
  never interactive, never selected, never a fill > 3px tall.
- Claude's series color `#E08A6D` (17°) never appears in a chart where the
  accent is a series — accent only leads pooled/traffic charts, provider
  colors only lead provider-breakdown charts.
- One amber element per screen region; if two numbers on screen are amber,
  one of them is wrong.

### Status (unchanged, AA-checked in repo)

`--color-ok #82C4A4` · `--color-warn #E7C17E` · `--color-err #ED9296`

### Provider identity (chart series colors — each color means a provider)

| Provider | Hex | Note |
|---|---|---|
| codex | `#35B489` | existing |
| claude | `#E08A6D` | existing |
| grok | `#A99BE0` | existing |
| opencode-go | `#7B9DE8` | **applied** as token `--color-opencode` (was `bg-accent`; amber accent would repaint it) |
| zai | `#C988C0` | **applied** in `@theme` + `Status.tsx` (`bg-zai`, label "Z.AI"); orchid is the only unclaimed hue family — distinct from green/salmon/violet/blue at 6px dot size. Provisional pending Lucky's brand check. A spare `--color-gemini #7B9DE8` twin of opencode exists in `@theme` for future provider rows. |

Chart series palette (non-provider charts): lead = accent; secondary
(errors) = err; capacity/ceiling = line2; projection = accent-dim dashed.

### Derived tokens

| Token | Value |
|---|---|
| `::selection` | accent @ 28% |
| focus ring | `2px solid var(--color-accent)`, offset 2 (unchanged) |
| scrollbar thumb | `#2A3138`, 2px bg0 border (existing behavior) |
| `--shadow-pop` | `0 8px 24px rgb(0 0 0 / 0.45)` — **tooltips, modals, sheets only**; cards never carry shadows |

---

## 3. Typography

Installed via @fontsource in `web/src/main.tsx`: **Archivo** 400/500/600/700,
**IBM Plex Mono** 400/500. No new font deps.

- Archivo is the only UI face. Weight and size carry hierarchy; tracking
  tightens as size grows. **No ALL-CAPS labels anywhere** (copy standing
  rule: sentence case).
- IBM Plex Mono: real identifiers only — key hashes, model ids, account
  ids, config.yaml, enroll tokens, request ids. Never statuses, nav,
  labels, or numbers-that-aren't-identifiers.

Scale (the only sizes; unchanged steps + one new hero step):

| Token | Size | Weight | Tracking | Use |
|---|---|---|---|---|
| `--text-micro` | 12 | 400 | 0 | rail tooltip sub, version |
| `--text-fine` | 12 | 400/500 | 0 | table heads, meta, axis labels |
| `--text-caption` | 13 | 400 | 0 | labels, hints, purpose sub-lines |
| `--text-small` | 14 | 400 | 0 | descriptions, list body |
| `--text-body` | 15 | 400 | 0 | default body |
| `--text-lead` | 15 | 500 | 0 | section titles, brand |
| `--text-stat` | 19 | 500 | -0.01em | stat strip values |
| `--text-title` | 32 | 500 | -0.02em | page titles |
| `--text-display` | 40 | 500 | -0.02em | secondary display |
| `--text-hero` | `clamp(40px, 6vw, 56px)` | 600 | -0.03em | **the one hero number per screen** |

Numbers always `tnum` (tabular) — existing utility. Hero purpose line:
13px `mid`, max-w-prose, sits 8px under the hero. Section labels: 13px
`mid` sentence case ("Pooled quota remaining"), never caps, never eyebrows.

---

## 4. Spacing, radii, layout constants

Standing standards (unchanged, restated for the record):

- Spacing scale **8 / 12 / 16 / 20 / 24** only. Card padding 16 mobile /
  20 desktop. **12px** between cards. Labels sit **6px** above inputs.
  Page header → first content/controls row is **24px** (PageHeader
  margin, matches the section rhythm).
- Control rows: fixed control column **min 64px** (text never wraps under
  a toggle).
- Sticky/docked elements carry real insets: mobile
  `bottom: calc(64px + env(safe-area-inset-bottom) + 12px)`,
  desktop `lg:bottom-4`.
- Mobile inputs 16px font (no iOS zoom); 44px touch targets (`hit`).
- Sections sit 24px apart; the page header block sits 24px above the
  first controls row.

Radii ladder (unchanged): `sm 4` segments/chips · `md 6` inputs/buttons ·
`lg 8` cards · `xl 12` modals/sheets.

Content column: max-w **1120px**, centered in the space right of the rail;
`px-4` mobile, `px-6` desktop.

---

## 5. Navigation system

### Desktop (≥1024px): icon rail, 64px

```
1440
┌────┬────────────────────────────────────────────────────────────────┐
│ ◳  │                                                                │
│    │   Page title                                      [actions]    │
│ ▣ D│   Purpose line for this page.                                  │
│ ○ F│                                                                │
│ ○ U│     content column, max 1120px                                 │
│    │                                                                │
│ ───│                                                                │
│ ○ A│                                                                │
│ ○ M│                                                                │
│ ○ R│                                                                │
│ ───│                                                                │
│ ○ K│                                                                │
│ ○ E│                                                                │
│    │                                                                │
│ ● 6│                                                                │
│ ▣ S│                                                                │
│ ⎋  │                                                          v1.2 │
└────┴────────────────────────────────────────────────────────────────┘
 64px, bg0, border-right line.  ▣ = active (bg2 pill + accent icon)
```

- **Brand**: Mark 28px, top, 16px padding; button title = "Hangar
  v{version}" (version lives on the tooltip, not as rail text).
- **Items**: 44px hit area (the app-wide ≥44 floor), 20px lucide icon,
  centered. Groups separated
  by 16px + no separator line (silence groups them, per ref-1).
  - Group 1 (observe): Dashboard (gauge), Live feed (activity), Usage
    (bar-chart-3)
  - Group 2 (operate): Accounts (users), Models (boxes), Routing (arrow-
    left-right / shuffle)
  - Group 3 (access): API keys (key-round), Environments (monitor-smartphone)
- **Active**: bg2 pill + accent icon color. No left tick on desktop
  (ref-1's pill is quiet; restraint). Hover: text hi; focus-visible ring.
- **Tooltips** (all rail buttons): dark card right of the icon — bg2,
  border-line2, radius-md, shadow-pop, 12px padding, caption text;
  300ms hover delay, fade+4px rise 120ms; shows on focus-visible too.
- **Bottom cluster**: pool pill (ok/warn dot 6px + `6/8` fine text,
  tooltip "6 of 8 accounts can serve"; dot pulses only when serving),
  Settings, sign-out (hidden in gateway mode). Version lives on the brand
  tooltip (`Hangar v{x}`) and the More-sheet footer, not as rail text.
- The global header row is **gone** on desktop; PageHeader owns the top.

### Mobile (<1024px): slim header + bottom tabs

```
390
┌─────────────────────────────────┐
│ ◳ Hangar              ●6/8  ⎋  │  56px header
├─────────────────────────────────┤
│  (content, px-4)                │
│                                 │
├─────────────────────────────────┤
│  ▔Home  Accounts  Feed  Usage ⋯ │  64px + safe-area
└─────────────────────────────────┘
```

- Header 56px: brand left; right cluster = pool pill + sign-out.
- Tab bar: Home / Accounts / Feed / Usage / More — icons 20px, 12px
  labels, 64px rows (≥44px targets). Active: accent icon + shared top
  tick (2px×24px) that **slides** between tabs (transform 200ms; see §6).
- **More sheet**: bottom sheet (slides up 240ms, backdrop fade), grouped
  list rows 48px with icons — Operate: Models, Routing; Access: API keys,
  Environments; System: Settings. Groups get 13px mid headers.

### Route transitions

Implemented as **keyed CSS**, with `viewTransition` declared on every
rail/tab/sheet link as progressive enhancement (where the browser supports
the View Transitions API its snapshot crossfade rides along; the owned,
guaranteed transition is the CSS one). The shell re-keys the route wrapper
on `pathname`, so a navigation replays one 200ms fade + 4px rise — while
poll refreshes keep the key and never replay it:

```css
@media (prefers-reduced-motion: no-preference) {
  .route-enter { animation: route-in var(--dur-2) var(--ease) both; }
}
@keyframes route-in { from { opacity: 0; transform: translateY(4px); } }
```

One animation per navigation (the route wrapper's). Content-level
`data-enter` is for in-panel swaps (skeleton→content), never stacked on
top of a route change. Login ↔ panel transitions stay plain (auth
boundary, not a page nav; the login route sits outside the keyed wrapper).

---

## 6. Motion

One easing family, three durations, transform/opacity/color only.

| Token | Value | Use |
|---|---|---|
| `--ease` | `cubic-bezier(0.2, 0, 0, 1)` | everything |
| `--dur-1` | 120ms | hovers, fades, tooltips, toasts out |
| `--dur-2` | 200ms | selection pills, tab tick, sheet backdrop, route pair |
| `--dur-3` | 320ms | chart draw-in, number tween, sheet slide, skeleton swap |

Inventory (each is a named, owned behavior):

1. **route.vt** — view-transition pair above. Disabled under reduced motion.
2. **chart.draw-in** — the whole plot (area, capacity, projection) is
   revealed by an SVG `clipPath` rect that scales X 0→1,
   transform-origin left, 320ms (`chart-reveal`); the area fill fades in
   120ms (`chart-area`). Transform-only — no dashoffset animation, so the
   compositor owns every frame. A `key` on the clip rect
   (`${range}-${metric}`) restarts the reveal on mount and on range/
   metric switch only — the 15s/60s poll refresh swaps paths silently.
   Reduced motion: renders final state.
3. **number.tween** — hero + stat values tween via rAF over 320ms on
   change; tabular-nums so width is stable. Reduced motion: snap.
4. **tab.tick** — mobile tab bar + `Segmented` share a sliding selection:
   one absolutely-positioned element translating between measured slots,
   200ms transform. Falls back to per-item state when the control wraps.
5. **skeleton.swap** — static shape-matched skeletons (no shimmer loop);
   on arrival the skeleton fades 120ms and content rises 4px + fades
   160ms (`fade-in` utility).
6. **tooltip.fade** — chart tooltip and rail tooltips: 120ms fade + 4px rise.
7. **live.pulse** — the ONLY loop in the app: serving dot, opacity 1→0.4→1,
   2.4s, paused under reduced motion and when the pool isn't serving.
8. **feed.enter** — LiveFeed row prepends: 160ms fade + 4px drop-in, only
   for streamed rows (never the initial backlog, never while paused).
9. **modal** — backdrop fade 160ms; card scale 0.98→1 + fade 160ms; close
   120ms. Sheets slide 240ms.
10. **dialog.focus** — no scale on buttons, no hover:scale anywhere.

Reduced motion: the existing global `transition/animation-duration: 0.01ms`
rule stays, plus explicit guards for tween/draw-in/vt/pulse listed above.

---

## 7. Data presentation

### Numbers & formats (existing lib/format.ts, restated)

| Thing | Format | Example |
|---|---|---|
| pooled remaining | `412%` + adjacent `of 800%` (14px mid) | hero |
| weekly pooled | `157% of 200%` | stat strip |
| drain | `~7.4%/h` (1 decimal, abs < 0.05 → hide); refill: `+2.1%/h recovered` | hero sub / strip |
| countdowns | `resets in 3h 50m`; passed: `reset passed, awaiting a request` | bars |
| token counts | `41.2k`, `3.1M` (fmtTok) | rows |
| latency | `412ms` / `1.24s` | feed |
| axis | 14:05 short spans; `Wed 14:05` multi-day | charts |
| crosshair title | `Thu, Nov 12, 2:45 PM` (chart `stamp()`) | tooltip |

### Charts

One line/area engine (existing AreaChart, extended). Rules:

- Y domain: padded, snapped to 1/2/5 steps (existing niceStep), floored
  at 0 for counts/percents; **quota charts set `maxValue` = capacity**
  so dips read against the ceiling.
- Quota chart plots **two series**: remaining (accent, 1.5px, filled
  wash 8%) and capacity (line2, 1px, no fill). Capacity moves when
  accounts join/leave the reporting set — showing it is the honesty
  feature; without it a dip is indistinguishable from an account leaving.
- Traffic chart: requests (accent) + errors (err, 1px, 75%).
- Midnight day-boundary ticks (existing) for multi-day spans.
- Grid: horizontal hairlines only (line), 12px axis text (low).

### Tooltip anatomy (ref-3, exact)

Card: bg2, border-line2, radius-md, shadow-pop, p-3 (12px), min-w 148px,
clamp to chart bounds, follows crosshair. Content:

```
Thu 12 Nov, 2:45 PM          ← 13/500 hi
● Remaining            412%  ← 8px accent dot, 12px mid, tnum hi right
─ Capacity             800%  ← line2 swatch (2×8 rounded line, not a dot)
─ In use               388%  ← computed totalPct − remainingPct
┈ hairline (line)  mt-2 pt-2 ┈
Drain                  ~7%/h ← optional, only on quota chart
```

Crosshair: 1px line2 full plot height; data point: 3.5px accent ring on
bg0 fill. Tooltip fades 120ms; no arrows.

### Projection (ref-4's dashed line — gated)

Source: `quotaProjection()` in `web/src/lib/quota.ts` — an OLS fit of
remainingPct against time over the latest **stable-capacity segment**
(`quotaTrend`; capture pairs where capacity changed are excluded, so
account arrivals aren't misread as drain — never an average of per-point
rates). Draw ONLY when:

1. range is 6h or 24h (7d never — resets dominate);
2. the stable segment holds ≥ 8 samples (≥ 2 valid drain pairs);
3. fitted drain > 0.1%/h;
4. the last capture is fresh (≤ 30 min old);
5. horizon = `min(12h, remaining ÷ drain, next reported reset − last
   capture)` — the dashes always **stop at the next reported reset**.

Style: 1.5px dashed (6 4) accent-dim; projected-zero gets a 3px hollow
accent circle + tiny label `empty ~22:40`. Hover on the dashed segment:
tooltip header reads `Projected · Thu 20:10` with the ETA row. Copy under
the chart (12px low): "Projection assumes the recent pace holds. Resets
refill the pool." No projection when refilling — the hero sub-line flips
to `+X%/h recovered` instead.

Data caveats (design commitments, not implementation notes):
- The sampler records every 5 minutes and dedups; idle gaps make
  point-to-point drain noisy (a real series showed 300%/h between sparse
  points). **Never display per-point `drain_per_hour`**; display only the
  capacity-safe fit, prefixed `~`, hidden when < 2 valid points.
- `totalPct` changes as accounts enter/leave the reporting set. Pooled
  numbers always carry the reporters count nearby ("across 2 of 2
  accounts").
- A passed reset time is not proof of refill (quota.ts comment) —
  countdowns flip to "reset passed, awaiting a request"; never show 100%.

---

## 8. Components

| Component | Treatment |
|---|---|
| `PageHeader` | title 32/500 + purpose 14 mid (max-w-prose, one line ideally) + actions right; 24px to content |
| `Panel` / `.card` | bg1, radius-lg, **no shadow**; header 12px above body (unchanged) |
| `Segmented` v2 | bare container (no inset track), labels 14px, active = bg2 pill that **slides** (§6.4, radius-md); wrap fallback = per-item bg2 when slots can't be measured; 44px targets (`min-h-11`) |
| `Chip` (filter) | radius-sm, 13px, count in low: `Codex 6`; active bg2 text hi; provider chips show the provider dot |
| `StatStrip` | bg1 card, grid 2-col mobile / 4-col desktop, cells divided by hairline border-l (first none); value 19/500 tnum, label 12 mid, sub 12 low; padding 16/20 |
| `Hero` | label 13 mid → number hero-step 600 tnum hi + `of X` 14 mid baseline → purpose line 13 mid 8px below |
| `AreaChart` | extended per §7; height 224 desktop / 144 mobile (quota), 248/192 (traffic) |
| `ChartSkeleton` | bg2/40 block at chart height + two hairline axis rows; swaps via skeleton.swap |
| `ListRow` (`.work-list > article`) | p-4 md:p-5, hairline dividers; title 15/500, meta 13 low; actions right on desktop, below on mobile |
| `LimitBar` | unchanged mechanics (3px track bg3, fill accent→err drift, countdown right); window name 12 low |
| `AccountCard` row | provider dot + label 15/500 + state pill right; bars; caption `Recorded 4m ago`; reason line warn (when set); Pause/Resume sm button |
| `StatusPill` / dots | unchanged (dot 6px + 13px label) |
| `Button` primary | **bg-accent text-bg0** (9.4:1); one primary action per view |
| `NumField` | unchanged (standing rule) |
| `ControlRow` | unchanged 64px control column |
| `Modal` / `DangerConfirm` | §6.9 motion; danger confirm uses err border/text rules already in repo |
| `Toast` | bg2 card, shadow-pop, bottom-right desktop / above tab bar mobile; enter 160ms, exit 120ms |
| `EmptyState` | title 15/500 + body 14 mid + verb-first CTA; sits inside the list panel |
| `LoadError` | `.error-note` (bg2, radius 8) + message 14 + `Try again` accent button (unchanged) |
| Rail tooltip | §5 |
| `PoolPill` | rail (desktop) / header (mobile); see §5 |

---

## 9. Pages

Common: every page = PageHeader (title + purpose) → controls row (12px
below) → sections 24px apart, cards 12px apart. ONE hero per screen.

### 9.1 Dashboard (wiped + rebuilt, quota-first)

**1440:**

```
┌────┬────────────────────────────────────────────────────────────────┐
│ ▣  │  Dashboard                                                     │
│    │  See the pool's remaining capacity and who's serving.          │
│    │                                                                │
│    │  ┌ Pooled quota remaining ──────────────────── [6h·24h·7d] ┐   │
│    │  │                                                        │   │
│    │  │  412% of 800%                  ~7.4%/h · reset 3h 50m  │   │
│    │  │  Across 2 of 2 accounts; updates as they serve.        │   │
│    │  │                                                        │   │
│    │  │   remaining ▴ (accent)  vs  capacity ─ (line2)         │   │
│    │  │   ▁▂▃▄▅▄▃▂▁ ┄┄┄ dashed projection (gated)              │   │
│    │  │   Projection assumes the recent pace holds. …          │   │
│    │  └────────────────────────────────────────────────────────┘   │
│    │  ┌─────────────┬──────────┬───────────┬────────────────┐      │
│    │  │ 157% of 200%│ ~7.4%/h  │ 1 of 1    │ 312 requests   │      │
│    │  │ weekly      │ drain    │ serving   │ today, 0 err   │      │
│    │  └─────────────┴──────────┴───────────┴────────────────┘      │
│    │                                                                │
│    │  Accounts                        [All 2] [Codex 1] [Zai 1]    │
│    │  ┌────────────────────────────────────────────────────────┐   │
│    │  │ ● codex-work                            Active [Pause] │   │
│    │  │   5h window   ▬▬▬▬▬░░░░░ 10%   resets in 3h 50m        │   │
│    │  │   Weekly      ▬▬▬▬▬▬▬▬░░ 83%   resets in 1d 21h        │   │
│    │  │   Recorded 4m ago                                      │   │
│    │  ├────────────────────────────────────────────────────────┤   │
│    │  │ ● zai-plan …                                           │   │
│    │  └────────────────────────────────────────────────────────┘   │
│    │                                                                │
│    │  Traffic                                                       │
│    │  ┌ last hour requests + errors area chart ─ today stats ┐     │
└────┴────────────────────────────────────────────────────────────────┘
```

**390:**

```
┌─────────────────────────────────┐
│ ◳ Hangar              ●1/2  ⎋  │
├─────────────────────────────────┤
│ Dashboard                       │
│ See the pool's remaining        │
│ capacity and who's serving.     │
│                                 │
│ ┌─────────────────────────────┐ │
│ │ Pooled quota remaining      │ │
│ │ [6h] [24h] [7d]             │ │
│ │ 412% of 800%                │ │
│ │ ~7.4%/h · reset 3h 50m      │ │
│ │ chart 144px                 │ │
│ └─────────────────────────────┘ │
│ ┌──────────────┬──────────────┐ │
│ │ 157% of 200% │ ~7.4%/h      │ │
│ │ weekly       │ drain        │ │
│ ├──────────────┼──────────────┤ │
│ │ 1 of 1       │ 312 requests │ │
│ │ serving      │ today, 0 err │ │
│ └──────────────┴──────────────┘ │
│ Accounts  [All 2] [Codex 1]     │
│ ┌─────────────────────────────┐ │
│ │ ● codex-work…     Active    │ │
│ │ 5h     ▬▬▬▬░░░░ 10%         │ │
│ │ Weekly ▬▬▬▬▬▬░░ 83%         │ │
│ │ resets in 3h 50m   [Pause]  │ │
│ └─────────────────────────────┘ │
│ Traffic …                       │
├─────────────────────────────────┤
│ Home Accounts Feed Usage   ⋯   │
└─────────────────────────────────┘
```

Composition rules:
- **Hero** = pooled remaining (quota.pooled). Adjacent "of totalPct";
  sub-line = fitted drain + next reset (from `nextReset()` across account
  limits). Purpose line = reporters count + update honesty.
- Hero copy when nothing reports: hero shows `—`, purpose line
  "No accounts have reported quota yet. It appears as accounts serve
  requests."
- Chart panel header carries the range Segmented (right).
- **Stat strip**: weekly pooled / drain / serving (pool.active of total) /
  today requests + errors (summary.today). Serving value amber ONLY when
  0 (a warning point) — otherwise hi ink; amber stays on the hero.
- **Accounts section**: provider chips with counts (client-side filter of
  the list ONLY — never the chart). Row layout above; Pause/Resume stays
  on the row (dashboard is operational); Remove lives on Accounts page
  only.
- **Traffic** (below the fold): last-hour area chart + 3 quiet stats
  (today requests / tokens in+out / errors) + link "Open Usage".
- Data plumbing: existing `api.summary`, `api.accounts.list`,
  `api.quotaHistory(range)` + `lib/quota.ts` helpers; 15s refresh
  (visibility-gated, already in hooks). Range persisted in
  `preferences`.

Interactions: range switch → chart.draw-in re-run; hover tooltip per §7;
Pause/Resume → row button swaps label instantly, toast on failure;
chips → list filter, chart untouched.

Loading: PageLoading (3 rows) for first paint; chart panel shows
ChartSkeleton until `quota.range === range`; poll updates swap silently.
Error: summary/accounts failure → PageError; quota failure → LoadError
inside the chart panel only (hero shows last good pooled values with an
"updates paused" caption — stale data is labeled, never dropped).

Empty: no accounts → EmptyState with "Add account" primary CTA; empty
series → in-panel line "No quota history in this range yet. Quota updates
arrive as accounts serve requests."

### 9.2 Accounts

```
1440
│  Accounts                                          [+ Add account] │
│  Sign in providers and manage their quota windows.                 │
│  ┌──────────────────────────────────────────────────────────────┐  │
│  │ ● codex-work              Active            [Pause] [Remove] │  │
│  │   5h  ▬▬▬▬▬░░░░ 10% · resets 3h 50m                          │  │
│  │   wk  ▬▬▬▬▬▬▬░░ 83% · resets 1d 21h                          │  │
│  │   24h: 312 requests / 41.2k in / 8.1k out  · seen 4m ago     │  │
│  ├──────────────────────────────────────────────────────────────┤  │
│  │ …                                                            │  │
│  └──────────────────────────────────────────────────────────────┘  │
390: same rows stacked; actions move under the bars (44px targets)
```

- Rows keep LimitBars + identity + burn; Remove opens DangerConfirm
  ("Remove codex-work? The auth file stays on disk; you can add
  it again." / buttons "Remove" danger + "Cancel").
- Add wizard (existing AddAccountWizard) restyled: provider picker as
  chip row (with dots), label input, device-code panel — code in Plex
  Mono 500 with copy button, progress line, expired state.
- Loading: CardSkeleton ×3. Error: PageError. Empty: "No accounts yet.
  Add one to start serving requests." + primary "Add account".
- Cooldown rows: reason in warn text; cooldownUntil countdown caption.

### 9.3 Environments

```
1440
│  Environments                                 [+ Connect machine]  │
│  Machines that reach the proxy through an environment token.       │
│  ┌──────────────────────────────────────────────────────────────┐  │
│  │ work-laptop        macOS · v1.4.2          Connected 12m ago │  │
│  │ key env-work-laptop (mono)  1,204 requests   [Disable key]   │  │
│  └──────────────────────────────────────────────────────────────┘  │
```

- Row: name 15/500; platform+version caption; last seen rel; lifetime
  requests tnum; key name mono; actions = **Disable/Enable key**
  (PATCH keys) **and Revoke** (danger confirm) — Disable mutes access
  without destroying the credential; Revoke stays for removal.
- Connect modal: name input → minted token panel (Plex Mono, copy, "shown
  once"), plus the connect command snippet (mono block).
- Empty: "No machines connected. Create an environment, then run the
  connect command on the machine." + primary "Connect machine".

### 9.4 Keys

```
1440
│  API keys                                       [+ Create API key] │
│  Consumer keys for clients that call the proxy.                    │
│  ┌──────────────────────────────────────────────────────────────┐  │
│  │ lcd-demo      hk-9f3e…21ab (mono)        60 rpm   [Disable]  │  │
│  │ Bound to codex-work… · last used 12m ago        [Delete]     │  │
│  └──────────────────────────────────────────────────────────────┘  │
```

- Hash shown as the stored fingerprint `first6…last6`, mono, title
  "Stored key fingerprint"; copy copies the full hash.
- **Identifiers in the §9.4/§9.3 sketches are illustrative only** (e.g.
  the `hk-` prefix, "hk-9f3e…21ab"): the UI invents no key format, API
  path, header or identifier name — engine-owned names pass through
  untouched (PARITY surface).
- rpm shown as "N requests/min" or "no rate limit"; 0 accounts = "all
  accounts".
- Create modal → success state shows raw key once (mono, copy, "This key
  is shown once. Copy it before closing, reloading or leaving this
  page.").
- Enabled/disabled is a Toggle per row (label "Enable {name}") with a
  "Disabled" caption when off — replaces the earlier dim+pill sketch; the
  destructive action is Revoke (danger confirm).
- Empty: "No API keys yet. Create one to let a client call the proxy."

### 9.5 LiveFeed

```
1440
│  Live feed                     ● live   [Pause]                    │
│  Every request as it's served.                                     │
│  [Status all▾] [Provider all▾] [Account all▾] [Model all▾]         │
│  ┌──────────────────────────────────────────────────────────────┐  │
│  │ 14:32:05 ● codex  gpt-5.2 (mono)  chat  412ms  200  1.2k/4k  │  │
│  │ 14:32:01 ● zai    glm-5.3        chat 1.24s  200  8.1k/2k    │  │
│  └──────────────────────────────────────────────────────────────┘  │
390: rows wrap to two lines; filters collapse into a Disclosure.
```

- Live dot pulses only while connected (allowed loop); "Paused" chip
  replaces it when paused. feed.enter motion for streamed rows only.
- Row click copies request id (existing). Errors: status in err tone +
  errorKind caption.
- Connection states: "Connecting…" quiet caption; drop → banner
  "Stream disconnected. Reconnecting…" inside the panel; give up →
  LoadError with "Try again".
- Empty backlog: "No requests yet. Point a client at the proxy to see
  them live."

### 9.6 Models

- Provider groups: header = provider dot + name + count (13 mid); rows:
  display name 15/500 + mono id caption + visible Toggle right; expand
  (chevron) reveals context window + reasoning levels (mono for ids).
- Search field (only true ≥8-row list — Models qualifies) with clear;
  no-match: "No models match “q”. Clear the search to see the catalog."
- Hidden list: Disclosure at bottom; each entry mono + un-hide button;
  unknown-hidden entries marked "no longer in catalog".
- Toggle = instant PUT + optimistic row state; failure → toast + revert.
- Empty catalog: "No models catalogued yet. They appear when the proxy
  serves a request for each provider."

### 9.7 Routing

- Panels in one column: Account selection (strategy Segmented
  fill-first/round-robin), Session affinity (Toggle + affinity minutes
  NumField), Failover (attempts NumField, cooldown NumField, transient
  statuses as readonly chip list with hint), Model overrides (mono id +
  provider select rows; remove).
- Save dock: **sticky** (fix the current `position: relative`): mobile
  `bottom: calc(64px + env(safe-area-inset-bottom) + 12px)`,
  `lg:bottom-4`; appears (fade+rise 160ms) only when dirty; shows
  "Save changes" primary + "Discard" ghost; unsaved indicator dot on the
  rail? No — keep local.
- Error: server validation message inline above the dock; fields stay.
- Loading: PageLoading; Empty n/a.

### 9.8 Settings (ref-1 list rhythm)

```
1440 (content max 640px, left-aligned in column)
│  Settings                                                      │
│  Panel access, server address and the raw config file.         │
│  Panel access ──────────────────────────────── (13 mid header) │
│  ┌──────────────────────────────────────────────────────────┐  │
│  │ Proxy sign-in                  [Password ▸ Gateway]      │  │
│  │ Gateway secret  hk-9f…  [Copy] [Rotate]  (gateway mode)  │  │
│  └──────────────────────────────────────────────────────────┘  │
│  Server address ───────────────────────────────────────────    │
│  ┌ Host [0.0.0.0]  Port [8080]  (NumField port) ───────────┐   │
│  Server file ──────────────────────────────────────────────    │
│  ┌ config.yaml editor (Plex Mono 13, min-h 320) ───────────┐   │
│  │ [Save config]  sticky dock when dirty                    │   │
│  Export & import ▸ (Disclosure: config + usage files)         │
```

- Group headers: 13px mid sentence case, 16px above, 12px below —
  ref-1's grouped-list rhythm without its search (rule: search at ≥8
  sections; here 3).
- Implemented as Disclosure groups with live summaries — Panel access
  ("Password login" / warn "Proxy sign-in"), Server address (`host:port`
  / warn "Unsaved changes"), config.yaml ("N lines · saved"), Export &
  import ("Config and usage files"). **Panel access defaults open**; the
  raw YAML editor stays inside its collapsible group (editor 16px mobile
  per the iOS rule, 13px from lg). Draft restore + beforeunload guard
  when dirty.
- Mode flip runs the existing DangerConfirms; secret reveal = copy-only
  (first/last 6 shown, mono).
- YAML save error: server message above the dock: "That YAML didn't
  parse. Fix the error and save again." + detail line.
- First run (no password): password Set panel states (existing flows).

### 9.9 Usage (ref-2 anatomy, rebuilt)

```
1440
│  Usage                                                       │
│  Request volume, tokens and errors across the pool.          │
│  [Requests·Tokens]                [24h·7d·30d]               │
│  ┌────────────────────────────────────────────────────────┐  │
│  │ Requests in the last 24 hours                          │  │
│  │ 1,204                        12.4k in / 3.1k out       │  │
│  │ main area chart (errors secondary)                     │  │
│  └────────────────────────────────────────────────────────┘  │
│  ┌──────────┬──────────┬──────────┬─────────────────────┐    │
│  │ 3.1k out │ 0.8% err │ 62% cached│ 1,204 requests     │    │
│  │ tokens   │ rate     │ input    │ hero twin (stat)   │    │
│  └──────────┴──────────┴──────────┴─────────────────────┘    │
│  By provider (thin bars, provider colors — ref-2)            │
│  ● Codex     912  ▬▬▬▬▬▬▬▬▬▬░░░  76%                         │
│  ● Zai       292  ▬▬▬▬░░░░░░░░░  24%                         │
│  By model (rows: mono id / requests / tokens)                │
│  By account (rows: label / provider / requests / tokens)     │
```

- Metric Segmented switches hero + chart series (requests | tokens =
  tokensIn+tokensOut honest sum, labeled "tokens processed" — no, label
  it plainly "tokens"). ONE hero at a time.
- Provider bars aggregate client-side from `byAccount` (each row carries
  provider) — honest math, no new endpoint. Bar 4px, provider color,
  track bg3, % right, count left.
- Range persistence + 60s refresh (existing). Empty: existing copy.

### 9.10 Login

- Standalone, centered column max-w 340: Mark 28 + "Hangar" 15/500,
  title 32/500, purpose 14 mid, form card bg1 radius-lg p-5, inputs
  16px mobile, primary button full-width h-12 mobile / h-10 desktop
  (the amber point of this screen).
- Modes (existing behavior, restyled): bootstrap ("Set your password"),
  login ("Sign in"), gateway notice card (no form).
- Errors inline 14 err: "Wrong password. Try again." / "Pick at least 8
  characters." / mismatch line. Busy: label swaps to "Checking…".
- Boot failure (parent's new state): "Couldn't reach the panel. Check
  the connection and try again." with retry.
- Bootstrap footnote (existing copy) stays: local-only until password set.

### 9.11 404

Existing copy kept; restyled to PageHeader-less simple block + "Open
Dashboard" quiet-link.

---

## 10. Responsive priorities

1. **390px first for lists**: every list row must stack (identity → bars
   → meta → action) without horizontal scroll; actions ≥44px.
2. Charts: 144px tall on mobile (quota) / 192 (traffic); tooltips clamp;
   touch-drag = crosshair (pointermove), leave hides.
3. Stat strips: 2×2 on mobile, 4-up desktop.
4. Rail → tab bar at <1024; More sheet groups the rest.
5. Desktop-only density (multi-column strip, inline actions) degrades to
   stacked rows; nothing hides information on mobile — controls move,
   data never.
6. Test set: 390 / 768 / 1024 / 1440; fixture mode (`?fixture`) supplies
   data for screenshot passes.

---

## 11. Accessibility floor (standing, restated)

Visible `:focus-visible` ring (accent), AA pairs per §2 table, semantic
buttons/links (`aria-current="page"` on nav), `prefers-reduced-motion`
kills tween/draw-in/vt/pulse, charts expose `role="img"` + label +
summary line, live feed rows are a log (`aria-live="polite"` region
announcing only the newest row count, not each row), modals trap focus,
danger actions confirm.

---

## 12. Implementation checklist (ordered, parent executes)

1. **Tokens**: swap accent → `#F2A93B` (+hi/wash/dim) in `@theme`; add
   `--text-hero`, `--ease`, `--dur-1/2/3`, `--shadow-pop`; add provider
   `--color-zai #C988C0`, move opencode-go → `#7B9DE8`; update
   `::selection`, scrollbar thumb, `.metric` → hero token; add vt +
   draw-in + fade-in keyframes and reduced-motion guards.
2. **Status.tsx**: `opencode-go: bg-[#7B9DE8]`→ token class, `zai` →
   zai token class (it currently maps `bg-accent`/`bg-mid`).
3. **Shell**: rebuild rail (§5) + tooltips + pool pill relocation; mobile
   header + shared-tick tab bar; More sheet groups; `viewTransition` on
   nav links.
4. **Primitives**: Segmented v2 (sliding pill + wrap fallback), Chip,
   StatStrip, ChartSkeleton, `useTweenNumber`, chart draw-in prop,
   rail tooltip.
5. **Dashboard** rebuild (§9.1) on `lib/quota.ts` + existing endpoints.
6. **Usage** rebuild (§9.9) incl. client-side provider bars.
7. **Accounts / Keys / Environments / LiveFeed** restyle to row system +
   copy pass; feed motion; connection banner.
8. **Routing** sticky save-dock fix + restyle; **Settings** grouped list
   + sticky YAML dock; **Models** polish; **Login** polish.
9. **Audit passes**: reduced motion, keyboard-only walk, 390px walk,
   fixture screenshots at 390 + 1440 (Dashboard + two pages), AA spot
   check on amber usages.

Estimated: no new npm deps; motion is CSS + one rAF hook; ~1.5KB added CSS.

## 13. Risks

- **Amber/warn proximity**: mitigated by saturation gap + the "warn is
  never interactive/selected" rule; verify visually on the Accounts
  cooldown rows and stat strip in the screenshot pass.
- **Primary buttons become amber** = the largest amber surface; standing
  rule limits them to one per view. If it still reads loud in practice,
  fallback is bg2 primary + amber only for the page's single point
  (decision left to review at step 9, flagged here).
- **zai color is provisional** (orchid) — no brand source consulted;
  cheap to change, one token.
- **Projection correctness**: gated + truncated, but a long idle gap
  after heavy burn can still project an early "empty" — the caveat line
  and `~` prefix are the mitigation; do not add ETA to the hero, only
  the chart.
- **View transitions + ScrollReset**: ensure scroll reset applies before
  the new snapshot paints (route-level effect order); else flicker.
- **Sliding Segmented with wrapped rows** on narrow screens — fallback
  documented; test at 390 with the 3-option range control.
- **Contrast audit resolved**: the initial `low`/bg3 estimate was incorrect;
  WCAG sRGB calculation yields 5.10:1. The corrected table is in §2.

---

## 14. Review record (GLM design review, 2026-11-14)

Reviewed against the four references and the six fixture screenshots
(Dashboard/Accounts/Usage at 390 and 1440). **Verdict: ship, with the
fixes below applied first.** The direction holds: one amber point per
region, quiet rail, ref-2 hierarchy on Usage, ref-3 tooltip/legend
anatomy, mobile is the same product restacked.

Accepted implementation decisions (recorded above where they supersede
earlier text): keyed-CSS route transition with declared `viewTransition`;
clip-rect chart reveal (transform-only, no dashoffset); ≥44px targets
everywhere including the rail; stable-capacity OLS projection gated at
8 samples / >0.1%/h / ≤30m freshness / 12h max / stops at next reported
reset; Z.AI orchid token applied; Environments Disable/Enable + Revoke;
Settings = disclosure groups with Panel access default-open; Keys shows
the stored fingerprint (sketch identifiers are illustrative).

Corrections applied by the parent before ship (all P1/P2 and minor items
below are implemented; the near-reset gate has a regression assertion):

1. **Projection stub reads as a rendering bug** (P1). When the next reset
   is near, `quotaProjection` returns a ~29m dash on a 24h axis ≈ 1–2% of
   the plot width — the fixture shows a hair-thin stub that no one will
   read as a forecast. Fix in `AreaChart`: when a projection exists,
   extend the x-domain right by `max(projection span × 1.15, span × 0.06)`
   so the dash and its end marker have room; when the horizon is truncated
   by the reset, drop the dash if its span is < 5% of the window and let
   the caveat line + "Next reset" carry the message instead.
2. **One animation per navigation** (P1). `Page` wraps every route in
   `data-enter` (320ms) *inside* the shell's keyed `route-enter` (200ms)
   — two stacked fades/rises on every navigation. Remove `data-enter`
   from `Page`'s `<main>`; keep it for in-panel skeleton→content swaps.
3. **"1 requests failed"** (P1, Usage stat strip). Singularize:
   `t.errors === 1 ? "1 request failed" : …` (the By-model list already
   does this correctly).
4. **Usage strip cell 4 duplicates the hero** (P2). "233 Requests / In
   the last 24 hours" repeats the hero verbatim. Make it the metric's
   complement: metric=requests → cell shows tokens processed with detail
   "781k in / 307k out"; metric=tokens → cell shows requests. Never the
   same number twice on one screen.
5. **PageHeader actions island on mobile** (P2). When actions wrap under
   the title block they left-align into dead space (visible as the stray
   "Refresh" on the 390 Dashboard). Add `ml-auto` to the actions row so
   wrapped actions right-align.
6. **Accounts row dead space at 1440** (P2). LimitBars are capped at
   `max-w-xl` (576px) inside a 1120px column — a ~440px hole per row.
   Set the bars wrapper to `lg:max-w-none` so bars span the row and the
   reset countdown rides at the bar's right, per the row spec.
7. **Usage controls row** (P2). Three `justify-between` clusters make the
   range control float at an arbitrary x. Group metric + range in one
   left cluster (`gap-3`), Refresh alone right. Unify Refresh to the
   ghost variant (Dashboard already uses ghost).
8. **Amber discipline on links** (P2, polish). `.quiet-link` renders
   "Manage accounts" / "Open Usage" in accent — the amber then appears in
   four roles on one screen (hero, chart, rail, links). Change quiet-link
   to `text-hi` with underline on hover; amber stays: hero number, active
   nav, chart lead, live dot, primary button, focus ring.
9. Minor: axis `hour: "2-digit"` yields "04:40 AM" — prefer `hour:
   "numeric"` ("4:40 AM"); drain-mode empty state should say "No stable
   drain in this range yet" (history exists; pairs don't) instead of the
   no-history line.
- **Prod series noise**: per-point drain must never render (spikes seen
  in live data); the strip/hero use the capacity-safe fit only.

The optional requests/errors legend is implemented on Dashboard Traffic;
Live feed has request rows rather than a chart.
