# Providers

Each provider owns its login flow, token refresh and wire translation; the
pool only sees accounts. Status below is kept honest — no aspirational
checkmarks.

| Provider | Login | Serving | Status |
|---|---|---|---|
| codex (ChatGPT plan) | device-code flow | `/v1/chat/completions`, `/v1/responses`, `/v1/models` | **live** — dogfooded on the fleet |
| claude (Pro/Max) | OAuth + local callback | `/v1/messages` (native) + openai-face translation | implemented; live testing deferred until a subscription exists |
| grok (CLI subscription) | reuses the Grok CLI login, or device code | `/v1/chat/completions` + merged `/v1/models` | **live**, verified against the CLI proxy |
| opencode-go | static API key (`oc_sk_...`) | `/v1/chat/completions` + merged `/v1/models` | Go subscription gate; explicit Zen ids use the pay-per-token endpoint |

## Codex (ChatGPT plan) — walkthrough

Codex accounts log in with the same device-code flow the codex CLI uses:
hangar gets a code, you approve it in a browser on any device, hangar
stores the tokens.

**From the terminal:**

```
$ hangar login codex
hangar login (codex) — device-code flow

  1. Open this URL in a browser (any device, phone included):

     https://auth.openai.com/codex/device

  2. Enter this code:

     ABCD-EFGH

  3. Approve. Hangar is waiting (Ctrl-C to cancel)...
  · login complete
account registered: codex-<slug> (plan: plus)
  email:     you@example.com
  auth file: data/codex-<slug>.json
  config:    config.yaml
```

**From the panel:** Accounts → Add account → codex. The same flow runs
in-browser: the panel shows the URL + code (live, with countdown) and
polls until approval. No terminal needed.

What happens afterwards, automatically:

- Tokens (access + refresh) are written to `data/<account>.json`; the
  account is appended to `config.yaml`; a running server hot-reloads it.
- A background loop refreshes tokens every minute inside a 5-minute expiry
  margin, so requests never wait on OAuth. A 401/`invalid_grant` from
  upstream puts the account in cooldown and rebinds traffic.
- `POST /v1/responses` speaks the codex CLI dialect (codex CLI and
  opencode's codex-driver point straight at hangar); `/v1/models` answers
  the codex shape when the caller identifies as codex.
- Usage (tokens, latency, TTFT) is recorded per request in the usage store
  and visible on the Usage page / live feed.

Re-login with the same account refreshes the auth file only.

## Claude (Pro/Max) — implemented, live test pending

The claude provider mirrors the claude CLI's OAuth: authorize at
`https://claude.ai/oauth/authorize`, tokens from
`https://platform.claude.com/v1/oauth/token`, local callback on
`http://localhost:54545/callback`.

```
$ hangar login claude
  1. Open this URL in a browser:
     https://claude.ai/oauth/authorize?...
  2. Authorize the account; on a headless box forward the callback port:
       ssh -L 54545:localhost:54545 <this-host>
  3. Hangar is waiting (Ctrl-C to cancel)...
```

Also available from the panel (Accounts → Add account → claude).

Serving, once an account exists:

- `/v1/messages` — native Anthropic face: claude-code-style clients point
  straight at it (anthropic auth spelling, claude dialect errors).
- openai-face translation lets claude accounts serve `/v1/chat/completions`
  clients too.

**Status, honestly:** the flow above is implemented and unit-tested against
the documented endpoints, but it has not been exercised against a live
subscription — live testing was deliberately skipped (2026-10-27) until a
claude subscription exists. Treat it as ready-but-unverified; endpoint
overrides live under `providers.claude` in config.yaml if Anthropic moves
anything.

## Grok (CLI subscription)

The grok provider reuses the login the Grok CLI keeps in
`~/.grok/auth.json` and forwards to the subscription-backed CLI proxy
(`https://cli-chat-proxy.grok.com/v1`). There is no second login: Hangar
reads the same store entry and refreshes it in place under the same key
(`https://auth.x.ai::<client id>`), so the CLI and Hangar stay on one
session.

```
$ hangar login grok
hangar login (grok) — reuse the Grok CLI login or approve a device code
account registered: grok-<slug> (plan: grok)
  email:     you@example.com
  auth file: /root/.grok/auth.json
  config:    config.yaml
```

If the store is missing, the same command runs the device-code flow and
writes the entry the CLI would have written. Accounts are added with the
CLI, the same way opencode-go accounts are; the panel shows the Grok tag
on the accounts it serves.

Serving, once an account exists:

- `/v1/chat/completions` is proxied byte-for-byte to the CLI proxy with
  the account's bearer token. Streaming chat requests get
  `stream_options.include_usage=true` when the client did not set it, so
  the terminal usage chunk feeds Hangar's token counts.
- Every inference call sends `x-grok-client-version: 1.0.77`. The proxy
  answers 426 without it. The value lives at
  `providers.grok.client_version`.
- `/v1/models` merges the proxy catalog with the other providers. The
  live listing is cached for three minutes and falls back to a seed list
  (`grok-4.7`, `grok-4.7-build-fast`, `grok-4.6`, `grok-4.5`).
- Routing: Grok models scope to grok accounts. A model served by both
  grok and opencode-go stays on grok while a grok account exists, and
  codex keeps its own models first. The `/v1/responses` face stays
  codex-only at the routing layer.
- The anthropic `/v1/messages` face has no proxy equivalent and answers a
  clear 400.

The auth file path lives at `providers.grok.auth_file`; empty means
`~/.grok/auth.json`. `providers.grok.base_url`, `auth_url` and `client_id`
exist for tests and for a future endpoint move.

## OpenCode Go and Zen

The opencode-go provider relays opencode's Go gateway
(`https://opencode.ai/zen/v1` by default, OpenAI-compatible) with a static API key:

```
$ hangar login opencode-go [--label N] [--api-key oc_sk_...]
hangar login (opencode-go) — API key
  · paste the opencode-go API key (starts with oc_sk_):   # or OPENCODE_GO_API_KEY, or --api-key
  · checking the key against the opencode-go gateway...
account registered: opencode-go (plan: opencode-go)
  auth file: data/opencode-go.json
  config:    config.yaml
```

Serving, once an account exists and is enabled:

- `/v1/chat/completions` is proxied byte-for-byte with the account's
  bearer key and an `x-opencode-session` header (the client's
  `X-OpenCode-Session` when it sends one, else a fresh UUID per request).
  Replies — SSE included — stream back unchanged; upstream errors relay
  verbatim at the original status.
- `/v1/models` (OpenAI shape) merges every provider's catalog; the
  gateway's listing is fetched live with a 3-minute cache and a seed
  fallback for gateway blips.
- Routing: models the gateway serves but codex does not (e.g. `glm-5.3`)
  scope to opencode-go accounts automatically; models both serve stay on Codex when its row is visible; unknown models stay unscoped. The
  `/v1/responses` face is codex-only, always. A `routing.model_providers`
  map in config.yaml pins any model to a provider and wins over the
  inference.

The Go gateway URL lives under `providers.opencode-go.base_url`.
`providers.opencode-go.zen_base_url` defaults to `https://opencode.ai/inference/openai/v1`
when `zen_models` is non-empty;
only exact ids in `providers.opencode-go.zen_models` route there. They are
included in `/v1/models` and use pay-per-token billing. Go-plan ids retain
the subscription gate and use the Go base URL.

The account is a plain key file (`data/opencode-go-<label>.json`), so
`Refresh` is a no-op and there is no token source — the gateway has no
per-account usage endpoints.

## Adding a provider

The pattern providers follow: implement `provider.Provider` —
`Login` (flow + auth file), `Refresh` (token lifetime), `Models`,
`Execute` (translate wire dialect in/out) — then register it in
`cmd/hangar/serve.go`'s provider map; the pool, panel and usage store pick
it up generically.

One standing constraint: other proxy implementations (e.g.
router-for-me/CLIProxyAPI) are protocol reference only — never imported,
never forked. Wire shapes are re-implemented from scratch; that is what
keeps hangar clean-room. API-key account mode (console keys without a
subscription) is on the roadmap.
