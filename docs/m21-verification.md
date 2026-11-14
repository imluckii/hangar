# M21 panel revamp — verification record

Release candidate, 2026-11-14. Production deployment is pending the
verification-header clarification described below.

## Design and implementation

Lucky specified the color roles and references. GLM 5.3 Flash chose the
exact palette and screen/motion system through two `delegate_task` runs
on `opencode`, model `zai-coding-plan/glm-5.3-flash`, variant `max`.
Both briefs required `/root/skills/frontend-design/SKILL.md` and all four
reference images. The parent implemented and verified the result.

- Base (60%): graphite `#101214`.
- Raised surfaces and ink (30%): `#191D20`, `#23292E`, `#2B3339`;
  text `#EDF1F3`, `#B0BAC2`, `#98A5AF`.
- Signal accent (10%): amber `#F2A93B`.
- Archivo for the interface; IBM Plex Mono for identifiers.
- Provider colors retain meaning; OpenCode Go uses blue `#7B9DE8`,
  Z.AI uses orchid `#C988C0` (a product token, not a claimed brand color).

The full specification and GLM review are in [design-system.md](design-system.md).
The review verdict was ship after three P1 fixes. All P1/P2 findings and
minor axis/empty-copy/traffic-legend items were implemented.

## Page inventory

| Page | Result |
| --- | --- |
| Dashboard | Replaced the old dashboard with pooled quota remaining, remaining/drain switch, 6h/24h/7d history, capacity line, gated dashed forecast, reset countdowns, quiet stat strip, provider-filtered account rows and traffic below. |
| Usage | Metric and range controls, one hero, main chart, complementary stat strip, provider bars, secondary chart and model/account detail. |
| Accounts | Shared row treatment, full-width desktop limit bars, clear states and unchanged pause/login/remove actions. |
| Environments | Shared rows, machine enrollment/copy flow, disable/enable key and revoke actions. |
| API keys | New shared controls and rows; retained fingerprint, copy-once protection, raw numeric editing, disable/revoke flows. |
| Live feed | Shared filter and row system, semantic request buttons, bounded streamed-row motion and live/paused/reconnect states. |
| Models | Shared catalog controls, provider identity colors, numeric fields and responsive details. |
| Routing | Shared form system, retained numeric drafts and a sticky save dock with real mobile/desktop insets. |
| Settings | Narrow grouped disclosures, Panel access open initially, collapsible raw YAML, retained failed-save drafts and sticky save actions. |
| Login | Shared graphite/amber typography and controls, bootstrap/sign-in behavior and startup retry. |
| Shell | Quiet 64px desktop rail with grouped links and tooltips; mobile header, bottom tabs, sliding active tick and grouped More sheet. |

Standing standards are retained: 8/12/16/20/24 spacing, 16/20 card padding,
12px card gaps, 64px control column, NumField, real sticky insets,
identifier-only monospace, one hero, 44px targets, 16px mobile inputs,
visible keyboard focus and reduced motion.

## Motion inventory

One easing family, `cubic-bezier(.2,0,0,1)`, and 120/200/320ms durations:

- One keyed route entrance per navigation; no second Page entrance.
- Chart transform/opacity reveal, keyed to range/metric changes rather than polling.
- Number tweens on changed values.
- Sliding segmented selection pill and mobile active-tab tick.
- Modal/sheet, tooltip and content-reveal transitions.
- Streamed-row entrance; only an actively live indicator pulses.
- Reduced motion renders final values and disables chart/route/loop motion.

No new npm dependencies. No engine, provider, relay, config, API path or
header changes; no new server endpoints.

## Data honesty and hardening

Quota uses the freshest live/persisted capture, excludes absent windows,
keeps idle gaps proportional to time, and fits only stable capacity.
Raw per-capture drain spikes are never plotted. Forecasts require eight
samples, positive drain above 0.1%/h and data at most 30 minutes old; they
stop at the next reported reset or 12 hours and are disabled for 7d.
Forecasts below 5% of recorded span are withheld with their legend, while
the reset countdown remains available. The chart leaves room beyond a
visible forecast. Passed resets do not invent a replenishment.

Provider chips filter only account rows, because the aggregate endpoint
is not provider-scoped. Usage from removed accounts stays unattributed.
Range request races cannot replace the last selected range. Failed refreshes
retain known data and offer retry. Blocked browser storage is tolerated.
Startup errors and render failures have recovery paths. Polling pauses in
hidden documents.

WCAG sRGB calculations for final neutral text range from 5.10:1 to 16.52:1
across the four surfaces; amber ranges from 6.43:1 to 9.40:1. The initial
GLM estimate for low text on bg3 was corrected in the design document.

## Release checks

- Web production build: passed; tracked `web/dist/.placeholder` restored
  after build.
- `npm --prefix web test`: 14 passed, zero failures (includes quota,
  transport, partial buckets, provider attribution and numeric-save coverage).
- `npm --prefix web run lint`: exit 0; React effect/ref-cleanup and
  fast-refresh export warnings remain, no lint errors.
- `go build ./...`, `go vet ./...`, `go test ./...`: passed across all
  twelve Go packages with tests.
- `git diff --check`: passed.
- Final browser acceptance run against disposable port 8199: 13 acceptance
  groups passed, zero browser errors. Collection reads use fixtures;
  authentication, key lifecycle, enrollment and routing saves use the
  isolated engine/config/database, without production provider credentials.
- All nine panel routes captured at 390x844 and 1440x900; overflow, input
  fonts and 44px mobile actions checked. GLM also reviewed six separate
  fixture screenshots against all four design references.
- Browser checks cover provider-filter aggregate invariance, range races,
  loading skeletons, stale quota/retry, empty collections, More focus trap,
  key copy-once and disable/revoke, NumField raw editing, enrollment,
  routing sticky inset/save, settings failed-save retention, reduced motion,
  blocked storage and review regressions.

Local evidence: `/tmp/hangar-m21-verification/m21-results.json` and
`/tmp/hangar-m21-verification/m21-{dashboard,accounts,usage,keys,environments,feed,models,routing,settings}-{390,1440}.png`.

## Deployment gate awaiting clarification

The brief requests `X-Hangar-Upstream` on three verification calls.
The current relay parity contract explicitly requires its absence:
`internal/server/parity_replay_test.go:198`,
`internal/server/models_visibility_test.go:391`, and
`internal/server/faces_test.go:197`.

The proposed verification preserves the current relay contract and proves
each provider using unique model ownership, native response headers and
recorded account usage. The user has been asked whether this satisfies
the gate. No response has arrived yet; production has not been changed.
The existing service remains active and its current health version is `dev`.

After resolution, the remaining ladder is branch integration/rebase,
rebuild and stamp from final `origin/main`, backup binary, zero-traffic idle
gate, restart, health/asset/public-auth checks, three real provider probes
and six screenshots through the real public gateway cookie path.
