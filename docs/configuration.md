# Configuration reference

`config.yaml` is the single source of truth. The engine loads it on boot,
watches the file and hot-reloads every change (about 150 ms debounce); the
admin panel edits the same file through the same writer. An invalid edit is
rejected and the last good snapshot keeps serving. The panel surfaces the
error instead of writing.

Facts that apply to every key below:

- **Strict parsing**: unknown keys fail validation (typo protection: the file
  is the truth, so it must be exact).
- **Defaults** are applied to every empty field; a minimal config can be just
  `server.bind`.
- **Writes are atomic** (temp file + rename, mode `0600`), so the watcher
  never sees a half-written file. The previous file is kept beside it as
  `config.yaml.bak`; the panel's raw editor shows the YAML with the gateway
  secret and credential hashes masked.
- **Secrets**: provider tokens live in auth files under `data_dir`, never in
  `config.yaml`. Consumer keys are stored as SHA-256 hashes; the raw key is
  shown exactly once when minted.
- **Restart-only fields**: `server.bind`, `data_dir`, `usage.retention` and
  the whole `providers` block (endpoint overrides, eligibility flags and
  custom provider definitions) are read at boot. Everything else hot-reloads,
  including `log_level` (applied live through the running logger), the admin
  password, gateway secret, consumer keys and `updates`. The panel and the
  reload audit report which fields need a restart.

## Top level

| Key | Type | Default | Meaning |
|---|---|---|---|
| `server` | object | — | HTTP listener settings |
| `admin` | object | — | single-admin credentials |
| `data_dir` | string | `data` | directory for auth files, `usage.db` and backups |
| `log_level` | string | `info` | `debug` \| `info` \| `warn` \| `error` (stderr, slog text; applies live on reload) |
| `accounts` | list | `[]` | logged-in provider accounts (managed by `hangar login` / panel) |
| `routing` | object | — | how the pool picks an account per request |
| `api_keys` | list | `[]` | consumer keys for the `/v1` faces (empty = open, lab mode) |
| `usage` | object | — | usage event store settings |
| `providers` | object | — | built-in provider endpoints and release eligibility |
| `custom_providers` | map | `{}` | operator-defined OpenAI-compatible gateways |
| `models` | object | *(unset)* | model visibility and context windows (unset = everything visible) |
| `updates` | object | *(unset)* | the panel's release check (unset = on, `imluckii/hangar`) |
| `t3` | object | — | optional T3 Code / OpenCode catalog mirrors |

## `server`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `server.bind` | string | `127.0.0.1:8080` | listen address. `127.0.0.1:8080` = loopback only; `:8080` = every interface (**deliberate** opt-in to LAN exposure, ignored while no admin password exists, see [security](security.md)); `10.0.0.4:8080` = one interface |
| `server.base_url` | string | *(empty)* | public URL the panel is reached at (display and links only) |

`--bind` on `hangar serve` overrides `server.bind` for that single run and is
never written back to the file.

## `admin`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `admin.password_hash` | string | *(empty)* | bcrypt hash of the admin password. Empty means first-run state: loopback-locked, panel open to localhost for bootstrap. Set via the serve wizard, the panel, or `POST /api/admin/password` |
| `admin.auth_mode` | string | `password` | `password` = the panel's own login mints sessions. `gateway` = login is disabled; the auth gateway in front of the panel authenticates humans and injects `X-Hangar-Trust` |
| `admin.gateway_secret` | string | *(empty)* | shared secret the gateway must send in `X-Hangar-Trust`; required (at least 16 characters) while `auth_mode` is `gateway`, cleared automatically when switching back to `password` |

In gateway mode the proxy must strip any client-supplied `X-Hangar-Trust`,
overwrite the forwarded scheme, and inject the header only after successful
authentication for the correct destination. Keep the engine's port
unreachable except from the proxy.

## `accounts[]`

One entry per logged-in account. You normally never hand-write these:
`hangar login <provider>` or the panel's login wizard appends them.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `id` | string | — | unique account id (stable; used by affinity, keys, usage rows) |
| `provider` | string | — | a built-in id (`codex`, `claude`, `grok`, `opencode-go`, `zai`), a configured `custom_providers` id, or the legacy `tinygrad` identity |
| `label` | string | account email | human label shown in the panel and logs |
| `auth_file` | string | — | token file under `data_dir` (never in `config.yaml`) |
| `enabled` | bool | `true` | `false` pauses the account (the panel pause/resume flip writes this) |

An unknown provider name stays boot-readable; startup warns and only that
account is unavailable. A typo does not take the whole config down.

## `routing`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `routing.strategy` | string | `fill-first` | `fill-first` = keep a provider's first account until it degrades (quota or auth error), then the next; `round-robin` = spread load |
| `routing.account_order` | list | `[]` | fill-first order by account id, as arranged in the panel's Fill order sheet; accounts it does not name follow by label, auth file, then id |
| `routing.session_affinity` | bool | `true` | pin a conversation to one account (survives failover rebinding) |
| `routing.affinity_ttl` | duration | `24h` | how long an affinity anchor is remembered (`30m`, `1h30m`, …) |
| `routing.earliest_limit_reset` | bool | `true` | a usage-limit 429 reports when any eligible account is free again, not when the failing account's own window resets |
| `routing.failover.max_attempts` | int | `2` | total attempts per client request (at least 1) |
| `routing.failover.cooldown` | duration | `5m` | how long an account sits out after a quota/auth error (429/401) |
| `routing.failover.transient_statuses` | list | `[408, 500, 502, 503, 504]` | upstream statuses that fail over per request without cooldown (plus empty 200 streams) |
| `routing.failover.hold_throttle.enabled` | bool | `false` | wait and retry a rate-limited account instead of relaying its 429 immediately |
| `routing.failover.hold_throttle.max_wait` | duration | `0` | longest hold before relaying the 429; capped at `10m` |

Affinity keys, in priority order: explicit `X-Session-Id` / `Session-Id` /
`X-Hangar-Session` / `Conversation-Id` headers, then body `prompt_cache_key` /
`session_id` / `metadata.user_id`, then a derived identity (model + first user
message hash) so cache-less clients still stick to one account per
conversation.

## `api_keys[]`

Consumer keys for the `/v1` faces, minted via the panel or
`POST /api/admin/keys` (raw key returned once).

| Key | Type | Default | Meaning |
|---|---|---|---|
| `name` | string | — | unique label (usage attribution) |
| `key_hash` | string | — | SHA-256 hex of the raw key (validated: 64 lowercase hex, unique) |
| `accounts` | list | `[]` | account ids the key may use; empty = all |
| `disabled` | bool | `false` | off-switch without deleting |
| `rpm` | int | `0` | max requests/minute; `0` = unlimited |
| `last_used` | time | *(unset)* | accepted when an older file carries it, never written: the engine keeps each key's last use in `data_dir/key-state.json` and reports it through the admin API, so recording traffic is no longer a config edit |
| `created` | time | *(unset)* | set at mint time |

Environment keys (`env-<name>`) are minted only by enrolling a machine
(`POST /api/connect/enroll`). Each environment owns exactly one key: the
`env-` prefix is reserved, `POST /api/admin/keys` refuses it, the key is the
environment's single secret and covers every account (it cannot be
account-scoped through `PATCH /api/admin/keys/{name}`), and `DELETE` refuses
it while the environment exists (remove the environment instead). `disabled`
and `rpm` stay editable.

Re-pair a machine with a fresh enroll token minted for the same name: the
enroll call replaces the key in place (same environment row, same key name),
the old raw key stops authenticating immediately, and the reply carries
`"repaired": true`. This is the repair path when a key was deleted or
re-scoped behind the environment's back. The connect script refuses to
overwrite existing `config.toml` or `hangar.env` without `FORCE=1`, and it
checks that before enrolling, so a refused run never rotates the key or
spends the token. The panel's re-pair one-liner sets `FORCE=1` for you.

With **zero** keys configured the `/v1` faces accept every request
(single-user/lab mode). The boot log warns when that combination meets a
non-loopback bind.

## `models`

Managed from the panel (Models page): row toggles apply immediately;
provider-wide actions confirm how many models change. Search keeps provider
counts across the full catalog. Edits hot-reload like the rest of the file.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `models.hidden` | list | `[]` | models excluded from `/v1/models` and unavailable through the hidden provider. A colliding id can still be listed and served by a visible provider; a bare hidden id blocks every provider. Entries are `provider/model` (one owner's row) or a bare model id (hidden on every provider serving it); the list is normalized on load (trim, dedupe, sort). Entries that no longer match a catalog row are kept: upstream catalogs rotate |
| `models.context_windows` | map | `{}` | context window in tokens for a model whose native catalog publishes none. Keys use the same selector grammar; a positive integer value is required |

A selector's first segment is a provider qualifier only when it names a
built-in, a configured custom provider or the legacy `tinygrad` identity.
`*/model` explicitly names a global id. Other first segments belong to the
bare model id.

## `usage`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `usage.retention` | duration | `720h` (30d) | usage rows older than this are dropped on boot and daily; omitted or `0` uses the 30-day default, positive overrides are honored |

Quota history stays at 30 days independent of request retention. The Insights
page reports its actual query horizon from the database timestamps, not from
the configured retention alone.

## `providers`

Built-in provider endpoint overrides plus the release eligibility flag. All
keys are optional. Codex and Claude are **on by default**. Grok, OpenCode Go
and Z.ai are **off by default** until you set their `enabled` flag to `true`.
An explicit `enabled: false` turns any of them off. This is a boot-time
registry decision.

| Provider | Flag | Default endpoint |
|---|---|---|
| `providers.codex` | `enabled` | `https://chatgpt.com/backend-api/codex` |
| `providers.claude` | `enabled` | `https://api.anthropic.com` |
| `providers.grok` | `enabled` | `https://cli-chat-proxy.grok.com/v1` |
| `providers.opencode-go` | `enabled` | `https://opencode.ai/zen/v1` |
| `providers.zai` | `enabled` | `https://api.z.ai/api/coding/paas/v4` |

An operator's flag is their own compliance decision. It does not establish
that the upstream service authorizes the flow; see
[providers](providers.md) for the release posture of each credential path.

### `providers.codex`

| Key | Default |
|---|---|
| `enabled` | `true` |
| `base_url` | `https://chatgpt.com/backend-api/codex` |
| `auth_base_url` | `https://auth.openai.com` |
| `client_id` | `app_EMoamEEZ73f0CkXaXp7hrann` (codex CLI public id) |
| `client_version` | `0.177.3` (sent as `?client_version=` on model lists) |

### `providers.claude`

| Key | Default |
|---|---|
| `enabled` | `true` |
| `base_url` | `https://api.anthropic.com` |
| `authorize_url` | `https://claude.ai/oauth/authorize` |
| `token_url` | `https://platform.claude.com/v1/oauth/token` |
| `client_id` | `9d1c250a-e61b-44d9-88ed-5944d1962f5e` (claude CLI public id) |
| `redirect_uri` | `http://localhost:54545/callback` (local callback served during login) |

### `providers.grok`

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | release eligibility |
| `base_url` | `https://cli-chat-proxy.grok.com/v1` | subscription-backed Grok CLI proxy |
| `auth_url` | `https://auth.x.ai` | OIDC issuer used for token refresh and device login |
| `client_id` | `b1a00492-073a-47ea-816f-4c329264a828` (Grok CLI public id) | OAuth client id |
| `client_version` | `1.0.106` | sent as `x-grok-client-version`; the proxy rejects inference calls without it |
| `auth_file` | `~/.grok/auth.json` | the CLI's auth store; Hangar reads and rewrites the same entry |

### `providers.opencode-go`

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | release eligibility |
| `base_url` | `https://opencode.ai/zen/v1` | Go-plan endpoint; subscription model gate applies |
| `zen_base_url` | `https://opencode.ai/inference/openai/v1` | pay-per-token endpoint, defaulted when `zen_models` is non-empty |
| `zen_models` | `[]` | exact ids listed in `/v1/models` and routed to `zen_base_url`; Go-plan ids retain their existing gate |

### `providers.zai`

| Key | Default | Meaning |
|---|---|---|
| `enabled` | `false` | release eligibility |
| `base_url` | `https://api.z.ai/api/coding/paas/v4` | coding-plan API base |

The coding plan is restricted upstream. The official metered API
(`https://api.z.ai/api/paas/v4`) is a separate credential and can be added as
a Custom provider with a Console key; Hangar never silently switches a
configured plan credential to metered billing.

### `providers.tinygrad` (deprecated, parse-only)

Tinygrad is a Custom provider in this release. The old block still parses so
an upgrade does not fail boot, and it resolves to an implicit
`custom_providers.tinygrad` entry. It is removed in a future release.

```yaml
providers:
  tinygrad:
    base_url: https://llm.tinygrad.win/v1
```

## `custom_providers`

Operator-defined OpenAI-compatible gateways. The map key is the stable
provider id used by accounts, model selectors and usage history. The panel's
**Custom provider…** button writes this block.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `label` | string | the id | display name; at most 80 characters |
| `base_url` | string | — | full API prefix including any version segment (one trailing slash stripped) |
| `auth` | string | `bearer` | `bearer` sends `Authorization: Bearer`; `x-api-key` sends the key in `x-api-key` |
| `allow_private` | bool | `false` | YAML-only opt-in for a trusted private HTTPS endpoint or loopback HTTP |
| `models` | list | `[]` | exact allowlist intersected with the gateway's `/models`; empty = full catalog |
| `context_windows` | map | `{}` | positive token counts per exact model id when the catalog publishes none |
| `quota` | string | `none` | `none` or `openai-headers` (read remaining quota from OpenAI-style headers) |
| `responses_compat` | string | *(empty)* | `native` forwards the Responses API untouched to `<base_url>/responses` (for a gateway that serves it itself); `chat-passthrough` is the tinygrad translation, accepted for the `tinygrad` migration id only. Empty = chat completions only |

IDs must match `^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`. Built-in ids and
`cursor`, `custom`, `other`, `opencode`, `openai` and `anthropic` are
reserved; `tinygrad` stays available so old data can migrate.

```yaml
custom_providers:
  zai-metered:
    label: Z.ai metered
    base_url: https://api.z.ai/api/paas/v4
    auth: bearer
    quota: none
    models:
      - glm-4.6
```

### Migrating Tinygrad

The pre-release schema used a dedicated `providers.tinygrad` block and a
`tinygrad` provider id. Both sides below parse; the second is the release
form. Keep account ids, auth files, hidden/pin qualifiers and usage history
unchanged.

Before (legacy, still readable for one release):

```yaml
providers:
  tinygrad:
    base_url: https://llm.tinygrad.win/v1
accounts:
  - id: tinygrad-work
    provider: tinygrad
    label: Tinygrad
    auth_file: tinygrad-work.json
```

After (release form):

```yaml
custom_providers:
  tinygrad:
    label: Tinygrad
    base_url: https://llm.tinygrad.win/v1
    auth: bearer
    quota: none
    responses_compat: chat-passthrough
accounts:
  - id: tinygrad-work
    provider: tinygrad
    label: Tinygrad
    auth_file: tinygrad-work.json
```

Confirm the migrated row is active, `GET /api/admin/providers` lists it, a
scoped `GET /v1/models` returns the expected ids, and stub inference/usage
keep `provider: tinygrad` before deleting the old block. A fresh boot with
neither block is also valid: the provider is then unavailable, not removed
from history.

## `t3`

[T3 Code](https://t3.codes) hides models natively through
`providerModelPreferences.<instance>.hiddenModels` in its `settings.json` and
hot-reloads that file. Point Hangar at it and Hangar owns those instances:
the picker shows exactly what Hangar serves, and everything else the CLIs
list (a catalog provider opencode grows, a CLI's built-in fallback list, a
models.dev leftover) is hidden as soon as t3 discovers it, on every provider
Hangar fronts (the opencode blocks and the codex and grok instances). Hangar
only ever writes those instances' `hiddenModels`; `modelOrder` and everything
else stay as t3 wrote them. Hide models on the panel; t3's own hide toggles
for those instances are overwritten.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `t3.settings` | path | (off) | t3's `settings.json`, for example `/path/to/t3/userdata/settings.json`. Unset disables the mirror |
| `t3.cache_dir` | path | `caches/` beside the settings file's parent | where t3 keeps its per-provider model caches, read to learn what t3 lists |
| `t3.opencode_config` | path | (off) | OpenCode's `opencode.json` or `opencode.jsonc`. Enables model map sync for existing Hangar provider blocks |
| `t3.opencode_blocks` | map | `zai: zai-coding-plan`, `opencode-go: opencode-go-relay`, others under their own name | hangar provider to the opencode provider block t3 lists it under |
| `t3.opencode_models_dev_blocks` | list | `[zai-coding-plan]` | OpenCode block IDs where models with no catalog capabilities inherit variants from models.dev. Set an explicit `[]` to select no blocks |
| `t3.opencode_passthrough` | list | `[]` | slug prefixes of non-hangar opencode blocks to leave visible (a local ollama, say) |

Under Hangar's own blocks only the hidden list decides; a cached catalog is
one account's view of a provider and never hides anything. Leftovers a CLI
lists but Hangar does not serve (a retired model still in the codex CLI's
built-in list) are hidden on the panel like any other model. A t3 machine
that only reaches Hangar over the API runs
[`scripts/hangar-t3-sync.py`](../scripts/hangar-t3-sync.py) (same payload from
`GET /v1/t3-model-preferences`, same rule) right before t3 lists models. Pass
`--opencode-config PATH` or set `OPENCODE_CONFIG` to sync the local OpenCode
config too.

OpenCode uses its static model maps for custom providers. With
`t3.opencode_config` set, Hangar fills in visible models at startup, on config
reload, and when its catalog cache discovers new IDs. Hiding a model removes
its entry from the mapped provider block if it has neither a `status` nor a
`disabled` field.

## `updates`

Whether the panel asks GitHub whether a newer release exists. The check is
one anonymous read of the repository's release list, at most every six hours
and at most once in any two-minute span (also across restarts), with the
reply's validator sent back as `If-None-Match` so an unchanged list costs
nothing against GitHub's hourly limit. The answer is cached in
`data_dir/update-check.json`. Nothing about the install goes with the
request: no version, no address, no name.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `updates.check` | bool | `true` | `false` turns the release check off. The panel then shows no update notice and the **Check for updates** switch in Settings reads off |
| `updates.repo` | string | `imluckii/hangar` | the GitHub repository (owner/name) whose latest release is compared with the running version. Only stable `vX.Y.Z` tags are offered |

The block is left out of a saved config until one of its keys is set; absent
means the defaults. Both keys hot-reload. A failed or rate-limited check is
recorded for the Settings page and shown nowhere else: the panel works the
same whether or not it learned the newest release.

The check and the update are two things. `updates.repo` says what the panel
*checks*; what an update *installs* is decided by the root helper behind the
Update button, from `HANGAR_REPO` and `HANGAR_API` in its own unit file (the
defaults when they are not pinned there). To run a fork or a mirror, set
`updates.repo` and run `sudo HANGAR_REPO=owner/name hangar update` once, as
root, so the helper is pinned to the same repository. While the two differ,
the panel says so instead of offering the button. See
[security](security.md) for why the helper reads nothing from this file.

```yaml
updates:
  check: true
  repo: imluckii/hangar
```

## Example

```yaml
server:
  bind: 127.0.0.1:8080     # ':8080' once you want LAN clients, behind TLS
data_dir: data
log_level: info

accounts:
  - id: codex-abc123
    provider: codex
    label: work-chatgpt
    auth_file: codex-abc123.json

routing:
  strategy: fill-first
  session_affinity: true
  affinity_ttl: 24h
  earliest_limit_reset: true
  failover:
    max_attempts: 2
    cooldown: 5m
    transient_statuses: [408, 500, 502, 503, 504]

usage:
  retention: 720h
```
