#!/bin/bash
# Hangar idle-gated deploy. Hold bin/hangar.new until the pool has been
# quiet for a minute, re-validate everything at the moment of the swap, then
# swap, restart, verify, and roll back to the previous binary on failure.
#
#   WANT=v1.2.1-3-gabc1234 PREV=v1.2.1 BUILD_SHA=abc1234 PREV_SHA=9d4d585 \
#   bash scripts/hangar-deploy-when-idle.sh
#
# WANT          version the new binary must report (git describe of the build commit)
# PREV          version /health reports NOW, re-read after any same-session deploy
# BUILD_SHA     short sha of the commit the binary was built from; must equal HEAD
# PREV_SHA      short sha the LIVE binary was built from; names the rollback copy
# MAX_WAIT_MIN  minutes to wait for a quiet pool before giving up (default 180)
#
# Run it with --selftest to check the gate's journal patterns without a
# service, and with --help for the full contract.
#
# REPO, UNIT, HEALTH_URL and PUBLIC_URL default to this box's layout
# (/root/hangar, the hangar unit, 127.0.0.1:8080, hangar.imlucky.me) and can
# be overridden for a rehearsal.
#
# Every guard runs twice: once at arm time, so a mismatch is refused before
# anything waits, and again at gate time, immediately before the swap. A
# watcher that waits up to three hours must never deploy over a tree that
# moved while it waited (a deploy that landed meanwhile would be overwritten
# by the older armed build).
#
# The idle gate needs two things to agree. The journal must show no
# inference request completing in the last minute, under every spelling the
# engine has logged, and /health must report no request in flight right
# now. The journal alone cannot see a stream that is still running (it logs
# on completion), so when the engine reports in_flight the gate waits for
# zero; an engine that does not report it falls back to the journal alone.
# A journal that cannot be read is busy, never idle, and a live binary that
# logs neither spelling is refused at arm time instead of reading as quiet.
#
# Exit codes: 0 deployed, 1 refused (nothing swapped), 2 the pool never went
# quiet, 3 failed after the swap and rolled back.

set -u

WANT="${WANT:-}"; PREV="${PREV:-}"; BUILD_SHA="${BUILD_SHA:-}"
PREV_SHA="${PREV_SHA:-}"
REPO="${REPO:-/root/hangar}"
UNIT="${UNIT:-hangar}"
HEALTH_URL="${HEALTH_URL:-http://127.0.0.1:8080/health}"
PUBLIC_URL="${PUBLIC_URL:-https://hangar.imlucky.me/}"
MAX_WAIT_MIN="${MAX_WAIT_MIN:-180}"
POLL_SECONDS="${POLL_SECONDS:-20}"             # between idle reads while busy
SETTLE_SECONDS="${SETTLE_SECONDS:-6}"          # between the two reads that open the gate
RESTART_SETTLE_SECONDS="${RESTART_SETTLE_SECONDS:-4}" # before the first health read
HEALTH_POLL_SECONDS="${HEALTH_POLL_SECONDS:-3}"       # between health reads
MAX_WAIT_SECONDS="${MAX_WAIT_SECONDS:-$((MAX_WAIT_MIN * 60))}" # the same budget in seconds
BIN="$REPO/bin/hangar"; NEW="$REPO/bin/hangar.new"
ROLLBACK="$REPO/bin/hangar.rollback-${PREV_SHA:-none}"

# log writes to stderr: the gate reads the pool through command
# substitutions, and a stdout line in there would become the gate's value
# instead of reaching the operator.
log() { echo "$(date +%H:%M:%S) $*" >&2; }
die() { log "ABORT: $*"; exit 1; }

# busy_re matches one logged inference request under both spellings: the
# completion line every face logs since v1.2.0 (any route under v1, any
# method, websocket handshakes included) and the older access-log line.
busy_re='msg=request_completed |method=(POST|GET) path=/v1/'

count_busy() { grep -cE "$busy_re" || true; }

health() { curl -s -m 5 "$HEALTH_URL"; }

live_version() { health | grep -o '"version":"[^"]*"' | cut -d'"' -f4; }

# in_flight prints the requests /health says are being served right now, or
# nothing when the engine does not report a counter.
in_flight() { health | grep -o '"in_flight":[0-9]*' | cut -d: -f2; }

# journal_busy counts the inference requests completed in the last minute.
# A journal that cannot be read counts as busy.
journal_busy() {
  local out
  if ! out=$(journalctl -u "$UNIT" --since '1 min ago' --no-pager 2>/dev/null); then
    log "journal unreadable; counting the pool as busy"
    echo 1
    return
  fi
  printf '%s\n' "$out" | count_busy
}

# busy is what the gate reads: in-flight requests when the engine reports
# them, and otherwise (and as well, when they are zero) the journal count.
busy() {
  local now
  now=$(in_flight)
  if [ -n "$now" ] && [ "$now" != "0" ]; then
    echo "$now"
    return
  fi
  journal_busy
}

# validate refuses a swap whose assumptions no longer hold. It runs at arm
# time and again at gate time.
validate() {
  local live head when="$1"
  [ -f "$NEW" ] || die "$when: no $NEW to deploy"
  live=$(live_version)
  [ -n "$live" ] || die "$when: /health did not answer a version"
  [ "$live" = "$PREV" ] || die "$when: live version is $live, not $PREV (another deploy landed?)"
  head=$(git -C "$REPO" rev-parse --short HEAD)
  [ "$head" = "$BUILD_SHA" ] || die "$when: HEAD $head is not the build sha $BUILD_SHA"
  grep -aq "$WANT" "$NEW" || die "$when: the new binary does not carry $WANT"
  # The gate must be able to read the pool. A live binary that logs neither
  # spelling and reports no counter would read as idle forever.
  if [ -z "$(in_flight)" ]; then
    grep -aqE 'request_completed|path=/v1/' "$BIN" ||
      die "$when: $BIN logs no request line the gate knows and reports no in_flight; refusing to guess the pool is idle"
  fi
}

# gate_open reads the pool twice, SETTLE_SECONDS apart; both reads must be
# quiet before the gate opens.
gate_open() {
  local a b
  a=$(busy)
  [ "$a" = "0" ] || return 1
  sleep "$SETTLE_SECONDS"
  b=$(busy)
  [ "$b" = "0" ]
}

selftest() {
  # The gate's pattern against synthetic journal lines, no service needed.
  local access completion websocket quiet
  access=$(printf '%s\n' 'level=INFO msg=request method=POST path=/v1/chat/completions status=200 duration_ms=12' | count_busy)
  completion=$(printf '%s\n' 'time=2026-12-26T10:00:00Z level=INFO msg=request_completed request_id=r1 route=v1/chat/completions method=POST face=chat/completions stream=true status=200 http_status=200 duration_ms=930' | count_busy)
  websocket=$(printf '%s\n' 'time=2026-12-26T10:00:00Z level=INFO msg=request_completed request_id=r2 route=v1/responses method=GET face=responses stream=true ws=true status=200 duration_ms=60000' | count_busy)
  quiet=$(printf '%s\n' \
    'time=2026-12-26T10:00:01Z level=DEBUG msg=http_request request_id=r3 route=api/admin/summary method=GET http_status=200 duration_ms=1' \
    'time=2026-12-26T10:00:02Z level=INFO msg=config_reload changed_sections=[] added_ids=[] removed_ids=[] restart_required=[]' \
    'time=2026-12-26T10:00:03Z level=INFO msg=sse_subscribe request_id=r4' | count_busy)
  echo "selftest: access=$access completion=$completion websocket=$websocket quiet=$quiet"
  [ "$access" -gt 0 ] && [ "$completion" -gt 0 ] && [ "$websocket" -gt 0 ] && [ "$quiet" -eq 0 ]
}

case "${1:-}" in
  --selftest) selftest && { log "gate patterns ok"; exit 0; } || { log "SELFTEST FAILED"; exit 1; } ;;
  --help|-h) sed -n '2,/^set -u/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
  "") ;;
  *) die "unknown argument $1 (want --selftest or --help)" ;;
esac
[ -n "$WANT" ] && [ -n "$PREV" ] && [ -n "$BUILD_SHA" ] ||
  die "WANT, PREV and BUILD_SHA are required (see --help)"

log "armed: live $PREV -> $WANT (build $BUILD_SHA, rollback ${PREV_SHA:-none})"
validate "arm"
if [ -n "$PREV_SHA" ]; then
  cp -p "$BIN" "$ROLLBACK" || die "could not take the rollback copy"
fi

DEADLINE=$(( $(date +%s) + MAX_WAIT_SECONDS ))
until gate_open; do
  if [ "$(date +%s)" -gt "$DEADLINE" ]; then
    log "TIMEOUT: the pool never went quiet; nothing was swapped"
    exit 2
  fi
  sleep "$POLL_SECONDS"
done
log "gate open: no request in flight and none completed on two reads"

# Re-validate right here: up to MAX_WAIT_MIN passed since the arm-time check.
validate "gate"

mv "$NEW" "$BIN" || die "could not swap the binary into place"
systemctl restart "$UNIT"
sleep "$RESTART_SETTLE_SECONDS"

ok=0
H="no-response"
for _ in 1 2 3 4 5 6; do
  H=$(health)
  if [ "$(printf '%s' "$H" | grep -o '"version":"[^"]*"' | cut -d'"' -f4)" = "$WANT" ]; then
    ok=1
    break
  fi
  sleep "$HEALTH_POLL_SECONDS"
done
SERVED=$(curl -s -m 5 "$PUBLIC_URL" | grep -o '<title>[^<]*</title>')
BUNDLE=$(curl -s -m 5 "$PUBLIC_URL" | grep -o 'assets/index-[A-Za-z0-9_-]*\.js' | head -1)
PUB=$(curl -s -o /dev/null -m 15 -w '%{http_code}' "$PUBLIC_URL")
PID=$(systemctl show -p MainPID --value "$UNIT")
if [ "$ok" = 1 ] && systemctl is-active -q "$UNIT"; then
  log "DEPLOYED: $H | $SERVED | $BUNDLE | public root $PUB | pid $PID"
  log "journal since restart: $(journalctl -u "$UNIT" --since "$(systemctl show -p ActiveEnterTimestamp --value "$UNIT")" --no-pager 2>/dev/null | grep -ciE 'level=ERROR|fatal|panic' || true) error lines"
  exit 0
fi

log "FAILED after the swap (health: $H) - rolling back to $PREV"
if [ -n "$PREV_SHA" ] && [ -f "$ROLLBACK" ]; then
  # Copy the rollback binary back, never move it: a second failure must
  # still find it here. Copy to a temp name and rename over the running
  # binary, as a plain cp onto it fails with "text file busy".
  if cp -p "$ROLLBACK" "$REPO/bin/hangar.rollback.restore" && mv "$REPO/bin/hangar.rollback.restore" "$BIN"; then
    systemctl restart "$UNIT"
    sleep "$RESTART_SETTLE_SECONDS"
    log "rolled back: $(health) (the rollback copy stays at $ROLLBACK)"
  else
    log "ROLLBACK FAILED: restore $ROLLBACK by hand"
  fi
else
  log "no rollback copy to restore (PREV_SHA was not given)"
fi
exit 3
