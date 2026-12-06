# Observability

Hangar writes structured events to stderr. Under systemd they land in the
unit's journal; in a foreground shell they are plain text lines. The same
request ID appears on the wire, in the panel's Live feed, in usage history and
in every log line for that request, so one ID joins the client, the proxy, the
provider attempt and the stored row.

## Request IDs

- The engine mints `req_` plus 32 lowercase hex characters from 128 bits of
  server-side randomness at the outer middleware, before authentication or
  routing.
- The ID is carried in the request context through pool selection, every
  execute attempt (including throttle retries), the relay outcome, logs and
  the stored `request_id`.
- A caller-supplied `X-Request-Id` is ignored for correlation and stripped
  before a provider request. Do not use it to join Hangar's events.
- Every application response carries `X-Request-Id`, including early failures
  and WebSocket upgrades. A vendor `X-Request-Id` is preserved separately as
  `X-Upstream-Request-Id` when the upstream sends one.
- The Live feed exposes the same value as `request_id`; each event also has
  `event_id`, equal to `request_id` for new rows or `db_<rowid>` for legacy
  rows. The SSE sequence stays a process-local reconnect cursor: a cursor past
  the last sequence produces the gap frame with `reason="server_restarted"`,
  the cursor resets, and the panel reconciles recent rows.

## Event shape

Every line is one slog record. The message is the event name; fields are
literal keys. Timestamps come from the handler. Durations ending in `_ms` are
integer milliseconds, and identifiers are bounded.

| Event | Level | Fields |
|---|---|---|
| `request_completed` | INFO for successful inference or client cancel; ERROR for inference faults with status >= 500 or internal failure; WARN for other upstream errors and interrupted streams; DEBUG for other caller errors | `request_id, route, method, face, provider, model, account_id, key_name, stream, status, http_status, outcome, error_kind, error_code, duration_ms, first_token_ms, attempt_count` |
| `http_request` | DEBUG; ERROR for 5xx | `request_id, route, method, http_status, duration_ms` |
| `relay_bytes` | DEBUG | `request_id, bytes_in, bytes_out` |
| `upstream_attempt` | DEBUG | `request_id, attempt, account_id, provider, class, duration_ms, upstream_status` |
| `routing_failover` | INFO | `request_id, from_account_id, to_account_id, attempt, class` |
| `account_cooling` | WARN on entry; DEBUG for repeat bench extensions | `request_id, account_id, provider, class, cooldown_ms` |
| `account_warm` | INFO | `request_id, account_id, provider, class, cooled_for_ms, outcome` |
| `all_candidates_cooling` | WARN, at most once per 60 s per pool | `request_id, account_id, provider, retry_in_ms, eligible_accounts` |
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

Notes that matter when reading a journal:

- `request_completed` is logged once per inference, including pre-pool
  rejections. Rejections carry empty `provider`, `account_id` and
  `attempt_count=0`; `key_name` appears only after key resolution and `model`
  only after it was parsed.
- `status` is the recorded status, using 499 for a client cancel before the
  response head. `http_status` is the committed response head and is absent
  when no head was written. A quiet normal handler with no header records 200.
- `outcome` is one of `ok`, `error`, `cancelled`, `rejected` or `interrupted`.
  `interrupted` is an operator or server drain (`error_kind=shutdown`,
  `error_code=server_shutdown`). `error_code` is a bounded fixed code, never a
  provider body or Go error string.
- `http_request` covers admin, connect, asset, catalog and model-preference
  traffic. Normal `/health` polls and SSE completion do not produce it, and
  routine admin polling never logs body bytes.
- `relay_bytes` counts body bytes read from the client and written to the
  client; an unknown direction is omitted.
- `upstream_attempt.class` is `ok`, `transient`, `quota`, `auth`, `client`,
  `unknown`, `cancel` or `shutdown`. A same-account hold retry is an
  `upstream_attempt`; `routing_failover` is emitted only when a different
  account begins execution.
- `admin_change` is recorded once, after a durable state change or a completed
  cooldown clear. `actor` is the actual guard path: `session`, `gateway`,
  `bootstrap`, `consumer_key` or `enroll_token`. `changed_fields` is sorted,
  capped at 32 and contains approved field names only.
- `config_reload` never includes config values or parse excerpts. Key
  last-used churn is excluded. `restart_required` lists the restart-only
  fields the panel would report.
- Auth failures are throttled to one event per account every five minutes;
  a successful persist or refresh resets that.
- `sse_gap` always sends the wire gap frame; the log line itself is throttled
  for a slow consumer.

## What is never logged

Provider names, key names and account IDs are operator metadata and do appear.
Everything below is excluded from events, including error paths: prompt or
response bodies, system or provider error strings, cookies, authorization
headers, tokens, raw URLs with credentials, source addresses, full user
agents, raw session or affinity strings, and tool arguments. Bounded model,
tool and finish names are capped at 128 UTF-8 bytes; labels that look like
credentials are withheld. Use `hangar notices` and `docs/security.md` for
licence and credential handling, not the journal.

## Reading the journal

```sh
sudo hangar logs              # last 50 lines for the unit
sudo hangar logs 200          # last 200 (1..100000)
sudo hangar logs -f           # follow
sudo hangar logs -p warning   # warning, err, crit, alert or emerg
sudo hangar logs -p err --since -1h
```

The full grammar is:

```text
hangar logs [n] [-f|--follow] [-p|--priority LEVEL] [--since TIME]
```

`-p` accepts `debug`, `info`, `notice`, `warning`/`warn`, `err`/`error`,
`crit`, `alert` and `emerg`; aliases are canonicalised before forwarding. The
count must be 1 to 100000 and defaults to 50. `--since` takes any
`journalctl` time expression and is passed as one argv element, never through
a shell. A non-default unit name is discovered from the installed unit; pass
`--config` only to `status`, not to `logs`.

Under the installed unit the four slog levels map to syslog priorities
`DEBUG=7`, `INFO=6`, `WARN=4`, `ERROR=3`. That mapping is what makes
`hangar logs -p warning` meaningful. Plain foreground output stays plain text.
Verify the result on a disposable staging host with
`journalctl -u hangar.service -o json | jq -r '.PRIORITY' | sort | uniq -c`;
do not assume ordinary stderr output is already split by priority.

For a service that is not installed through the unit, `hangar logs` says so
and exits instead of guessing a unit. Read the process output where you
started it.

## Retention and disk use

The installed unit does not set a journal size or time limit, so the host's
`systemd-journald` policy applies (by default, 10% of the filesystem, capped
at 4 GiB, with rotation). Hangar does not prune the journal; `usage.retention`
removes usage rows, not log lines.

```sh
journalctl --disk-usage
sudo journalctl --vacuum-time=30d        # keep one month
sudo journalctl --vacuum-size=1G
```

To make a policy persistent, set `SystemMaxUse=` or `MaxRetentionSec=` in
`/etc/systemd/journald.conf` and restart `systemd-journald`. A volatile
`/run/log/journal` loses logs on reboot; enable persistent storage if the
operator needs history across restarts. Do not copy journal files into a
backup that is less protected than the data directory: they contain account
IDs, key names and model names even though they contain no credentials.

## Correlating one request

Given a failed call, the panel's Live row or the response's `X-Request-Id`
gives the ID. Follow it in order:

```sh
sudo hangar logs 500 | grep 'req_01J...'
```

A typical sequence is `http_request` (if the route is not ordinary
inference), `upstream_attempt` for each execute, `routing_failover` when the
pool moves to another account, `account_cooling` when one is benched,
`relay_bytes` after a relay, and one `request_completed` with the final
`outcome`, `error_code` and `attempt_count`. A request rejected before the
pool has no `upstream_attempt` and `attempt_count=0`.

`first_token_ms` is measured from middleware entry to the first recognised
generated text, reasoning or tool-argument write. It is absent for non-stream,
WebSocket and unrecognised streaming dialects, and it is not a provider-reported
number. Use the Usage/Insights TTFT only for streams that produced a verified
sample; `ttft_count=0` means no sample, not zero milliseconds.
