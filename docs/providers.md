# Providers

Each provider owns its login flow, token refresh and wire translation; the
pool only sees accounts. Status below is kept honest: no aspirational
checkmarks. The [provider parity audit](../internal/server/PARITY.md) records
native captures, fixed gaps, evidence commands, and unverified conditions.

## Release eligibility

Built-in ids are `codex`, `claude`, `grok`, `opencode-go` and `zai`. Every one
is **off by default** in this release: set `providers.<id>.enabled: true` and
restart to make it available. Missing, `null` or `false` means unavailable.
A configured `custom_providers` entry (including the legacy `tinygrad`
identity) is available by definition once its client can be built.

The flag is the operator's decision. It is not a claim that the upstream
service authorizes the credential flow. Read the posture column before
enabling anything.

| Provider / stable id | Verdict at release | Release action and alternative |
|---|---|---|
| Anthropic / `claude` | Explicit upstream restriction on Hangar's current credential flow, with observed enforcement. | Accepted risk: the provider behaviour, registry and credential paths stay, but off by default. Use an official Console API key as the supported alternative. |
| OpenAI / `codex` | Sharing and limit avoidance are prohibited; the private Codex backend and CLI identity have unresolved eligibility. | Off by default; enable only under the operator's own decision. Use official OpenAI API keys for supported API faces where available. |
| xAI / `grok` | CLI credentials and CLI client transport, with sharing restrictions and possible suspension. | Off by default. Future approved CLI use needs Hangar-owned credentials and avoids automatic external token-store writes. Use the documented xAI API with metered credentials as the safe route. |
| Z.ai / `zai` | The coding plan restricts use to supported tools; Hangar is outside that list. | Off by default. A user can configure the official metered API (`https://api.z.ai/api/paas/v4`) as Custom with a fresh Console credential. Never silently switch a plan credential to metered billing. |
| OpenCode / `opencode-go` | Own-internal-use and anti-sharing/anti-circumvention terms apply to hosted inference; pay-as-you-go Zen falls under the hosted-service terms. | Off by default until the operator scope is approved. One eligible operator's own use can be documented; third-party access needs express written approval. A direct model-provider API key is the safe alternative. |
| Tinygrad / `tinygrad` | Operator and service terms could not be established from the public root and two common terms paths. | Removed as a dedicated adapter and picker entry. Parse compatibility, stable identity, existing model references and history remain; migrate to `custom_providers.tinygrad` if the operator intentionally approves it. |

For these changes, eligibility covers the running registry, discovery, quota
traffic, authentication refresh, all HTTP relay faces and WebSocket routing.
Hiding a picker entry alone does not disable upstream work. An approved
consumer integration remains subject to each upstream's operator, client
identity and rate-limit terms. Do not read "personal use" as authorization.

## Codex (ChatGPT plan)

Codex accounts log in with the same device-code flow the codex CLI uses:
Hangar gets a code, you approve it in a browser on any device, Hangar stores
the tokens.

```sh
hangar login codex
```

```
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

On the installed layout, run the same command against the service config:

```sh
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

The panel runs the same flow in-browser (Accounts -> Add account -> Codex)
and polls until approval. No terminal needed.

After login:

- Tokens (access and refresh) are written to `data/<account>.json`; the
  account is appended to `config.yaml`; a running server hot-reloads it.
- A background loop refreshes tokens every minute inside a five-minute
  expiry margin, so requests never wait on OAuth. A 401/`invalid_grant` from
  upstream puts the account in cooldown and rebinds traffic.
- `/v1/responses` speaks the codex CLI dialect. Requests and native Responses
  SSE pass through unchanged, including vendor validation errors. `/v1/models`
  and `/models` return the complete native Codex envelope for Codex-only keys
  or explicit Codex negotiation.
- Usage (tokens, latency, TTFT) is recorded per request in the usage store
  and visible on Usage and Insights.

Re-login with the same account refreshes the auth file only.

## Claude (Pro/Max), implemented and unverified

The provider mirrors the claude CLI OAuth: authorize at
`https://claude.ai/oauth/authorize`, tokens from
`https://platform.claude.com/v1/oauth/token`, local callback on
`http://localhost:54545/callback`.

```sh
hangar login claude
```

```
  1. Open this URL in a browser:
     https://claude.ai/oauth/authorize?...
  2. Authorize the account; on a headless box forward the callback port:
       ssh -L 54545:localhost:54545 <this-host>
  3. Hangar is waiting (Ctrl-C to cancel)...
```

Also available from the panel (Accounts -> Add account -> Claude).

Serving, once an account exists:

- `/v1/messages`: native Anthropic face; claude-code-style clients point
  straight at it (Anthropic auth spelling, claude dialect errors).
- OpenAI-face translation lets Claude accounts serve
  `/v1/chat/completions` clients too.
- Model routes retain native entries, envelope, pagination query and headers;
  native failures are returned without substituting a static catalog.

**Status, honestly:** the flow is implemented and contract-tested against the
documented endpoints, but it has not been exercised against a live
subscription. Treat it as ready-but-unverified. Endpoint overrides live under
`providers.claude` in `config.yaml` if Anthropic moves anything. This release
keeps it off by default under accepted risk; the official Console API key is
the supported alternative.

## Grok (CLI subscription)

The grok provider reuses the login the Grok CLI keeps in
`~/.grok/auth.json` and forwards to the subscription-backed CLI proxy
(`https://cli-chat-proxy.grok.com/v1`). There is no second login: Hangar
reads the same store entry and refreshes it in place under the same key
(`https://auth.x.ai::<client id>`), so the CLI and Hangar stay on one session.

```sh
hangar login grok
```

```
hangar login (grok) — reuse the Grok CLI login or approve a device code
account registered: grok-<slug> (plan: grok)
  email:     you@example.com
  auth file: /home/<user>/.grok/auth.json
  config:    config.yaml
```

If the store is missing, the same command runs the device-code flow and
writes the entry the CLI would have written. `hangar login grok` or the panel
registers the account; the CLI's own store is reused, not copied or removed,
and the panel shows the Grok tag on the accounts it serves.

Serving, once an account exists:

- `/v1/chat/completions`, `/v1/responses` and `/v1/messages` use the proxy's
  native endpoints. Bodies, SSE framing, usage chunks, errors and end-to-end
  vendor headers pass through. Hangar does not inject
  `stream_options.include_usage`; callers control that option.
- Calls default to `x-grok-client-version: 1.0.106` unless the caller sends its
  own version. The proxy answers 426 without it. The default lives at
  `providers.grok.client_version`.
- `/v1/models` and `/models` return the complete native envelope for Grok-only
  keys. Multi-provider keys merge native entries without sorting or
  re-encoding them. Routing caches successful native catalogs for three
  minutes; a cold failure does not invent a seed list.
- Grok owns its native models ahead of OpenCode Go; visible Codex rows take
  precedence. A provider-qualified `models.hidden` or `context_windows` entry
  pins the owner row and execution, including Messages. Consumer account
  scope always applies.
- The management hub exposes the native
  `https://cli-chat-proxy.grok.com/v1/billing?format=credits` response with
  the selected account's token and version.

The auth file path lives at `providers.grok.auth_file`; empty means
`~/.grok/auth.json`. `providers.grok.base_url`, `auth_url`, `client_id` and
`client_version` exist for tests and a future endpoint move.

## OpenCode Go and Zen

The opencode-go provider relays opencode's Go gateway
(`https://opencode.ai/zen/v1` by default, OpenAI-compatible) with a static API
key:

```sh
hangar login opencode-go [--label N] [--api-key oc_sk_...]
```

```
hangar login (opencode-go) — API key
  · paste the opencode-go API key (starts with oc_sk_):   # or OPENCODE_GO_API_KEY, or --api-key
  · checking the key against the opencode-go gateway...
account registered: opencode-go (plan: opencode-go)
  auth file: data/opencode-go.json
  config:    config.yaml
```

Serving, once an account exists and is enabled:

- `/v1/chat/completions`, `/v1/responses` and `/v1/messages` relay native
  request and response bytes, including SSE, validation errors and vendor
  headers. The account key supplies Bearer auth, plus `x-api-key` for
  Messages. `x-opencode-session` uses the caller's value or a fresh UUID.
- Model routes retain native metadata and order. A single-provider key gets
  the native envelope; multi-provider keys compose raw native entries.
  Routing retains successful snapshots for three minutes and through
  transient refresh failures. A cold failure returns an error.
- Models owned by Codex or Grok stay on those providers while their rows are
  visible. Other Go models use OpenCode Go. Scoped keys admit only their
  providers' catalogs. A provider-qualified selector pins both execution and
  colliding catalog entries.

The Go gateway URL lives under `providers.opencode-go.base_url`. The legacy
default in code is `https://opencode.ai/zen/v1`; the current official Go docs
also advertise `/inference/go/v1`. Alternate base URLs are not live-verified
in this audit.

`providers.opencode-go.zen_base_url` defaults to
`https://opencode.ai/inference/openai/v1` when `zen_models` is non-empty.
Configured Zen IDs are selected from the actual Zen catalog, retaining
metadata and order. Only IDs absent from Go use Zen's pay-per-token base;
Go-listed IDs retain the subscription gate. Missing native IDs are not
invented. Zen is opt-in: an empty `zen_models` serves no pay-per-token models.

The account is a plain key file (`data/opencode-go-<label>.json`), so
`Refresh` is a no-op. `TokenSource` supplies that key to the management hub's
allowlisted `GET https://opencode.ai/zen/go/v1/usage`, which reports native
rolling, weekly and monthly quota windows. Management listings and calls
honor the consumer key's account scope. Zen balance remains unverified.

### Per-box relay whitelist

An opencode config reaches Hangar through an `opencode-go-relay` provider
whose `models` map is the relay whitelist. A model hidden in the panel stays
in that map as a dead entry that answers 404 `model is hidden`, so keep it in
step with `scripts/ocgo-variants-sync.py` (stdlib Python; edits the JSONC text
in place, every other byte untouched, backup written beside the file):

- `--add-missing` adds panel-visible models the relay is missing.
- `--prune-hidden` deletes the entries Hangar hides: hidden rows of the admin
  models response (`--panel-json` / `--panel-url`) plus `models.hidden`
  entries from `--hangar-config`, qualified `opencode-go/<id>` or bare
  `<id>`. Off by default; without it the stale ids are listed in one warning.
- `--dry-run` reports, naming the ids it would remove, and writes nothing.

Derive the whitelist from what Hangar exposes right now, never from a stale
snapshot. `python3 -m unittest discover -s scripts -p 'test_*.py'` runs the
script's tests.

## Z.ai coding plan

Z.ai is a static coding-plan key served over an OpenAI-compatible chat API:

```sh
hangar login zai [--label N] [--api-key <plan-key>]
```

The key is checked against the plan gateway and stored under `data/`.
`providers.zai.base_url` defaults to
`https://api.z.ai/api/coding/paas/v4`. Plan login, execution and polling are
off unless the operator enables the provider, because the coding plan
restricts use to supported tools and Hangar is outside that list.

The official metered API is a different credential and a different base URL.
Add it as a Custom provider rather than repointing the plan block:

```yaml
custom_providers:
  zai-metered:
    label: Z.ai metered
    base_url: https://api.z.ai/api/paas/v4
    auth: bearer
    quota: none
```

Hangar never silently switches a configured plan credential to metered
billing.

## Custom providers (including Tinygrad)

**Settings -> Accounts -> Custom provider…** adds any OpenAI-compatible
gateway: the Z.ai metered API, an OpenAI-compatible local server, or a
migrated Tinygrad endpoint. The YAML form is in
[configuration](configuration.md#custom_providers).

What the release supports:

- `auth: bearer` or `auth: x-api-key`;
- an exact `models` allowlist intersected with the gateway catalog, plus
  `context_windows` for catalogs that publish none;
- `quota: none` or `quota: openai-headers`;
- `allow_private: true` (YAML only) for a trusted private HTTPS endpoint or
  loopback HTTP;
- activation via the admin API with `activation: "restart_required"` for a
  newly recorded entry; the panel shows **Restart required** and **No quota
  reported** where applicable.

Tinygrad is no longer a built-in adapter or picker entry. Existing
`providers.tinygrad` data, `tinygrad` account rows, selectors and usage
history keep parsing and stable identity for one release. The legacy
`hangar login tinygrad` command also remains for that migration window; it is
not advertised as a release login path. To keep the
provider active, migrate to an explicit custom entry with the old base URL,
`responses_compat: chat-passthrough`, and the existing account id and auth
file. Without that explicit definition the provider is unavailable; history
and account rows are not deleted. Do not route to the old gateway unless the
operator has independently established that its terms allow the use.

## Adding a provider

The pattern providers follow: implement `provider.Provider` (`Login`,
`Refresh`, `Models`, `Execute`), then register it in the engine's provider
map; the pool, panel and usage store pick it up generically. A new built-in
also needs an eligibility entry and docs before release.

One standing constraint: other proxy implementations (for example
router-for-me/CLIProxyAPI) are protocol reference only. Never import or fork
them. Wire shapes are re-implemented from scratch; that is what keeps Hangar
clean-room.
