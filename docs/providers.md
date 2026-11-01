# Providers

Each provider owns its login flow, token refresh and wire translation; the
pool only sees accounts. Status below is kept honest — no aspirational
checkmarks.

| Provider | Login | Serving | Status |
|---|---|---|---|
| codex (ChatGPT plan) | device-code flow | `/v1/chat/completions`, `/v1/responses`, `/v1/models` | **live** — dogfooded on the fleet |
| claude (Pro/Max) | OAuth + local callback | `/v1/messages` (native) + openai-face translation | implemented; live testing deferred until a subscription exists |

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

## Adding a provider

The pattern both providers follow: implement `provider.Provider` —
`Login` (flow + auth file), `Refresh` (token lifetime), `Models`,
`Execute` (translate wire dialect in/out) — then register it in
`cmd/hangar/serve.go`'s provider map; the pool, panel and usage store pick
it up generically.

One standing constraint: other proxy implementations (e.g.
router-for-me/CLIProxyAPI) are protocol reference only — never imported,
never forked. Wire shapes are re-implemented from scratch; that is what
keeps hangar clean-room. API-key account mode (console keys without a
subscription) is on the roadmap.
