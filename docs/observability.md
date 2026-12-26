# Observability

For operators reading Hangar logs, tracing a failed request or setting journal retention.

Hangar writes structured events to stderr. Under systemd they land in the unit's journal; in a foreground shell they print as plain text lines. One request ID appears on the wire, in the panel's Live feed, in usage history and on every log line for that request.

## Request IDs

- The engine mints `req_` plus 32 lowercase hex characters (128 bits of server-side randomness) at the outer middleware, before authentication or routing.
- That ID travels through pool selection, every upstream attempt (including throttle retries), the relay outcome, logs and the stored `request_id`.
- Caller-supplied `X-Request-Id` headers are ignored for correlation and stripped before forwarding upstream.
- Every application response carries `X-Request-Id`, including early failures and WebSocket upgrades. An upstream `X-Request-Id` is preserved separately as `X-Upstream-Request-Id`.
- The Live feed exposes the same value as `request_id`. Each event also carries `event_id` (`request_id` for new rows, `db_<rowid>` for legacy rows). The SSE cursor is process-local: a cursor past the current sequence emits a gap frame with `reason="server_restarted"`, resets the cursor and reconciles recent rows.

## Event shape

Every line is one `slog` record whose message is the event name and whose fields use literal keys. Timestamps come from the handler, `_ms` durations are integer milliseconds, and identifiers are length-bounded.

| Event | Level | Fields |
|---|---|---|
| `request_completed` | INFO for successful inference or client cancel; ERROR for inference faults with status >= 500 or internal failure; WARN for other upstream errors and interrupted streams; DEBUG for other caller errors | `request_id, route, method, face, provider, model, account_id, key_name, stream, status, http_status, outcome, error_kind, error_code, duration_ms, first_token_ms, attempt_count` |
| `http_request` | DEBUG; ERROR for 5xx | `request_id, route, method, http_status, duration_ms` |
| `relay_bytes` | DEBUG | `request_id, bytes_in, bytes_out` |
| `upstream_attempt` | DEBUG | `request_id, attempt, account_id, provider, class, duration_ms, upstream_status` |
| `routing_failover` | INFO | `request_id, from_account_id, to_account_id, attempt, class` |
| `account_cooling` | WARN on entry; DEBUG for repeat bench extensions | `request_id, account_id, provider, class, cooldown_ms` |
| `account_warm` | INFO | `request_id, account_id, provider, class, cooled_for_ms, outcome` |
| `all_candidates_cooling` | WARN for inference, at most once per 60 s per pool; DEBUG with `purpose=catalog` when a catalog read met the cooling | `request_id, account_id, provider, retry_in_ms, eligible_accounts` |
| `hold_skipped` | WARN, at most once per 60 s per pool | `request_id, account_id, provider, retry_in_ms, max_wait_ms` (the advertised reset is longer than `hold_throttle.max_wait`) |
| `quota_poll_skipped` | DEBUG | `account_id, provider, reason` (`interval` or `auth_backoff`), `retry_in_ms` |
| `quota_poll_failed` | WARN on first failure or class change; DEBUG for consecutive same-class failures | `account_id, provider, class, upstream_status, since, stale_ms` |
| `quota_poll_recovered` | INFO | `account_id, provider, class, upstream_status, since, stale_ms` |
| `admin_change` | INFO | `request_id, actor, object, action, object_id, changed_fields` |
| `config_reload` | INFO on meaningful change; DEBUG for metadata-only reload | `changed_sections, added_ids, removed_ids, restart_required` |
| `config_reload_failed` | WARN | `reason` (`invalid_config` or `read_failed`) |
| `auth_persist_failed` | WARN | `account_id, provider, error_code` |
| `auth_refresh_failed` | WARN | `account_id, provider, error_code` |
| `sse_subscribe` | DEBUG | `request_id, subscriber_id, subscribers, last_event_id, duration_ms, reason` |
| `sse_close` | DEBUG | `request_id, subscriber_id, subscribers, last_event_id, duration_ms, reason` |
| `sse_gap` | WARN at most once per subscriber per 60 s for a slow consumer; DEBUG for restart or replay miss | `request_id, subscriber_id, subscribers, last_event_id, dropped, reason` |
| `ws_dial_fallback` | DEBUG | `request_id, account_id, provider, duration_ms` |
| `ws_accept_failed` | WARN | `request_id, account_id, provider, reason` |
| `ws_close` | INFO normal close; WARN abnormal close | `request_id, account_id, provider, duration_ms, close_code, reason, messages_up, messages_down` |
| `server_stopped` | INFO clean drain; WARN forced but completed drain | `outcome, duration_ms` |
| `server_stop_failed` | ERROR | `outcome, duration_ms` |

Field notes:

- `request_completed` logs once per inference, including pre-pool rejections (empty `provider` and `account_id`, `attempt_count=0`; `key_name` and `model` appear once resolved).
- `status` is the recorded status (`499` for a client cancel before the response head). `http_status` is the committed response head and is absent if none was written; a normal handler with no explicit header records `200`.
- `outcome` is `ok`, `error`, `cancelled`, `rejected` or `interrupted`. `interrupted` marks a server drain (`error_kind=shutdown`, `error_code=server_shutdown`). `error_code` is always a fixed code, never a provider body or Go error string.
- `http_request` covers admin, connect, asset, catalog and model-preference routes. Routine `/health` polls and SSE completions do not log it, and admin polling never logs body bytes.
- `relay_bytes` counts body bytes read from and written to the client; an unknown direction is omitted.
- `upstream_attempt.class` is `ok`, `transient`, `quota`, `auth`, `client`, `unknown`, `cancel` or `shutdown`. A same-account hold retry emits another `upstream_attempt`; `routing_failover` logs only when a different account runs.
- `admin_change` logs once after a durable state change or completed cooldown clear. `actor` is `session`, `gateway`, `bootstrap`, `consumer_key` or `enroll_token`. `changed_fields` is sorted, capped at 32 and limited to approved field names.
- `config_reload` omits config values, parse excerpts and key last-used churn. `restart_required` lists the boot-only fields that changed.
- Auth failures are throttled to one log line per account every five minutes; a successful persist or refresh clears the throttle.
- `sse_gap` always sends the wire gap frame; only the log line is throttled for a slow consumer.

## What is never logged

Provider names, key names and account IDs are operator metadata and do appear. Never logged, even on errors: prompt or response bodies, system or provider error text, cookies, authorization headers, tokens, URLs with credentials, source addresses, full user agents, raw session or affinity strings, and tool arguments.

Model, tool and finish names are capped at 128 UTF-8 bytes; values that look like credentials are withheld. See `hangar notices` and [security.md](security.md) for licence and credential handling.

## Reading the journal

```sh
sudo hangar logs              # last 50 lines for the unit
sudo hangar logs 200          # last 200 (1..100000)
sudo hangar logs -f           # follow
sudo hangar logs -p warning   # warning, err, crit, alert or emerg
sudo hangar logs -p err --since -1h
```

Grammar:

```text
hangar logs [n] [-f|--follow] [-p|--priority LEVEL] [--since TIME]
```

- Count `n` defaults to 50 (range `1..100000`).
- `-p` accepts `debug`, `info`, `notice`, `warning`/`warn`, `err`/`error`, `crit`, `alert` and `emerg`.
- `--since` accepts any `journalctl` time expression and is passed as one argv element without a shell.
- Unit names are discovered from the installed service; `--config` belongs to `hangar status`, not `hangar logs`. If Hangar was not installed as a systemd unit, `hangar logs` exits and tells you to read process output where you started it.

Under the installed unit, slog levels map to syslog priorities (`DEBUG=7`, `INFO=6`, `WARN=4`, `ERROR=3`), which makes `-p warning` work. Foreground stderr stays plain text. Verify priority mapping on a staging host with `journalctl -u hangar.service -o json | jq -r '.PRIORITY' | sort | uniq -c`.

## Retention and disk use

The unit sets no journal limit, so the host's `systemd-journald` policy applies (by default 10% of the filesystem, capped at 4 GiB). Hangar does not prune the journal; `usage.retention` removes SQLite usage rows, not logs.

```sh
journalctl --disk-usage
sudo journalctl --vacuum-time=30d        # keep one month
sudo journalctl --vacuum-size=1G
```

For persistent retention, set `SystemMaxUse=` or `MaxRetentionSec=` in `/etc/systemd/journald.conf` and restart `systemd-journald`. Volatile `/run/log/journal` drops logs on reboot. Keep any exported journal as private as `data_dir`: it holds account IDs, key names and model names even though it carries no credentials.

## Correlating one request

Copy the `X-Request-Id` header or the Live row's request ID and filter the journal:

```sh
sudo hangar logs 500 | grep 'req_01J...'
```

A normal trace runs in order: `http_request` (non-inference routes), `upstream_attempt` per attempt, `routing_failover` when the pool switches accounts, `account_cooling` when an account is benched, `relay_bytes`, and `request_completed` with the final `outcome`, `error_code` and `attempt_count`. Pre-pool rejections have no `upstream_attempt` and `attempt_count=0`.

`first_token_ms` measures middleware entry to the first recognised generated text, reasoning or tool-argument write. It is absent for non-streaming calls, WebSockets and unrecognised streaming dialects, and is not provider-reported. In Usage and Insights, `ttft_count=0` means no verified sample, not zero milliseconds.
