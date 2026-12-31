# Providers

For operators connecting AI accounts to Hangar: how to sign in to each provider, what upstream restrictions apply, and what API-key alternative exists.

Each provider owns its login flow, token refresh and wire translation; the pool only sees accounts. Status below is kept honest, with no aspirational checkmarks. The native captures behind these verdicts are described in `internal/server/testdata/parity/README.md`.

## Defaults and terms

Built-in provider IDs are `codex`, `claude`, `grok`, `opencode-go` and `zai`.

- Since v1.2.0, `codex` and `claude` are **on by default**. Set `providers.<id>.enabled: false` and restart to turn either off.
- `grok`, `opencode-go` and `zai` stay **off by default** until you set `providers.<id>.enabled: true` and restart.
- Configured `custom_providers` entries are available once defined and restarted.

Turning a provider off disables its registry entry, model discovery, quota polling, token refresh and all relay routes. Hiding models in the panel alone does not stop upstream work. When two visible providers advertise the same bare model ID, ownership precedence is `codex`, `claude`, `grok`, `opencode-go`, then other providers unless pinned with a `provider/model` selector.

Enabling a provider or connecting a subscription account is your own decision under that provider's terms. Hangar does not claim that any upstream service authorizes these credential flows, and "personal use" is not authorization.

| Provider (`id`) | Default | Upstream restrictions | API-key alternative |
|---|---|---|---|
| Codex (`codex`) | On | Sharing and limit avoidance are prohibited; private Codex backend and CLI identity have unresolved eligibility. | Official OpenAI API key |
| Claude (`claude`) | On | Upstream explicitly restricts subscription OAuth outside its own clients, with observed enforcement; not live-verified. | Official Anthropic Console API key |
| Grok (`grok`) | Off | Uses CLI credentials and proxy transport, with sharing restrictions and possible suspension. | Documented xAI API with a metered key |
| OpenCode Go (`opencode-go`) | Off | Hosted-service terms cover own internal use and prohibit sharing or circumvention (Zen included). | Direct model-provider API key |
| Z.ai (`zai`) | Off | Coding plan restricts use to supported tools; Hangar is outside that list. | Official Z.ai metered API (`https://api.z.ai/api/paas/v4`) as a Custom provider |

## Codex (`codex`)

Connect in the panel under **Settings -> Accounts -> Add account -> Codex**. Hangar starts the same device-code flow the Codex CLI uses and polls until you approve it in a browser on any device.

Terminal alternative:

```sh
sudo -u hangar -H hangar login --config /var/lib/hangar/config.yaml codex
```

To refresh a stale sign-in without losing the account's ID, key scopes or usage history, use **Re-authenticate** on the account row in the panel or re-run `hangar login`.

Tokens live in `data/<account>.json` and refresh in the background before expiry. Codex serves `/v1/responses` natively (passing SSE and vendor errors through) and returns native entries on `/v1/models` (`/models`).

**Restrictions and alternative:** ChatGPT plan terms prohibit sharing and limit avoidance, and eligibility of the private Codex backend and CLI identity is unresolved. Connecting a subscription account is your own decision; official OpenAI API keys are the supported alternative where available.

## Claude (`claude`)

Connect in the panel under **Settings -> Accounts -> Add account -> Claude**, or run `hangar login claude`.

The flow mirrors the Claude CLI OAuth against `https://claude.ai/oauth/authorize` with a local callback on `http://localhost:54545/callback`. On a remote host, forward that port over SSH before starting login:

```sh
ssh -N -L 54545:localhost:54545 <user>@<server>
```

Claude serves `/v1/messages` natively and translates requests from `/v1/chat/completions`. Model routes return native entries without falling back to a static list. Endpoint overrides live under `providers.claude` in `config.yaml`.

**Status, restrictions and alternative:** the flow is implemented and contract-tested against documented endpoints, but has not been verified against a live subscription. Anthropic explicitly restricts subscription OAuth outside its own clients, with observed enforcement. Using this provider is your own decision under accepted risk; an official Anthropic Console API key is the supported alternative.

## Grok (`grok`)

Enable Grok in `config.yaml` and restart:

```yaml
providers:
  grok:
    enabled: true
```

Connect in the panel under **Settings -> Accounts -> Add account -> Grok**, or run `hangar login grok`. Hangar reuses the Grok CLI auth store at `~/.grok/auth.json` (or runs device-code login if missing) and refreshes tokens in place so the CLI and Hangar stay on one session. Override the path with `providers.grok.auth_file`.

Grok relays `/v1/chat/completions`, `/v1/responses`, `/v1/messages` and `/v1/models` to `https://cli-chat-proxy.grok.com/v1`. Calls send `x-grok-client-version: 1.0.106` by default (`providers.grok.client_version`), which the proxy requires (426 without it).

**Restrictions and alternative:** Grok uses CLI credentials and the CLI proxy, with sharing restrictions and possible suspension. Connecting it is your own decision; the documented xAI API with metered credentials is the safe alternative.

## OpenCode Go and Zen (`opencode-go`)

Enable OpenCode Go with `providers.opencode-go.enabled: true` and restart.

Connect in the panel under **Settings -> Accounts -> Add account -> OpenCode Go** by pasting your `oc_sk_...` key, or from the terminal:

```sh
hangar login opencode-go [--label N] [--api-key oc_sk_...]
```

The key is stored in `data/opencode-go-<label>.json`. OpenCode Go relays `/v1/chat/completions`, `/v1/responses`, `/v1/messages` and `/v1/models` to `providers.opencode-go.base_url` (default `https://opencode.ai/zen/v1`; alternate base URLs are not live-verified).

To expose pay-per-token Zen models absent from Go, list their exact IDs in `providers.opencode-go.zen_models`. Those IDs route to `providers.opencode-go.zen_base_url` (default `https://opencode.ai/inference/openai/v1`); leaving `zen_models` empty serves no pay-per-token models. Zen balance reporting is unverified.

If an OpenCode client reaches Hangar through an `opencode-go-relay` block, keep its static model whitelist aligned with `scripts/ocgo-variants-sync.py` (`--add-missing`, `--prune-hidden`, `--dry-run`) so models hidden in Hangar do not remain as dead entries.

**Restrictions and alternative:** hosted-service terms cover own internal use and prohibit sharing or circumvention, including pay-as-you-go Zen; third-party access needs express written approval. Connecting it is your own decision; a direct model-provider API key is the safe alternative.

## Z.ai coding plan (`zai`)

Enable Z.ai with `providers.zai.enabled: true` and restart.

Connect in the panel under **Settings -> Accounts -> Add account -> Z.ai**, or from the terminal:

```sh
hangar login zai [--label N] [--api-key <plan-key>]
```

The key is validated against `providers.zai.base_url` (default `https://api.z.ai/api/coding/paas/v4`) and stored under `data/`.

**Restrictions and alternative:** the coding plan restricts use to supported tools, and Hangar is outside that list. Connecting a plan key is your own decision. For the official metered API, use a separate Console key and add it as a Custom provider instead (Hangar never silently switches a plan credential to metered billing):

```yaml
custom_providers:
  zai-metered:
    label: Z.ai metered
    base_url: https://api.z.ai/api/paas/v4
    auth: bearer
    quota: none
```

## Custom providers

Add any OpenAI-compatible gateway in **Settings -> Accounts -> Add account -> Custom provider…**, or under `custom_providers` in `config.yaml`; the panel's form writes the same entry.

Supported options:

- `auth: bearer` or `auth: x-api-key`
- optional `models` allowlist and `context_windows` overrides
- `quota: none` or `quota: openai-headers`
- `allow_private: true` (YAML only) for a trusted private HTTPS endpoint or loopback HTTP
- `responses_compat: native` (YAML only) when the gateway serves the OpenAI Responses API itself: Hangar forwards `/v1/responses` to it byte for byte, so Responses-native agents (Codex CLI, OpenCode's `@ai-sdk/openai` driver) work through the gateway's own policy. An example is OpenHands' `llm-proxy.app.all-hands.dev`, which refuses chat completions and accepts Responses only in the shape its clients send.
- `responses_base_url` (YAML only, with `responses_compat: native`) when the gateway keeps its Responses API under another prefix than chat. Neon AI Gateway serves chat under `/v1` and Responses under `/openai/v1`; set it to that second prefix and leave `base_url` on the chat one.

Adding a custom provider requires a restart; the panel notes when one is needed.

### Migrating Tinygrad

Tinygrad is no longer a built-in provider. Legacy `providers.tinygrad` blocks, account rows and usage history still parse so existing installs keep booting. To keep using it, migrate to an explicit `custom_providers.tinygrad` entry with `responses_compat: chat-passthrough`. Do not route to that gateway unless you have independently confirmed its terms allow the use.
