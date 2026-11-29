# Providers

Each provider owns its login flow, token refresh and wire translation; the
pool only sees accounts. Status below is kept honest — no aspirational
checkmarks. The [provider parity audit](../internal/server/PARITY.md) records
native captures, fixed gaps, evidence commands, and unverified conditions.

| Provider | Login | Serving | Status |
|---|---|---|---|
| codex (ChatGPT plan) | device-code flow | `/v1/chat/completions`, `/v1/responses`, `/v1/models` | **live** — dogfooded on the fleet |
| claude (Pro/Max) | OAuth + local callback | `/v1/messages` (native) + openai-face translation | implemented; live testing deferred until a subscription exists |
| grok (CLI subscription) | reuses the Grok CLI login, or device code | native Chat, Responses, Messages, and models | **live**, verified against the CLI proxy |
| opencode-go | static API key (`oc_sk_...`) | native Chat, Responses, Messages, and models | Go subscription gate; explicit Zen ids use the pay-per-token endpoint |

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
  opencode's codex-driver point straight at hangar). Requests and native
  Responses SSE pass through unchanged, including vendor validation errors.
  `/v1/models` and `/models` return the complete native Codex envelope for
  Codex-only keys or explicit Codex negotiation.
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
- Model routes retain native entries, envelope, pagination query, and headers;
  native failures are returned without substituting a static catalog.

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

- `/v1/chat/completions`, `/v1/responses`, and `/v1/messages` use the
  proxy's native endpoints. Bodies, SSE framing, usage chunks, errors, and
  end-to-end vendor headers pass through. Hangar does not inject
  `stream_options.include_usage`; callers control that option.
- Calls default to `x-grok-client-version: 1.0.77` unless the caller sends
  its own version. The proxy answers 426 without it. The default lives at
  `providers.grok.client_version`.
- `/v1/models` and `/models` return the complete native envelope for
  Grok-only keys. Multi-provider keys merge native entries without sorting
  or re-encoding them. Routing caches successful native catalogs for three
  minutes; a cold failure does not invent a seed list.
- Grok owns its native models ahead of OpenCode Go; visible Codex rows
  take precedence. `routing.model_providers` pins both the catalog owner
  and execution, including Messages. Consumer account scope always applies.
- The management hub exposes the native
  `https://cli-chat-proxy.grok.com/v1/billing?format=credits` response with
  the selected account's token and version.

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

- `/v1/chat/completions`, `/v1/responses`, and `/v1/messages` relay native
  request and response bytes, including SSE, validation errors, and vendor
  headers. The account key supplies Bearer auth, plus `x-api-key` for
  Messages. `x-opencode-session` uses the caller's value or a fresh UUID.
- Model routes retain native metadata and order. A single-provider key
  gets the native envelope; multi-provider keys compose raw native entries.
  Routing retains successful snapshots for three minutes and through
  transient refresh failures. A cold failure returns an error.
- Models owned by Codex or Grok stay on those providers while their rows
  are visible. Other Go models use OpenCode Go. Scoped keys admit only
  their providers' catalogs. `routing.model_providers` pins both execution
  and colliding catalog entries.

The Go gateway URL lives under `providers.opencode-go.base_url`. The
configured base audited on 2026-11-11 was `https://opencode.ai/zen/go/v1`;
the code's legacy default is `https://opencode.ai/zen/v1`. Alternate base
URLs were not live verified in this audit.

`providers.opencode-go.zen_base_url` defaults to
`https://opencode.ai/inference/openai/v1` when `zen_models` is non-empty.
Configured Zen IDs are selected from the actual Zen catalog, retaining
metadata and order. Only IDs absent from Go use Zen's pay-per-token base;
Go-listed IDs retain the subscription gate. Missing native IDs are not
invented.

The account is a plain key file (`data/opencode-go-<label>.json`), so
`Refresh` is a no-op. `TokenSource` supplies that key to the management
hub's allowlisted `GET https://opencode.ai/zen/go/v1/usage`, which reports
native rolling, weekly, and monthly quota windows. Management listings and
calls honor the consumer key's account scope. Zen balance remains
unverified.

### Per-box relay whitelist

An opencode config reaches hangar through a `opencode-go-relay` provider whose
`models` map is the relay whitelist. A model hidden in the panel stays in that
map as a dead entry that answers 404 `model is hidden`, so keep it in step
with `scripts/ocgo-variants-sync.py` (stdlib Python; edits the JSONC text in
place, every other byte untouched, backup written beside the file):

- `--add-missing` adds panel-visible models the relay is missing.
- `--prune-hidden` deletes the entries hangar hides: hidden rows of the admin
  models response (`--panel-json` / `--panel-url`) plus `models.hidden`
  entries from `--hangar-config`, qualified `opencode-go/<id>` or bare
  `<id>`. Off by default; without it the stale ids are listed in one warning.
- `--dry-run` reports, naming the ids it would remove, and writes nothing.

Derive the whitelist from what hangar exposes right now, never from a stale
snapshot. `python3 -m unittest discover -s scripts -p 'test_*.py'` runs the
script's tests.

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
