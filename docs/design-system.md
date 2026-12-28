# Hangar panel design

The first screen should answer the question that brought someone there. Keep details within reach of the value or action they explain.

## What stays visible

| View | First read | On demand |
|---|---|---|
| Usage | Five totals and the traffic chart | Definitions, trends, alternate groupings and one ranking at a time |
| Insights | Findings and the most urgent plan limits | Additional limits, history, evidence and sample counts |
| Settings | One selected section, names, state and primary actions | Account details, model filters, restart commands and confirmations |
| Live | Search, filter, pause, request outcomes and timings | Filter choices, failure details and request IDs |

Use sentence case and short labels. Avoid duplicating a heading in its caption or repeating provider and plan names already in the account label. When an action fails, preserve the draft and place the recovery action beside the error. Keep urgent limits, failed reads and unsaved changes visible.

## Shared patterns

- Use [shared tokens](../web/src/index.css) for type, color, spacing and motion. Funnel Sans handles labels and figures. Spline Sans Mono is for code, commands and identifiers. Both are served locally.
- Keep navigation, panels and controls neutral. Use the [provider palette](../web/src/lib/palette.ts) for series marks and the status colors for health and errors. Pair important colors with words.
- Align content with the top bar. Group related rows in one panel with dividers. Leave more space between sections than between a heading and its contents.
- Keep the selected range near the view name. Usage and Insights have independent ranges. Preserve the last successful reading during refresh and identify stale data.
- Show a measured zero as zero. Use a gap or “No data” for missing measurements. Charts need readable axes, a wrapping legend, keyboard access and a table with the same values.
- Reuse the [shared controls](../web/src/components/ui.tsx). Menus need a selected state and arrow-key support. Sheets contain focus and return it to the opener. Back and Escape respect pending saves and discard confirmations.
- At narrow widths the current view name opens the navigation menu. Let controls wrap, stack columns and allow long identifiers to break. On touchscreens give controls at least 44 × 44 CSS pixels. Respect reduced motion.

## Verification

Run the [panel checks](../web/README.md#checks). For a focused pass, build the panel and run the following command from the repository root.

```sh
python3 web/scripts/design-audit.py --shots --sizes 320x640,390x844,768x1024,1440x960 --out .work/design-audit
```

Check the screenshots as well as the report. The audit flags overflow, clipped text, small touch targets, low contrast and browser errors. Exercise open menus, long names, failures and unsaved edits in the interaction suites.
