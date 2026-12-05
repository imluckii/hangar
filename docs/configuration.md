# Configuration reference

`config.yaml` is the single source of truth. The engine loads it on boot,
watches the file and hot-reloads every change (≈150 ms debounce); the admin
panel edits the exact same file through the same writer. An invalid edit is
rejected and the last good snapshot keeps serving — the panel surfaces the
error instead of writing.

Facts that apply to every key below:

- **Strict parsing**: unknown keys fail validation (typo protection — the
  file is the truth, so it must be exact).
- **Defaults** are applied to every empty field; a minimal config can be
  just `server.bind`.
- **Writes are atomic** (temp file + rename, mode `0600`), so the watcher
  never sees a half-written file. The previous file is kept beside it as
  `config.yaml.bak`; the panel's raw editor shows the YAML with the gateway
  secret and credential hashes masked.
- **Secrets**: provider tokens live in auth files under `data_dir`, never
  in config.yaml. Consumer keys are stored as SHA-256 hashes; the raw key
  is shown exactly once when minted.

## Top level

| Key | Type | Default | Meaning |
|---|---|---|---|
| `server` | object | — | HTTP listener settings |
| `admin` | object | — | single-admin credentials |
| `data_dir` | string | `data` | directory for auth files, usage db (`usage.db`) |
| `log_level` | string | `info` | `debug` \| `info` \| `warn` \| `error` (stderr, slog text) |
| `accounts` | list | `[]` | logged-in provider accounts (managed by `hangar login` / panel) |
| `routing` | object | — | how the pool picks an account per request |
| `api_keys` | list | `[]` | consumer keys for the `/v1` faces (empty = open, lab mode) |
| `usage` | object | — | usage event store settings |
| `providers` | object | — | per-provider endpoint overrides |
| `models` | object | *(unset)* | model visibility (unset = everything visible) |

## `server`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `server.bind` | string | `127.0.0.1:8080` | listen address. `127.0.0.1:8080` = loopback only; `:8080` = every interface (**deliberate** opt-in to LAN exposure — ignored while no admin password exists, see [security](security.md)); `10.0.0.4:8080` = one interface |
| `server.base_url` | string | *(empty)* | public URL the panel is reached at (display/links only) |

`--bind` on `hangar serve` overrides `server.bind` for that single run and
is never written back to the file.

## `admin`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `admin.password_hash` | string | *(empty)* | bcrypt hash of the admin password. Empty ⇒ first-run state: loopback-locked, panel open to localhost for bootstrap. Set via the serve wizard, the panel, or `POST /api/admin/password` |
| `admin.auth_mode` | string | `password` | `password` = the panel's own login mints sessions. `gateway` = login is disabled; the auth-gateway in front of the panel authenticates humans and injects `X-Hangar-Trust` |
| `admin.gateway_secret` | string | *(empty)* | shared secret the gateway must send in `X-Hangar-Trust`; required (≥ 16 chars) while `auth_mode` is `gateway`, cleared automatically when switching back to `password` |

## `accounts[]`

One entry per logged-in account. You normally never hand-write these —
`hangar login <provider>` or the panel's login wizard appends them.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `id` | string | — | unique account id (stable; used by affinity, keys, usage rows) |
| `provider` | string | — | `codex` \| `claude` \| `grok` \| `opencode-go` |
| `label` | string | account email | human label shown in panel/logs |
| `auth_file` | string | — | token file under `data_dir` (never in config.yaml) |
| `enabled` | bool | `true` | `false` pauses the account (panel pause/resume flips this) |

## `routing`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `routing.strategy` | string | `fill-first` | `fill-first` = keep a provider's first account until it degrades (quota or auth error), then the next; `round-robin` = spread load |
| `routing.account_order` | list | `[]` | fill-first order by account id, as arranged in the panel's Fill order sheet; accounts it does not name follow by label, auth file, then id |
| `routing.session_affinity` | bool | `true` | pin a conversation to one account (survives failover rebinding) |
| `routing.affinity_ttl` | duration | `24h` | how long an affinity anchor is remembered (`30m`, `1h30m`, …) |
| `routing.failover.max_attempts` | int | `2` | total attempts per client request (≥1) |
| `routing.failover.cooldown` | duration | `5m` | how long an account sits out after a quota/auth error (429/401) |
| `routing.failover.transient_statuses` | list | `[408, 500, 502, 503, 504]` | upstream statuses that fail over per request without cooldown (plus empty 200 streams) |

Affinity keys, in priority order: explicit `X-Session-Id` / `Session-Id` /
`X-Hangar-Session` / `Conversation-Id` headers → body `prompt_cache_key` /
`session_id` / `metadata.user_id` → derived identity (model + first user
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
| `last_used` | time | *(unset)* | maintained by the engine (debounced write-back) |
| `created` | time | *(unset)* | set at mint time |

Environment keys (`env-<name>`) are minted only by enrolling a machine
(`POST /api/connect/enroll`). Each environment owns exactly one key: the
`env-` prefix is reserved, so `POST /api/admin/keys` refuses it, the key is
the environment's single secret and covers every account (it cannot be
scoped through `PATCH /api/admin/keys/{name}`), and `DELETE` refuses it
while the environment exists (remove the environment instead). `disabled`
and `rpm` stay editable.

Re-pair a machine with a fresh enroll token minted for the same name: the
enroll call replaces the key in place (same environment row, same key
name), the old raw key stops authenticating immediately, and the reply
carries `"repaired": true`. This is the repair path when a key was deleted
or re-scoped behind the environment's back. The connect script refuses to
overwrite an existing `config.toml` without `FORCE=1`, and it checks that
before enrolling so a refused run never rotates the key or spends the
token; the panel's re-pair one-liner sets `FORCE=1` for you.

With **zero** keys configured the `/v1` faces accept every request —
single-user/lab mode. The boot log warns when that combination meets a
non-loopback bind.

## `models`

Managed from the panel (Models page): row toggles apply immediately;
provider-wide actions confirm how many models will change. Search keeps
provider counts across the full catalog. Edits hot-reload like the rest of
the file.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `models.hidden` | list | `[]` | models excluded from `/v1/models` and unavailable through the hidden provider. A colliding id can still be listed and served by a visible provider; a bare hidden id blocks every provider. Entries are `provider/model` (one owner's row) or a bare model id (hidden on every provider serving it); the list is normalized on load (trim, dedupe, sort). Entries that no longer match any catalog row are kept — the upstream catalogs rotate |

## `t3`

[T3 Code](https://t3.codes) hides models natively through
`providerModelPreferences.<instance>.hiddenModels` in its `settings.json`
and hot-reloads that file. Point Hangar at it and Hangar owns those
instances: the picker shows exactly what Hangar serves, and everything
else the CLIs list - a catalog provider opencode grows, a CLI's built-in
fallback list, a models.dev leftover - is hidden as soon as t3 discovers
it, on every provider Hangar fronts (the opencode blocks, the codex and
grok instances). Hangar only ever writes those instances' `hiddenModels`;
`modelOrder` and everything else stay as t3 wrote them. Hide models on the
panel; t3's own hide toggles for those instances are overwritten.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `t3.settings` | path | (off) | t3's `settings.json`, e.g. `/root/.t3/userdata/settings.json`. Unset disables the mirror |
| `t3.cache_dir` | path | `caches/` beside the settings file's parent | where t3 keeps its per-provider model caches, read to learn what t3 lists |
| `t3.opencode_config` | path | (off) | OpenCode's `opencode.json` or `opencode.jsonc`. Enables model map sync for existing Hangar provider blocks |
| `t3.opencode_blocks` | map | `zai: zai-coding-plan`, `opencode-go: opencode-go-relay`, others under their own name | hangar provider → the opencode provider block t3 lists it under |
| `t3.opencode_models_dev_blocks` | list | `[zai-coding-plan]` | OpenCode block IDs where models with no catalog capabilities inherit variants from models.dev. Set an explicit `[]` to select no blocks |
| `t3.opencode_passthrough` | list | `[]` | slug prefixes of non-hangar opencode blocks to leave visible (a local ollama, say) |

Under Hangar's own blocks only the hidden list decides; a cached catalog
is one account's view of a provider and never hides anything. Leftovers a
CLI lists but Hangar does not serve (a retired model still in the codex
CLI's built-in list) are hidden on the panel like any other model. A t3
machine that only reaches Hangar over the API runs
[`scripts/hangar-t3-sync.py`](../scripts/hangar-t3-sync.py) (same payload
from `GET /v1/t3-model-preferences`, same rule) right before t3 lists
models. Pass `--opencode-config PATH` or set `OPENCODE_CONFIG` to sync the
local OpenCode config too.

OpenCode uses its static model maps for custom providers. With
`t3.opencode_config` set, Hangar fills in visible models at startup, on
config reload, and when its catalog cache discovers new IDs. Hiding a model
removes its entry from the mapped provider block if it has neither a
`status` nor a `disabled` field.

## `usage`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `usage.retention` | duration | `720h` (30d) | usage rows older than this are dropped on boot and daily; omitted or `0` uses the 30-day default |

## `providers`

Endpoint overrides for wire compatibility and testing; defaults point at
the real services. All keys optional.

### `providers.codex`

| Key | Default |
|---|---|
| `base_url` | `https://chatgpt.com/backend-api/codex` |
| `auth_base_url` | `https://auth.openai.com` |
| `client_id` | `app_EMoamEEZ73f0CkXaXp7hrann` (codex CLI public id) |
| `client_version` | `0.159.0` (sent as `?client_version=` on model lists) |

### `providers.claude`

| Key | Default |
|---|---|
| `base_url` | `https://api.anthropic.com` |
| `authorize_url` | `https://claude.ai/oauth/authorize` |
| `token_url` | `https://platform.claude.com/v1/oauth/token` |
| `client_id` | `9d1c250a-e61b-44d9-88ed-5944d1962f5e` (claude CLI public id) |
| `redirect_uri` | `http://localhost:54545/callback` (local callback served during login) |

### `providers.grok`

| Key | Default | Meaning |
|---|---|---|
| `base_url` | `https://cli-chat-proxy.grok.com/v1` | subscription-backed Grok CLI proxy |
| `auth_url` | `https://auth.x.ai` | OIDC issuer used for token refresh and device login |
| `client_id` | `b1a00492-073a-47ea-816f-4c329264a828` (Grok CLI public id) | OAuth client id |
| `client_version` | `1.0.77` | sent as `x-grok-client-version`; the proxy rejects inference calls without it |
| `auth_file` | `~/.grok/auth.json` | the CLI's auth store; Hangar reads and rewrites the same entry |

### `providers.opencode-go`

| Key | Default | Meaning |
|---|---|---|
| `base_url` | `https://opencode.ai/zen/v1` | Go-plan endpoint; subscription model gate applies |
| `zen_base_url` | `https://opencode.ai/inference/openai/v1` | Pay-per-token endpoint, defaulted when `zen_models` is non-empty |
| `zen_models` | `[]` | Exact ids listed in `/v1/models` and routed to `zen_base_url`; Go-plan ids retain their existing gate |

## Example

```yaml
server:
  bind: 127.0.0.1:8080     # ':8080' once you want LAN clients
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
  failover:
    max_attempts: 2
    cooldown: 5m
    transient_statuses: [408, 500, 502, 503, 504]

usage:
  retention: 720h
```
