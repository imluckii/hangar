# Provider parity audit — 2026-11-11

Baseline: `65b5994`. At capture time (2026-11-11) this audit covered the
accounts then available: **Codex, Grok and OpenCode Go**, plus one opt-in Zen
model. **No Claude account existed.** The audit did not write the production
config or restart the service; it ran against a local build.

Verdicts distinguish **verified** (live native capture plus offline replay),
**contract tested** (constructed upstream, no live account/condition), and
**unverified**. Native fixtures live in `testdata/parity/`; `before.json` records baseline
status/length/hash/header differences and `after.json` records the live
recheck. On the capture date every native-first pair had a matching status
code. The committed fixture set is scrubbed and includes both model and
inference replays. A successful live generation is not expected to have the
same IDs, timestamps, token counts or model routing decisions as the next one.
Exact byte claims below come from replaying the *same recorded response*
through the real provider client, pool, scope gate, and server.

**Additive context windows.** A catalog entry that publishes no context
window (tinygrad today, every opencode-go model) gets `context_length` and
`context_window` appended on every listing path (native passthrough, merged
list, admin projection): the operator's `models.context_windows` pin, else a
window the provider itself named on a `context_length_exceeded` reply
(in-memory, learned on relay, outranks the catalog claim). An entry that
names its own window, and a row nobody taught, stay byte-for-byte. Tests:
`context_window_test.go`, `context_window_internal_test.go`,
`internal/config/models_context_windows_test.go`.

## Evidence commands

Run these from the repository root. `live` always captures the vendor first,
then an isolated in-process Hangar using the account's credentials. Point
`HANGAR_PARITY_CONFIG` at an operator-supplied config; the harness creates a
temporary copy with hiding disabled and never opens the live usage database. Inference probes spend quota;
OAuth credentials may be refreshed through the existing provider machinery.
All output files are scrubbed; no credential headers are recorded.

```sh
live() {
  HANGAR_PARITY_CONFIG=/path/to/config.yaml \
  HANGAR_PARITY_CAPTURE="$PWD/.local/parity/recheck" \
  HANGAR_PARITY_CASE="$1" \
  go test ./internal/server -run '^TestCaptureProviderParity$' -v -count=1
}
# Offline, safe to run without credentials:
go test ./internal/server -run '^TestParity' -v -count=1
go test ./internal/provider/... -count=1
```

Table commands use `live 'provider/case-regex'` and named offline tests above.
The committed fixture envelopes also contain the exact native URL, method,
request body, status, headers, body bytes (as a JSON string), and capture time.
Cookies, credentials, account identifiers, and edge reporting headers are
scrubbed. Fixture transports regenerate Content-Length after scrubbing.

## Codex

Native base: `https://chatgpt.com/backend-api/codex`.

| Surface | Native behavior | Hangar behavior today | Verdict | Evidence command |
|---|---|---|---|---|
| Models, both aliases | `/models?client_version=0.159.0` returned the complete ordered catalog on the capture date in `{models:[...]}`, including instructions, visibility, context/max context, reasoning labels/defaults, service tiers and backend/feature flags. | Before: generic `/v1/models` discarded metadata and sorted IDs; Codex-shaped listing re-encoded/HTML-escaped native bytes. Fixed: single-provider and Codex-negotiated keys receive the complete native envelope, order, query negotiation and headers. `/models` aliases `/v1/models`. | **Verified fixed** | `live '^codex/models'`; `go test ./internal/server -run TestParityNativeModelEnvelopes/codex -count=1` |
| Responses request fields | Invalid temperature, metadata, tier, store=true, stream=false, reasoning, tools/choice, parallel calls, stop, and text format return native 400s. `max_output_tokens=16` is **accepted**. | Before: silently deleted/changed several fields and forced stream/store/parallel defaults. Fixed: request bytes pass through unchanged; no local field whitelist, role/tool rewriting, alias normalization or injected includes. | **Verified fixed** | `live '^codex/(field-|nonstream)'`; `go test ./internal/server -run TestParityNativeReplay/codex -count=1` |
| SSE and tools | Typed `response.*` events, including `response.metadata`, tool argument deltas and terminal usage; native stream has **no `[DONE]`**. Opening model can be empty. | Before: parsed/re-serialized events, filled model, discarded framing and added `[DONE]`. Fixed: native bytes, event order and missing fields survive; no invented error event on native transport failure. Codex can omit Content-Type and that absence survives too. | **Verified fixed** | `live '^codex/(stream|tool-stream)$'`; `go test ./internal/server -run TestParityNativeReplay/codex -count=1` |
| Errors and model scope | Unknown model: 400 with `detail` plus `error.type=invalid_request_error`, `code=model_not_found`, native message. | Before: scoped key returned Hangar's 404/account-scope wording. Fixed: local scope denial uses the observed native status/body and never executes outside scope. Upstream error bytes, empty bodies and headers are retained. | **Verified fixed** for captured errors; live quota exhaustion **unverified** | `live '^codex/unknown-model$'`; `go test ./internal/server -run 'TestParityNativeReplay/codex/unknown|TestEveryFaceRelaysErrorBodyAndHeaders' -count=1` |
| Usage / limits | `/backend-api/wham/usage` and read-only `/backend-api/wham/rate-limit-reset-credits` both 200 with native window/credit numbers. | Management hub retains the upstream status and body string. Recheck: parsed bodies agree; no billing numbers synthesized. Credit **consumption** was not called. | Usage and credit reads **verified**; redemption **unverified** | `live '^codex/usage'`; `go test ./internal/server -run TestParityManagementUsageFixtures/codex -count=1` |
| Headers | Native request IDs, `x-models-etag`, `x-codex-*` window/credit/safety/turn state and active-limit family. | Before: whitelist lost request IDs/model metadata; error path could delete active-limit. Fixed: all end-to-end vendor headers survive, including named premium families; no gateway request ID replaces a vendor ID. Client routing/session/beta headers survive upstream. | HTTP **verified fixed**; WS header relay **contract tested** | `go test ./internal/provider -run TestRelayHeaders -count=1`; `go test ./internal/server -run 'TestParityNativeReplay/codex|TestNativeActiveLimitHints|TestResponsesWebsocket' -count=1` |
| Routing / duplicate accounts | Native reply belongs to the selected account/model. No second live Codex account was available on the capture date. | An explicit selector and visibility choose the matching native catalog owner; two-account fixture round-robin preserves bytes. Existing retry/affinity tests remain green. | **Contract tested**; second live account **unverified** | `go test ./internal/server -run 'TestParityTwoAccountsKeepNativeReply/codex|TestParityCatalogCollisionMatchesRoutingPin|TestVisibilityCollisions' -count=1` |

## Grok

Native base: `https://cli-chat-proxy.grok.com/v1`; CLI version `1.0.77`.

| Surface | Native behavior | Hangar behavior today | Verdict | Evidence command |
|---|---|---|---|---|
| Models and aliases | The native catalog observed on the capture date (grok-4.7, grok-4.7-build-fast, grok-4.6, grok-4.5), with complete reasoning options, contexts, backend and feature flags. | Before: entries already retained, but envelope was re-serialized and headers dropped. Fixed: native envelope bytes and headers on single-provider keys; merged lists retain raw entries and upstream order. No seed catalog is manufactured. | **Verified fixed** | `live '^grok/models'`; `go test ./internal/server -run TestParityNativeModelEnvelopes/grok -count=1` |
| Chat / Responses / Messages | All three native endpoints serve 200s. Validation uses native 400 JSON or 422 plain text with exact JSON byte offsets. Metadata string is accepted. | Before: Messages refused locally; streaming chat injected usage options and changed request serialization/validation offsets. Fixed: all three native request bodies pass through unchanged; existing client usage preference is respected. | **Verified fixed** | `live '^grok/(field-|responses|messages|nonstream)'`; `go test ./internal/server -run TestParityNativeReplay/grok -count=1` |
| SSE / tools / usage chunks | Native chat includes its own chunks and `[DONE]`; Responses and Messages retain their own event dialects and tool deltas. | Every recorded text/tool stream replays byte-for-byte. Request-side include_usage is no longer injected, so vendor usage-chunk behavior follows the caller's request. | **Verified fixed** | `live '^grok/(stream|tool-stream|responses|messages)$'`; `go test ./internal/server -run TestParityNativeReplay/grok -count=1` |
| Errors / scope | Unknown model on all faces: 404 `{code:"not-found",error:"...your team..."}`. Invalid field types can produce 422 text, not OpenAI JSON. | Before: local OpenAI-shaped scope errors and locally refused Messages. Fixed: native schemas, statuses, messages and text survive. Chat/Responses scope denial uses the account's own team ID and makes no inference call outside scope. | **Verified fixed**; live 429 **unverified** | `live '^grok/unknown-'`; `go test ./internal/server -run 'TestParityNativeReplay/grok|TestGrokKeyRefusesModelsOutsideAccountCatalog' -count=1` |
| Billing / limits | `/billing?format=credits` reports the weekly period and credit/product usage percentages. | Existing management relay agrees with live billing JSON. Provider version is supplied; account scope is enforced. | **Verified** | `live '^grok/usage$'`; `go test ./internal/server -run 'TestParityManagementUsageFixtures/grok|TestParityManagementHonorsAccountScope' -count=1` |
| Headers | Request ID, token/request rate limits, watermark and data-retention state. | Before: only rate-limit prefixes survived. Fixed: watermark, IDs, retention/retry and future end-to-end fields survive on success/error. Explicit client version and protocol headers are preserved. | **Verified fixed** | `go test ./internal/server -run TestParityNativeReplay/grok -count=1`; `go test ./internal/provider -run TestRelayHeaders -count=1` |
| Routing / collisions | Same model can also exist in OpenCode Go; each provider has different native metadata. Only one live Grok account was available on the capture date. | Native Grok wins default collisions; explicit selectors now choose matching catalog bytes and executor on all three inference faces. Messages selects a native model owner inside the key scope. | **Verified catalog overlap**, routing and second account **contract tested** | `go test ./internal/server -run 'TestParityCatalogCollisionMatchesRoutingPin|TestParityTwoAccountsKeepNativeReply/grok|TestGrokKeyRefuses' -count=1` |

## OpenCode Go and Zen (opt-in)

Go base used by the audit: `https://opencode.ai/zen/go/v1`; Zen base:
`https://opencode.ai/inference/openai/v1`. The current official Go docs also
advertise `/inference/go/v1/models` and protocol-specific inference URLs.

| Surface | Native behavior | Hangar behavior today | Verdict | Evidence command |
|---|---|---|---|---|
| Go models / aliases | The full native catalog in vendor order, with names, descriptions, ownership, capabilities, modalities, limits, costs, API metadata and future fields. | Before: replaced entries with id/object/hangar owner and sorted them; cold failures invented seeded models. Fixed: full native envelope/entries/order; routing cache retains only successful native snapshots; cold failure is an error. | **Verified fixed** for the audit base; alternate canonical base **unverified** | `live '^opencode-go/models'`; `go test ./internal/server -run TestParityNativeModelEnvelopes/opencode-go -count=1`; `go test ./internal/provider/opencodego -run TestModels -count=1` |
| Zen catalog / routing | The native Zen catalog observed on the capture date was broader than the one opted-in Zen ID exercised by the audit. | Before: synthesized the opted-in Zen entry with no metadata; those IDs also always rode Zen even when Go listed them. Fixed: select actual Zen entries in native order and append only IDs selected through `zen_models`; Go wins duplicates. Nothing is invented if Zen does not list an ID. | **Verified fixed**, explicit catalog composition | `live '^opencode-go/zen-'`; `go test ./internal/server -run 'TestParityNativeModelEnvelopes/opencode-go|TestParityNativeReplay/opencode-go/zen' -count=1`; `go test ./internal/provider/opencodego -run TestZenModels -count=1` |
| Chat / Responses / Messages fields | All three endpoints work. Messages requires `x-api-key`; Bearer alone gave 401. Invalid temperature, max tokens, tools/choice, parallel calls, stop, metadata, reasoning and response format return native 400s; service_tier="invalid" is accepted by the gateway. | Before: only Chat allowed; Responses scope rejected, Messages refused. Fixed: all native bodies pass unchanged to the selected gateway; Messages uses the account key's native header. No local support list silently removes fields. | **Verified fixed** | `live '^opencode-go/(field-|responses|messages|nonstream)'`; `go test ./internal/server -run TestParityNativeReplay/opencode-go -count=1` |
| SSE / tools / usage | Chat `[DONE]`, Responses events, Anthropic Messages events and tool/usage payloads are generated by the gateway. Native backend selection can vary between live requests. | Original Chat byte relay retained; newly supported faces use the same raw relay. Recorded text/tool streams, allowance/usage fields and native error bodies survive. | **Verified** | `live '^opencode-go/(stream|tool-stream|responses|messages|zen-stream)$'`; `go test ./internal/server -run TestParityNativeReplay/opencode-go -count=1` |
| Errors / scope | Unknown Chat/Responses model: 400 OpenAI server_error; Messages: 400 Anthropic api_error. Gateway errors may include underlying vendor validation text. | Before: local 404 scope error or plain unsupported-face text. Fixed: observed Chat/Responses scope refusal status/body; Messages and upstream errors pass through in their native dialect. One live response_format error differed between generations because the gateway chose different upstream validation text; same-generation replay passes exactly. | **Verified fixed**; live quota exhaustion **unverified** | `live '^opencode-go/unknown-'`; `go test ./internal/server -run TestParityNativeReplay/opencode-go -count=1` |
| Usage / limits | `GET https://opencode.ai/zen/go/v1/usage`: 200 rolling/weekly/monthly percentages and resetsAt timestamps. | Before: endpoint not allowlisted, no TokenSource, account absent from hub. Fixed: exact allowlisted endpoint, static key supplied as Bearer, account appears in scoped auth-files, raw vendor numbers relayed. Recheck agrees after unwrapping management body. No authenticated Zen balance endpoint was established. | Go usage **verified fixed**; Zen balance **unverified** | `live '^opencode-go/usage$'`; `go test ./internal/server -run 'TestParityManagementUsageFixtures/opencode-go|TestParityManagementHonorsAccountScope' -count=1` |
| Headers | x-opencode-log-id, x-zen-model, response type/cache state and any upstream limit/request metadata. | Before: non-rate-limit fields dropped. Fixed: all end-to-end headers and client session/protocol headers survive; gateway credentials never travel upstream. | **Verified fixed** | `go test ./internal/server -run TestParityNativeReplay/opencode-go -count=1`; `go test ./internal/provider -run TestRequestRelay -count=1` |
| Routing / duplicate accounts | Go and Codex/Grok overlap; only one live OpenCode account was available on the capture date. | Catalog collision precedence, hidden rows, explicit selectors and Go-vs-Zen selection agree with execution; two-account fixture selection preserves native responses. | **Contract tested**; second live account **unverified** | `go test ./internal/server -run 'TestParityCatalogCollisionMatchesRoutingPin|TestParityTwoAccountsKeepNativeReply/opencode-go|TestVisibilityCollisions' -count=1` |

## Claude

No live Claude account or Claude credential file was available on the capture date. No live
Anthropic subscription response is claimed or fabricated.

| Surface | Native behavior | Hangar behavior today | Verdict | Evidence command |
|---|---|---|---|---|
| Models / pagination / metadata | Live account unavailable. | Audit proved loss directly in code: native entries reduced to ID/type; failure substituted static models. Fixed: retain native entries/envelope and query, remove static fallback; keep display/future fields in contract tests. Native x-api-key spelling accepted on model routes; explicit versions and successful status codes are retained. | **Unverified live; contract tested** | `go test ./internal/provider/claude -run TestModels -count=1`; inspect the account list with the capture harness |
| Native Messages fields | Live account unavailable. | Native body already passed through. Shared header fix retains caller's Anthropic version, beta and protocol metadata with account OAuth identity. | **Unverified live; contract tested** | `go test ./internal/provider/claude -run TestExecuteMessagesFace -count=1` |
| SSE / tools / keepalives | Live account unavailable. | Native stream stays opaque; shared response relay preserves headers and avoids invented events on native interruptions. Constructed Anthropic stream tests remain green. | **Unverified live; contract tested** | `go test ./internal/server -run 'TestMessagesFaceNativePassthrough|TestMessagesFailoverAndUsage' -count=1` |
| Errors / quota / scope | Live account unavailable. | Actual upstream bodies/statuses/headers pass through, including empty bodies; local gateway policy errors remain dialect-shaped. No native Claude scope template guessed. | **Unverified live; contract tested** | `go test ./internal/server -run TestEveryFaceRelaysErrorBodyAndHeaders -count=1`; `go test ./internal/provider/claude -run TestExecuteUpstreamError -count=1` |
| Usage / limits | `/api/oauth/usage` configured in existing management allowlist; no usable account. | Existing token relay remains; now bound to Claude accounts and caller scope. No live numbers asserted. | **Unverified live; contract tested** | `go test ./internal/server -run 'TestMgmtCallAllowedWhitelist|TestParityManagementHonorsAccountScope' -count=1` |
| Headers | Live account unavailable. | All native end-to-end response headers retained; version no longer overwritten; constructed requests/streams tested. | **Unverified live; contract tested** | `go test ./internal/provider/... -count=1` |
| Routing / duplicate accounts | No live account. | Native owner is preferred for Messages; account scopes, hidden models and existing translation fallback remain covered. | **Unverified live; contract tested** | `go test ./internal/server -run 'TestMessages|TestVisibilityCollisions' -count=1` |

## Deliberate gateway boundaries and remaining uncertainty

- Multi-provider keys need a composed catalog; no vendor serves the union.
  Native entries are copied without re-encoding or sorting. Provider collision
  precedence is Codex, Claude, Grok, Go unless an explicit selector names a
  visible owner. Codex negotiation selects a Codex envelope; a key confined to
  one provider gets that provider's native envelope. Codex entries retain
  `slug`; the gateway no longer invents `id`/`owned_by` for native entries.
- Hidden rows and Zen additions are explicit operator policies. Filtering keeps surviving native bytes and order and removes a
  now-invalid upstream ETag. Zen catalog additions also invalidate that ETag. The audit did not alter production hiding.
- Local account-scope denials cannot have an upstream request ID or edge
  headers because no unauthorized inference call is made. Captured native
  error **status/body/schema** are used for Codex/Grok/Go Chat/Responses
  on single-provider scopes; mixed-provider gateway policy errors have no
  unique native target. Native upstream failures retain their actual headers.
- Codex Chat/Messages and Claude Chat are compatibility translations, not
  vendor-native endpoints. Native fidelity claims apply to the provider's
  actual wire paths. Legacy compatibility defaults/field mappings are not
  advertised as indistinguishable native contracts.
- Hangar still owns consumer-key authentication, local RPM limits, routing,
  failover/affinity, visibility, HTTP transport framing and body-size limits.
  Hop headers and gateway credentials cannot cross the relay. Network failure
  without a vendor response has no native error bytes to relay.
- Live quota exhaustion, a second real account per provider, the Codex
  websocket handshake, credit redemption, alternate OpenCode base aliases,
  and Claude subscriptions remain unverified. Scripted Go tests cover retry,
  duplicate-account routing with distinct account credentials, opaque streams,
  empty error bodies, successful non-200 responses, and headers.

References actually read during the audit:
[OpenAI Responses streaming events](https://developers.openai.com/api/reference/resources/responses/streaming-events),
[OpenCode Go endpoints](https://opencode.ai/docs/console/go/), and
[OpenCode Go usage endpoint discussion](https://github.com/anomalyco/opencode/issues/43983).
The live account response takes precedence over general API documentation;
notably, the subscription Codex backend now accepts max_output_tokens.

## Listing and routing resilience (2026-12-26)

Deliberate, documented departures from verbatim relay, all additive:

- A native `/models` read (codex dialect and single-provider scoped keys) that fails while a last-good catalog exists answers 200 from that catalog with `Warning: 199 hangar "model catalog stale; serving last good"`, `Cache-Control: no-store` and no entity tag. A cold failure (nothing to serve) is still relayed verbatim. Every fresh listing is persisted to `<data_dir>/catalogs/<provider>.json` and loaded at boot as stale, so a restart never starts without a catalog.
- The request's `model` is read with the config selector grammar: `provider/id` routes to that provider and is forwarded as the bare id; an id that no fresh catalog claims answers 404 `model_not_served` locally instead of falling into the model-blind pool (a catalog that could not answer keeps the fallback). The websocket responses relay applies the same rule to `response.create` frames and closes 1008 for a non-codex qualifier (the handshake pins codex).
- Chat ownership is one ordered list (`chatOwnershipPrecedence`): codex, claude, grok, zai, custom providers sorted by id, opencode-go. The listing merge, routing and scoped-key admission read the same order, so listing owner == executed provider for every colliding id.

## Verification

All required checks passed on the completed change:

```text
go build ./...                         PASS
go vet ./...                           PASS
go test ./...                          PASS
go build -o bin/hangar ./cmd/hangar     PASS
```

The build artifact is the worktree's ignored `bin/hangar`. Fixture header and
live-credential/account-identity scans passed. The service was running before this audit and
was not restarted by it. The audit did not write the operator config; runtime writeback can change its
hash independently, so an unchanged config hash is not claimed. The running
service was not restarted. No PR or merge was created.

At the capture date the payload differences outside successful generations in
`after.json` were explicit: OpenCode model aliases and the Zen catalog
comparison reflected the opted-in Go-plus-Zen composition, and the
response_format validation text varied between upstream generations. Same-response replay is exact. Reproduce the
additional routing/header contracts with:

```sh
go test ./internal/server -run 'TestParityNativeModelNegotiation|TestParityNativeReplyHeadContract|TestParityGoModelReplyHeadContract|TestParityCatalogCollisionMatchesRoutingPin|TestParityTwoAccountsKeepNativeReply' -count=1
go test ./internal/provider/claude -run 'TestModelsNativeEnvelopeQueryAndHeaders|TestExecuteMessagesRetainsNativeStatusAndAbsentContentType' -count=1
```
