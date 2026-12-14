#!/bin/sh
# update-rehearsal.sh — exercise the panel's Update button on a throwaway
# machine. Nothing here can run on a host that has a hangar on it: the
# script refuses before it changes anything.
#
#   sh scripts/update-rehearsal.sh --old /path/hangar-old --new /path/hangar-new --yes
#   sh scripts/update-rehearsal.sh --old … --new … --bad /path/hangar-broken --yes
#   sh scripts/update-rehearsal.sh --old … --new … --api http://127.0.0.1:8787 --yes
#
# Both binaries are hangar builds of this tree (make build, or a release):
# --old is what gets installed, --new is the release it updates to. --bad is
# a "release" that answers `version` with a newer tag but cannot serve (a
# padded shell script does; one is written when the flag is left out).
#
# What it proves, in order, on a Linux box running systemd and nothing else
# of hangar:
#   1. `hangar service install` writes the main unit and the update helper,
#      and the helper's path unit is enabled and active;
#   2. the service, unprivileged and hardened, can file its update request,
#      and the panel offers the release (has_update, can_update);
#   3. the helper, root and sandboxed, runs the update: the service comes
#      back on the new binary, the status file and the panel's API say so,
#      and the admin session that asked survives the restart;
#   4. a release that cannot serve is rolled back: the previous binary is
#      back and healthy, the status says failed and rolled_back, with the
#      reason, and the helper's unit shows the failure;
#   5. a request nothing comes for (the path unit stopped) is answered as
#      never picked up, nothing stays stuck, and `hangar update` as root
#      puts the watcher back;
#   6. `hangar uninstall --purge` takes the helper and the runtime directory
#      with it.
#
# The release comes from a stand-in for the GitHub API
# (update-rehearsal-api.py, loopback only, started and stopped here) unless
# --api names one you run yourself. With --api only steps 1 to 3 run: the
# script cannot swap that server's release.
#
# It needs: root, systemd as PID 1, curl, jq, coreutils (install, sha256sum,
# sort, uname), the useradd tool, and python3 when --api is not given.
#
# It installs, starts, updates, restarts and uninstalls a system unit named
# hangar.service; it creates the hangar user if missing; it writes under
# /usr/local/bin, /etc/systemd/system, /run/hangar and /var/lib/hangar, and
# removes all of it again (the hangar user stays, as `hangar uninstall`
# leaves it). --yes says that was understood.

set -eu
# pipefail is not in every POSIX sh; enable it where it exists.
(set -o pipefail) 2>/dev/null && set -o pipefail || true

HERE="$(cd "$(dirname "$0")" && pwd)"
OLD=""; NEW=""; BAD=""; API=""; YES=0
BIN=/usr/local/bin/hangar
STATE=/var/lib/hangar
CONFIG="$STATE/config.yaml"
UNIT_DIR=/etc/systemd/system
DROPIN_DIR="$UNIT_DIR/hangar.service.d"
PORT=8080
PASSWORD="rehearsal-password-123"
TMP=""
API_PID=""
INSTALLED=0

say() { printf '%s\n' "$*"; }
step() { printf '\n>> %s\n' "$*"; }
die() { printf 'update-rehearsal: %s\n' "$*" >&2; exit 1; }
fail() { printf 'update-rehearsal: FAILED: %s\n' "$*" >&2; exit 1; }

usage() {
	cat <<'EOF'
usage: sh scripts/update-rehearsal.sh --old PATH --new PATH [--bad PATH] [--api URL] --yes

  --old PATH    the hangar build to install (answers `version` with a stable tag)
  --new PATH    the release it updates to (a newer stable tag)
  --bad PATH    a "release" that cannot serve: a newer stable tag, but it
                does not answer /health (default: a script is written)
  --api URL     a GitHub API stand-in you run yourself (loopback or https);
                steps 1 to 3 only
  --yes         this machine is throwaway: install, update, restart, uninstall

Throwaway Linux + systemd machines only. It refuses a host that already has
a hangar unit, binary or something on the panel's port.
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--old) shift; [ "$#" -gt 0 ] || die "--old needs a path"; OLD="$1" ;;
		--new) shift; [ "$#" -gt 0 ] || die "--new needs a path"; NEW="$1" ;;
		--bad) shift; [ "$#" -gt 0 ] || die "--bad needs a path"; BAD="$1" ;;
		--api) shift; [ "$#" -gt 0 ] || die "--api needs a URL"; API="${1%/}" ;;
		--yes) YES=1 ;;
		-h | --help) usage; exit 0 ;;
		*) die "unknown flag: $1 (see --help)" ;;
	esac
	shift
done

# ---- helpers ----------------------------------------------------------------

version_tag() {
	# the second word of `hangar version`: the tag, or empty
	"$1" version 2>/dev/null | awk 'NR == 1 && $1 == "hangar" { print $2 }' | grep -Ex 'v[0-9]+\.[0-9]+\.[0-9]+' || true
}

newer_than() {
	# true when $1 sorts after $2 as versions
	[ -n "$1" ] && [ -n "$2" ] && [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | tail -n 1)" = "$1" ]
}

listens() {
	# true when something answers on 127.0.0.1:$1
	curl -s -m 2 -o /dev/null "http://127.0.0.1:$1/" && return 0
	curl -s -m 2 -o /dev/null "http://127.0.0.1:$1/health" 2>/dev/null
}

free_port() {
	python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])'
}

cleanup() {
	code=$?
	trap - EXIT HUP INT TERM
	if [ "$code" -ne 0 ] && { [ -n "$TMP" ] || [ "$INSTALLED" -eq 1 ] || [ -n "$API_PID" ]; }; then
		say ""
		say "update-rehearsal: stopped at a failed check; taking everything down again"
	fi
	# best effort, in reverse order; nothing below may stop the rest
	if [ "$INSTALLED" -eq 1 ] && [ -x "$BIN" ]; then
		"$BIN" uninstall --purge >/dev/null 2>&1 || true
	fi
	if [ -f "$DROPIN_DIR/rehearsal-api.conf" ]; then
		rm -f "$DROPIN_DIR/rehearsal-api.conf"
		rmdir "$DROPIN_DIR" 2>/dev/null || true
	fi
	systemctl daemon-reload >/dev/null 2>&1 || true
	if [ -n "$API_PID" ]; then
		kill "$API_PID" >/dev/null 2>&1 || true
		wait "$API_PID" 2>/dev/null || true
	fi
	[ -n "$TMP" ] && rm -rf "$TMP"
	exit "$code"
}
trap cleanup EXIT HUP INT TERM

api_call() {
	# one admin API call with the session; empty output while the engine restarts
	curl -s -m 5 -b "$TMP/jar" "$BASE$1" 2>/dev/null || true
}

login() {
	code=$(curl -s -m 5 -c "$TMP/jar" -o /dev/null -w '%{http_code}' -X POST "$BASE/api/admin/login" \
		-H 'Content-Type: application/json' -d "{\"password\":\"$PASSWORD\"}")
	[ "$code" = "200" ] || fail "sign-in answered $code"
}

field() {
	# one field of the status reply: field .last.state
	api_call /api/admin/update | jq -r "$1" 2>/dev/null || echo ""
}

wait_health() {
	# wait_health TAG: /health answers 200 with TAG's version
	i=0
	while [ "$i" -lt 30 ]; do
		if curl -fsS -m 2 "$BASE/health" 2>/dev/null | grep -q "\"version\":\"$1\""; then
			return 0
		fi
		i=$((i + 1))
		sleep 1
	done
	fail "/health did not answer as $1 within 30s: $(curl -s -m 2 "$BASE/health" 2>&1 | head -c 200)"
}

wait_offer() {
	# wait_offer TAG: the panel offers TAG (the check reads at boot, and at
	# most once in any two minutes)
	i=0
	while [ "$i" -lt 80 ]; do
		if [ "$(field .latest)" = "$1" ] && [ "$(field .has_update)" = "true" ]; then
			return 0
		fi
		i=$((i + 1))
		sleep 3
	done
	fail "the panel never offered $1: $(api_call /api/admin/update | head -c 300)"
}

request_update() {
	# files one request; prints its id
	code=$(curl -s -m 10 -b "$TMP/jar" -o "$TMP/post.json" -w '%{http_code}' -X POST "$BASE/api/admin/update")
	[ "$code" = "202" ] || fail "POST /api/admin/update answered $code: $(head -c 300 "$TMP/post.json")"
	jq -r '.id' "$TMP/post.json"
}

wait_outcome() {
	# wait_outcome ID SECONDS: the request ID has an outcome; prints its state
	i=0
	while [ "$i" -lt "$2" ]; do
		if [ "$(field .last.id)" = "$1" ] && [ "$(field .pending)" = "false" ]; then
			field .last.state
			return 0
		fi
		i=$((i + 1))
		sleep 2
	done
	fail "request $1 had no outcome within ${2}s: $(api_call /api/admin/update | head -c 300)"
}

is_active() {
	state="$(systemctl is-active "$1" 2>/dev/null || true)"
	[ "$state" = "$2" ] || fail "$1 is $state, want $2"
}

# ---- preflight: every refusal comes before any change -----------------------

[ "$YES" -eq 1 ] || { usage; die "--yes is required (this installs, updates, restarts and uninstalls a system unit)"; }
[ -n "$OLD" ] && [ -n "$NEW" ] || { usage; die "--old and --new are required"; }
[ "$(uname -s)" = "Linux" ] || die "this needs Linux with systemd (this host is $(uname -s))"
[ -d /run/systemd/system ] || die "systemd is not running on this host (no /run/systemd/system)"
[ "$(id -u)" -eq 0 ] || die "root is required"
MISSING=""
for tool in curl jq install sha256sum sort awk grep systemctl journalctl; do
	command -v "$tool" >/dev/null 2>&1 || MISSING="$MISSING $tool"
done
command -v useradd >/dev/null 2>&1 || id hangar >/dev/null 2>&1 || MISSING="$MISSING useradd"
if [ -z "$API" ] && ! command -v python3 >/dev/null 2>&1; then
	MISSING="$MISSING python3"
fi
[ -z "$MISSING" ] || die "missing tools:$MISSING"
for b in "$OLD" "$NEW" $BAD; do
	[ -f "$b" ] && [ -x "$b" ] || die "$b is not an executable file"
done
OLD_TAG="$(version_tag "$OLD")"
NEW_TAG="$(version_tag "$NEW")"
[ -n "$OLD_TAG" ] || die "$OLD does not answer \`version\` with a stable vX.Y.Z tag"
[ -n "$NEW_TAG" ] || die "$NEW does not answer \`version\` with a stable vX.Y.Z tag"
newer_than "$NEW_TAG" "$OLD_TAG" || die "$NEW ($NEW_TAG) is not newer than --old ($OLD_TAG)"
[ -z "$API" ] || case "$API" in
	http://127.0.0.1:* | http://localhost:* | https://*) ;;
	*) die "--api must be https:// or a loopback http:// address (the updater refuses anything else)" ;;
esac
# never on a machine that has a hangar: a unit, a binary, or a listener
[ ! -e "$UNIT_DIR/hangar.service" ] || die "$UNIT_DIR/hangar.service exists: this host has a hangar install; the rehearsal never touches one"
[ ! -e "$BIN" ] || die "$BIN exists: this host has a hangar binary; the rehearsal never touches one"
systemctl cat hangar.service >/dev/null 2>&1 && die "systemd knows a hangar.service: the rehearsal never touches one"
listens "$PORT" && die "something already answers on 127.0.0.1:$PORT: the rehearsal binds the panel there"
[ -z "$API" ] || curl -fsS -m 5 -o /dev/null "$API/repos/imluckii/hangar/releases/latest" 2>/dev/null \
	|| die "--api $API does not answer the release list at /repos/imluckii/hangar/releases/latest"

say ">> plan"
say "   install     $OLD ($OLD_TAG) as $BIN, unit hangar.service, state $STATE"
say "   update to   $NEW ($NEW_TAG)"
[ -n "$BAD" ] && say "   roll back   $BAD ($(version_tag "$BAD"))"
[ -z "$API" ] && say "   releases    a loopback stand-in (scripts/update-rehearsal-api.py)"
[ -n "$API" ] && say "   releases    $API (yours; steps 1 to 3 only)"
say "   then        uninstall --purge"

# ---- the release source -------------------------------------------------------

if [ -z "$API" ]; then
	TMP="$(mktemp -d "${TMPDIR:-/tmp}/hangar-rehearsal.XXXXXX")"
	API_PORT="$(free_port)"
	API="http://127.0.0.1:$API_PORT"
	mkdir "$TMP/rel"
	say "$NEW_TAG" >"$TMP/rel/tag"
	cp "$NEW" "$TMP/rel/binary"
	python3 "$HERE/update-rehearsal-api.py" --dir "$TMP/rel" --addr "127.0.0.1:$API_PORT" --repo imluckii/hangar 2>"$TMP/api.log" &
	API_PID=$!
	i=0
	while [ "$i" -lt 20 ]; do
		curl -fsS -m 2 -o /dev/null "$API/repos/imluckii/hangar/releases/latest" 2>/dev/null && break
		i=$((i + 1))
		sleep 1
	done
	[ "$i" -lt 20 ] || fail "the API stand-in did not come up: $(tail -n 5 "$TMP/api.log")"
else
	TMP="$(mktemp -d "${TMPDIR:-/tmp}/hangar-rehearsal.XXXXXX")"
fi
BASE="http://127.0.0.1:$PORT"

# ---- 1. install -----------------------------------------------------------------

step "1. install $OLD_TAG as a systemd service, with the update helper"
install -m 0755 "$OLD" "$BIN"
# the service reads the release list from the same stand-in as the helper
mkdir -p "$DROPIN_DIR"
printf '[Service]\nEnvironment=HANGAR_API=%s\n' "$API" >"$DROPIN_DIR/rehearsal-api.conf"
INSTALLED=1
if ! HANGAR_API="$API" "$BIN" service install --config "$CONFIG" >"$TMP/install.log" 2>&1; then
	tail -n 8 "$TMP/install.log" >&2
	fail "`hangar service install` did not finish"
fi
for f in hangar.service hangar-update.path hangar-update.service; do
	[ -f "$UNIT_DIR/$f" ] || fail "$UNIT_DIR/$f was not written"
done
grep -q '^RuntimeDirectory=hangar$' "$UNIT_DIR/hangar.service" || fail "the main unit lacks RuntimeDirectory=hangar"
grep -q "^Environment=HANGAR_API=$API\$" "$UNIT_DIR/hangar-update.service" || fail "the helper is not pinned to the API the service reads"
grep -q '^ProtectSystem=strict$' "$UNIT_DIR/hangar-update.service" || fail "the helper unit is not sandboxed"
is_active hangar-update.path active
[ "$(systemctl is-enabled hangar-update.path 2>/dev/null || true)" = "enabled" ] || fail "hangar-update.path is not enabled"
[ -d /run/hangar ] || fail "/run/hangar was not created for the service"
[ "$(stat -c %U /run/hangar)" = "hangar" ] || fail "/run/hangar is not the service user's"
wait_health "$OLD_TAG"
say "   unit, helper and runtime directory in place; /health answers $OLD_TAG"

# ---- 2. the panel offers the release ---------------------------------------------

step "2. the panel offers $NEW_TAG"
code=$(curl -s -m 5 -o /dev/null -w '%{http_code}' -c "$TMP/jar" -X POST "$BASE/api/admin/password" \
	-H 'Content-Type: application/json' -d "{\"password\":\"$PASSWORD\"}")
[ "$code" = "201" ] || fail "setting the admin password answered $code"
wait_offer "$NEW_TAG"
[ "$(field .can_update)" = "true" ] || fail "the panel says it cannot update from here: $(field .cant_update)"
[ "$(field .pending)" = "false" ] || fail "nothing was requested, yet something is pending"
say "   has_update, can_update; the service can write its request flag"

# ---- 3. update -------------------------------------------------------------------------

step "3. ask for the update"
ID="$(request_update)"
say "   request $ID"
i=0
while [ "$i" -lt 15 ]; do
	[ "$(field .pending_state)" = "requested" ] && break
	[ "$(field .pending_state)" = "running" ] && break
	i=$((i + 1))
	sleep 1
done
STATE_OUT="$(wait_outcome "$ID" 120)"
[ "$STATE_OUT" = "done" ] || fail "the update ended $STATE_OUT: $(field .last.error)"
[ "$(version_tag "$BIN")" = "$NEW_TAG" ] || fail "$BIN is $(version_tag "$BIN") on disk, want $NEW_TAG"
wait_health "$NEW_TAG"
[ "$(field .last.version)" = "$NEW_TAG" ] || fail "the status says /health is $(field .last.version)"
[ "$(field .has_update)" = "false" ] || fail "the panel still offers an update"
[ "$(field .current)" = "$NEW_TAG" ] || fail "the panel reads itself as $(field .current), want $NEW_TAG"
[ ! -e /run/hangar/update-request ] || fail "the request flag was not consumed"
[ -d /run/hangar ] || fail "/run/hangar did not survive the restart"
grep -q "\"state\":\"$STATE_OUT\"" "$STATE/update-status.json" || fail "the status file does not say $STATE_OUT"
# the admin session that asked is still the one answering (a restart ends every other)
code=$(curl -s -m 5 -b "$TMP/jar" -o /dev/null -w '%{http_code}' "$BASE/api/admin/summary")
[ "$code" = "200" ] || fail "the session that asked did not survive the update's restart (HTTP $code)"
is_active hangar.service active
is_active hangar-update.path active
say "   swapped, restarted, healthy on $NEW_TAG; status done; the session survived"

if [ -z "$API_PID" ]; then
	say ""
	say ">> steps 4 to 6 need the bundled stand-in (a release the script can swap); --api was given, so they are skipped"
	exit 0
fi

# ---- 4. rollback ---------------------------------------------------------------------------

step "4. a release that cannot serve is rolled back"
if [ -n "$BAD" ]; then
	BAD_TAG="$(version_tag "$BAD")"
else
	# a script that passes the updater's `version` check and then serves nothing
	BAD_TAG="$(printf '%s\n' "$NEW_TAG" | awk -F. '{ sub(/^v/, "", $1); printf "v%s.%s.%d\n", $1, $2, $3 + 1 }')"
	# over the updater's 1 MiB floor for a release binary
	{
		printf '#!/bin/sh\n# '
		head -c 1200000 /dev/zero | tr '\0' 'x'
		printf '\necho "hangar %s (commit rehearsal, built now)"\n' "$BAD_TAG"
	} >"$TMP/bad"
	chmod 0755 "$TMP/bad"
	BAD="$TMP/bad"
fi
[ "$(version_tag "$BAD")" = "$BAD_TAG" ] || die "--bad does not answer \`version\` with $BAD_TAG"
newer_than "$BAD_TAG" "$NEW_TAG" || die "--bad ($BAD_TAG) is not newer than --new ($NEW_TAG)"
say "$BAD_TAG" >"$TMP/rel/tag"
cp "$BAD" "$TMP/rel/binary"
# a published release is read at the next check: forget the cached answer
rm -f "$STATE/data/update-check.json"
systemctl restart hangar.service
wait_health "$NEW_TAG"
login
wait_offer "$BAD_TAG"
ID="$(request_update)"
say "   request $ID"
STATE_OUT="$(wait_outcome "$ID" 150)"
[ "$STATE_OUT" = "failed" ] || fail "a release that cannot serve ended $STATE_OUT"
[ "$(field .last.rolled_back)" = "true" ] || fail "the status does not say rolled_back"
[ "$(field .last.version)" = "$NEW_TAG" ] || fail "/health answers $(field .last.version), want the previous $NEW_TAG"
[ -n "$(field .last.error)" ] || fail "the failure carries no reason"
[ "$(version_tag "$BIN")" = "$NEW_TAG" ] || fail "$BIN is $(version_tag "$BIN") on disk, want the previous one back"
wait_health "$NEW_TAG"
is_active hangar.service active
is_active hangar-update.path active
[ "$(systemctl show hangar-update.service -p Result --value)" = "exit-code" ] || fail "the helper's unit does not show the failure"
say "   restored $NEW_TAG, healthy again; status failed, rolled back: $(field .last.error | head -c 120)"

# ---- 5. a request nothing comes for ----------------------------------------------------------

step "5. with the watcher stopped, the request is answered as never picked up"
systemctl stop hangar-update.path
ID="$(request_update)"
say "   request $ID"
sleep 3
[ "$(field .pending_state)" = "requested" ] || fail "a fresh request is $(field .pending_state), want requested"
[ -e /run/hangar/update-request ] || fail "the request flag is not there while it waits"
STATE_OUT="$(wait_outcome "$ID" 90)"
[ "$STATE_OUT" = "failed" ] || fail "an unanswered request ended $STATE_OUT"
case "$(field .last.error)" in
	"Nothing started the update."*) ;;
	*) fail "the reason does not say nothing started the update: $(field .last.error)" ;;
esac
[ ! -e /run/hangar/update-request ] || fail "the stale flag was not taken away"
# nothing is stuck: the next request is accepted again
request_update >/dev/null
# and `hangar update` as root takes the flag away and puts the watcher back;
# the good release is published again so the manual run has nothing to do
say "$NEW_TAG" >"$TMP/rel/tag"
cp "$NEW" "$TMP/rel/binary"
HANGAR_API="$API" "$BIN" update >"$TMP/manual.log" 2>&1 || fail "\`hangar update\` failed: $(tail -n 3 "$TMP/manual.log")"
is_active hangar-update.path active
[ "$(systemctl is-enabled hangar-update.path 2>/dev/null || true)" = "enabled" ] || fail "hangar-update.path is not enabled after \`hangar update\`"
[ ! -e /run/hangar/update-request ] || fail "\`hangar update\` left the request flag behind"
say "   answered, flag dropped, watcher back"

# ---- 6. uninstall --------------------------------------------------------------------------------

step "6. uninstall takes the helper with it"
"$BIN" uninstall --purge >/dev/null
INSTALLED=0
for f in hangar.service hangar-update.path hangar-update.service; do
	[ ! -e "$UNIT_DIR/$f" ] || fail "$f survived the uninstall"
done
[ ! -e /run/hangar ] || fail "/run/hangar survived the uninstall"
[ ! -e "$BIN" ] || fail "the binary survived the uninstall"
systemctl daemon-reload
say "   units, helper, runtime directory and binary gone"

say ""
say "update-rehearsal: all steps passed on $(hostname 2>/dev/null || echo this machine), systemd $(systemctl --version | head -n 1)"
