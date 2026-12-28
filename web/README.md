# Hangar panel

Hangar serves a React panel from its Go binary. From the repository root, `make build` installs the locked dependencies, builds the panel, then embeds `web/dist`. A Go build alone uses whatever is already in that directory.

## Local development

Use Node 22.13+ and a development engine with its own config and data directory. Vite forwards `/api`, `/v1` and `/health` to `http://127.0.0.1:8099` in dev and preview. Set `HANGAR_DEV_ENGINE` to select another engine. For trusted gateway development, Vite can supply `HANGAR_TRUST` to the API proxy. Keep that value out of the bundle and source tree.

```sh
npm --prefix web ci
npm --prefix web run dev
```

Open the address printed by Vite. The routes are `#/`, `#/insights`, `#/settings` and `#/live`. Older bookmarks under `#/usage`, `#/ops` and `#/tower` still work.

## Checks

Run from the repository root. The build type-checks the panel and writes the assets used by the browser suites. Finish it before starting browser tests or compiling Go.

```sh
npm --prefix web run lint
npm --prefix web test
npm --prefix web run build
```

Node runs the TypeScript tests with type stripping. Use explicit `.ts` extensions for imports in those modules.

Install Python Playwright and its Chromium build once in your test environment. Set `HANGAR_TEST_CHROME` to use an existing compatible Chromium executable. The suites serve the built panel on loopback with disposable accounts and scripted API responses. They require no admin password or running engine.

```sh
python3 -m pip install playwright
python3 -m playwright install chromium
for suite in browser_smoke hover_tooltip panel-release-smoke tracking_depth_smoke custom_provider_smoke update_smoke; do
  HANGAR_TEST_OUTPUT=".work/$suite" python3 "web/tests/$suite.py" || exit 1
done
python3 web/scripts/design-audit.py --shots --out .work/design-audit
```

- `browser_smoke` covers sign-in, routing conflicts, keys, enrollment, model visibility and navigation.
- `hover_tooltip` and `panel-release-smoke` cover charts, empty and failed reads, Live, reconnection, touch and keyboard use.
- `tracking_depth_smoke` checks Insights, quota forecasts, time ranges and request cancellation.
- `custom_provider_smoke` and `update_smoke` exercise provider setup, credentials, config editing and update recovery.

See the [panel guide](../docs/operations.md#the-panel) for workflows and the [design system](../docs/design-system.md) for UI conventions.
