#!/bin/sh
# hangar installer — one command, safe to re-run.
#
#   sh install.sh --version v1.1.0          # a named, checksum-verified release
#   sh install.sh                           # the latest release
#   sh install.sh --version v1.1.0 --dry-run
#   sh install.sh --from-source --version v1.1.0
#
# Release installs require: Linux with systemd, POSIX sh, curl, jq,
# sha256sum, and root (or sudo). Source installs additionally require git,
# make, npm, Node ^20.19 || >=22.12 and Go 1.27+ (resolved through the
# module's own toolchain, honoring GOTOOLCHAIN).
#
# The installer never falls back to a source build on its own: --from-source
# is the only way to build. With --version it builds that clean tag; without
# it, the repository's default branch.
# Source installs with a custom HANGAR_DIR must use a system path (not /root
# or /home) that the hardened unit can serve; service install rejects home
# paths and group/world-writable state directories with a specific error.
#
# What it does:
#   1. resolves the release through the GitHub API (GITHUB_TOKEN for a
#      private repo, anonymous for a public one) and downloads the binary
#      and sha256sums by their API asset URLs over HTTPS/TLS 1.2+
#   2. requires the release's SHA-256 to match before touching the machine
#   3. installs the binary to /usr/local/bin/hangar (the previous one is
#      kept beside it)
#   4. provisions the dedicated hangar user, a 0700 state dir, a 0600 config
#      bound to 127.0.0.1 and the hardened systemd unit, through
#      `hangar service install` (the single unit renderer)
#   5. starts or restarts the unit and waits for /health
#   6. prints the SSH tunnel and the next steps in plain words
#
# Existing config.yaml is never rewritten or truncated. An existing unit is
# preserved unless FORCE=1, which backs it up and says so first.
#
# Environment overrides:
#   HANGAR_REPO       GitHub repo slug         (default imluckii/hangar)
#   HANGAR_API        GitHub API base URL      (default https://api.github.com)
#   HANGAR_BIN_DIR    binary install dir       (default /usr/local/bin)
#   HANGAR_DIR        config + data directory  (default /var/lib/hangar)
#   HANGAR_PORT       listen port              (default 8080)
#   HANGAR_UNIT_PATH  unit file to write       (default /etc/systemd/system/hangar.service)
#   HANGAR_CACERT     extra CA bundle for curl (tests, private mirrors)
#   HANGAR_HEALTH_URL health URL override     (status/update; also honored here)
#   GITHUB_TOKEN      token with Contents read (while the repo is private)
#   FORCE=1           replace an existing unit (backed up first); never YAML

set -eu
# pipefail is not in every POSIX sh (older dash); enable it when supported.
(set -o pipefail) 2>/dev/null && set -o pipefail || true

REPO="${HANGAR_REPO:-imluckii/hangar}"
API="${HANGAR_API:-https://api.github.com}"
API="${API%/}"
BIN_DIR="${HANGAR_BIN_DIR:-/usr/local/bin}"
HANGAR_DIR="${HANGAR_DIR:-/var/lib/hangar}"
PORT="${HANGAR_PORT:-8080}"
UNIT_PATH="${HANGAR_UNIT_PATH:-/etc/systemd/system/hangar.service}"
CACERT="${HANGAR_CACERT:-}"
DRY_RUN=0
FROM_SOURCE=0
WANT_TAG=""
TAG=""
LAST_CODE=""
LAST_ERR=""

say() { printf '%s\n' "$*"; }
die() { printf 'hangar install: error: %s\n' "$*" >&2; exit 1; }

usage() {
  cat <<'EOF'
hangar installer

usage:
  sh install.sh [--version vX.Y.Z] [--dry-run] [--from-source]
  sh -s -- [--version vX.Y.Z] [--dry-run] [--from-source]

flags:
  --version TAG   install that exact release (recommended, reproducible)
  --dry-run       resolve and verify the release, print the plan, change nothing
  --from-source   build from source instead of downloading (explicit opt-in)
  -h, --help      this text (works when piped: sh -s -- --help)

release installs need Linux with systemd, sh, curl, jq, sha256sum and
root/sudo. source builds also need git, make, npm, Node ^20.19 || >=22.12
and Go 1.27+.

environment:
  HANGAR_REPO, HANGAR_API, HANGAR_BIN_DIR, HANGAR_DIR, HANGAR_PORT,
  HANGAR_UNIT_PATH, HANGAR_CACERT, HANGAR_HEALTH_URL, GITHUB_TOKEN,
  FORCE=1 (unit only)
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --version)
      shift
      [ "$#" -gt 0 ] || die "--version needs a tag (e.g. --version v1.1.0)"
      WANT_TAG="$1"
      ;;
    --version=*)
      WANT_TAG="${1#*=}"
      ;;
    --dry-run) DRY_RUN=1 ;;
    --from-source) FROM_SOURCE=1 ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown flag: $1 (see --help)" ;;
  esac
  shift
done

# A tag is either missing (latest) or a stable vX.Y.Z. Anything else is an
# untagged or overridden build with an undiscoverable release name (REL-06).
case "$WANT_TAG" in
  "") ;;
  v*.*.*)
    printf '%s' "$WANT_TAG" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' \
      || die "--version $WANT_TAG is not a stable vX.Y.Z tag"
    ;;
  *) die "--version $WANT_TAG is not a stable vX.Y.Z tag" ;;
esac

# --- platform + prerequisites, stated before any download -------------------
[ "$(uname -s)" = "Linux" ] || die "hangar installs a Linux systemd service; this host is $(uname -s). Release binaries are linux/amd64 and linux/arm64; use --from-source on a Linux systemd box."
case "$(uname -m)" in
  x86_64|amd64)  ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) die "unsupported architecture: $(uname -m) (release builds exist for x86_64 and aarch64)" ;;
esac

case "$PORT" in
  ''|*[!0-9]*) die "HANGAR_PORT must be numeric (got $PORT)" ;;
esac
[ "$PORT" -ge 1 ] && [ "$PORT" -le 65535 ] || die "HANGAR_PORT must be 1-65535 (got $PORT)"

if [ "$FROM_SOURCE" -eq 0 ]; then
  MISSING=""
  for tool in curl jq sha256sum; do
    command -v "$tool" >/dev/null 2>&1 || MISSING="$MISSING $tool"
  done
  if [ -n "$MISSING" ]; then
    say "hangar install needs these tools before it can start:"
    for m in $MISSING; do say "  - $m"; done
    say "install them (on Debian/Ubuntu: apt install curl jq coreutils) and re-run"
    die "missing required tools:$MISSING"
  fi
fi

HAVE_SYSTEMD=0
[ -d /run/systemd/system ] && HAVE_SYSTEMD=1
IS_ROOT=0
[ "$(id -u)" -eq 0 ] && IS_ROOT=1
HAVE_SUDO=0
command -v sudo >/dev/null 2>&1 && HAVE_SUDO=1
if [ "$DRY_RUN" -eq 0 ]; then
  [ "$HAVE_SYSTEMD" -eq 1 ] || die "systemd is required (no /run/systemd/system); hangar's service unit cannot be managed here"
  if [ "$IS_ROOT" -eq 0 ] && [ "$HAVE_SUDO" -eq 0 ]; then
    die "root or sudo is required to install the binary and the systemd unit"
  fi
fi
say ">> detected: linux/$ARCH, systemd: $([ "$HAVE_SYSTEMD" -eq 1 ] && echo yes || echo no), root: $([ "$IS_ROOT" -eq 1 ] && echo yes || echo no)"

run_as_root() {
  if [ "$IS_ROOT" -eq 1 ]; then
    "$@"
  elif [ "$HAVE_SUDO" -eq 1 ]; then
    sudo "$@"
  else
    die "need root for this step — re-run as root or install sudo"
  fi
}

AUTH_HEADER=""
if [ -n "${GITHUB_TOKEN:-}" ]; then
  AUTH_HEADER="Authorization: Bearer $GITHUB_TOKEN"
fi

TMP="$(mktemp -d "${TMPDIR:-/tmp}/hangar-install.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT
HDR="$TMP/headers"
BODY_ERR="$TMP/curl.err"

# http_get URL ACCEPT OUTFILE — HTTPS only, TLS 1.2+, auth only to the API
# origin, redirects followed with curl's own cross-host credential stripping.
# Sets LAST_CODE; returns curl's exit status on transport failure.
http_get() {
  url="$1"; accept="$2"; out="$3"
  : > "$HDR"; : > "$BODY_ERR"
  set -- --proto '=https' --tlsv1.2 -sS -L --max-time 90 -D "$HDR" -o "$out" -w '%{http_code}' -H "Accept: $accept"
  [ -n "$AUTH_HEADER" ] && set -- "$@" -H "$AUTH_HEADER"
  [ -n "$CACERT" ] && set -- "$@" --cacert "$CACERT"
  if code=$(curl "$@" "$url" 2>"$BODY_ERR"); then
    LAST_CODE="$code"
    return 0
  else
    rc=$?
    LAST_CODE="000"
    LAST_ERR="$(cat "$BODY_ERR" 2>/dev/null || true)"
    return "$rc"
  fi
}

rate_limited() {
  grep -qi '^x-ratelimit-remaining: *0' "$HDR" 2>/dev/null && return 0
  grep -qi '^retry-after:' "$HDR" 2>/dev/null && return 0
  return 1
}

explain_http() {
  code="$1"; what="$2"
  case "$code" in
    401)
      die "$what: 401 — a credential is required; export GITHUB_TOKEN with Contents read for $REPO" ;;
    403)
      if rate_limited; then
        die "$what: 403 — GitHub rate limit reached; wait for the limit to reset and retry"
      fi
      die "$what: 403 — permission denied; GITHUB_TOKEN needs Contents read for $REPO" ;;
    404)
      die "$what: 404 — repository $REPO or the release is missing, private, or misnamed; for a private repo export GITHUB_TOKEN with Contents read" ;;
    429)
      die "$what: 429 — GitHub rate limit reached; wait for the limit to reset and retry" ;;
    *)
      die "$what: answered HTTP $code" ;;
  esac
}

transport_error() {
  rc="$1"; what="$2"
  case "$rc" in
    6|7) die "$what: cannot reach $API ($LAST_ERR) — check the URL, DNS and network" ;;
    28) die "$what: timed out talking to $API" ;;
    60|77) die "$what: TLS verification failed ($LAST_ERR) — install ca-certificates or set HANGAR_CACERT" ;;
    *) die "$what: curl failed (exit $rc: $LAST_ERR)" ;;
  esac
}

fetch_ok() {
  url="$1"; accept="$2"; out="$3"; what="$4"
  if http_get "$url" "$accept" "$out"; then
    :
  else
    transport_error "$?" "$what"
  fi
  [ "$LAST_CODE" = "200" ] || explain_http "$LAST_CODE" "$what"
}

asset_url() {
  jq -r --arg n "$1" '[.assets[] | select(.name == $n) | .url] | .[0] // empty' "$TMP/release.json"
}

# --- 1. release metadata -----------------------------------------------------
resolve_release() {
  if [ -n "$WANT_TAG" ]; then
    url="$API/repos/$REPO/releases/tags/$WANT_TAG"
    what="release $WANT_TAG"
  else
    url="$API/repos/$REPO/releases/latest"
    what="latest release"
  fi
  say ">> checking $REPO for the $what"
  fetch_ok "$url" "application/vnd.github+json" "$TMP/release.json" "$what metadata"
  TAG="$(jq -r '.tag_name // empty' "$TMP/release.json")"
  [ -n "$TAG" ] || die "$what metadata has no tag_name"
  case "$TAG" in
    v*.*.*) ;;
    *) die "release tag $TAG is not a stable vX.Y.Z tag — refusing to install an untagged build" ;;
  esac
  printf '%s' "$TAG" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' \
    || die "release tag $TAG is not a stable vX.Y.Z tag — refusing to install an untagged build"
  if [ -n "$WANT_TAG" ] && [ "$TAG" != "$WANT_TAG" ]; then
    die "the API returned release $TAG for requested $WANT_TAG"
  fi
  say "   release: $TAG"
}

# --- 2. download + verify ----------------------------------------------------
download_release_assets() {
  ASSET="hangar_${TAG}_linux_${ARCH}"
  SUMS_URL="$(asset_url sha256sums)"
  [ -n "$SUMS_URL" ] || die "release $TAG has no sha256sums asset — refusing to install an unverified binary"
  BIN_URL="$(asset_url "$ASSET")"
  [ -n "$BIN_URL" ] || die "release $TAG has no asset named $ASSET — publish it with \`make release\`"

  case "$SUMS_URL" in
    "$API"/repos/"$REPO"/releases/assets/*) ;;
    *) die "sha256sums URL $SUMS_URL is not on the configured API origin $API — refusing it" ;;
  esac
  case "$BIN_URL" in
    "$API"/repos/"$REPO"/releases/assets/*) ;;
    *) die "binary URL $BIN_URL is not on the configured API origin $API — refusing it" ;;
  esac

  say ">> fetching sha256sums"
  fetch_ok "$SUMS_URL" "application/octet-stream" "$TMP/sha256sums" "sha256sums asset"
  count="$(awk -v n="$ASSET" '$2 == n {c++} END {print c+0}' "$TMP/sha256sums")"
  [ "$count" = "1" ] || die "sha256sums has $count entries for $ASSET (want exactly 1)"
  WANT_SUM="$(awk -v n="$ASSET" '$2 == n {print $1}' "$TMP/sha256sums")"
  printf '%s' "$WANT_SUM" | grep -Eq '^[0-9a-fA-F]{64}$' \
    || die "sha256sums has an invalid digest for $ASSET"

  say ">> downloading $ASSET"
  fetch_ok "$BIN_URL" "application/octet-stream" "$TMP/binary" "$ASSET"
  SIZE="$(wc -c < "$TMP/binary" | tr -d ' ')"
  [ "$SIZE" -gt 1000000 ] || die "$ASSET is only $SIZE bytes — not a plausible binary"

  WANT_SUM="$(printf '%s' "$WANT_SUM" | tr 'A-F' 'a-f')"
  GOT_SUM="$(sha256sum "$TMP/binary" | cut -d' ' -f1)"
  [ "$GOT_SUM" = "$WANT_SUM" ] || die "checksum mismatch for $ASSET — keeping this machine clean"
  say ">> checksum ok ($SIZE bytes)"
  BINARY_SRC="$TMP/binary"
}

# --- source build (explicit opt-in only) ------------------------------------
node_ok() {
  v="$(node -v 2>/dev/null | sed 's/^v//')"
  [ -n "$v" ] || return 1
  major="$(printf '%s' "$v" | cut -d. -f1)"
  minor="$(printf '%s' "$v" | cut -d. -f2)"
  case "$major" in ''|*[!0-9]*) return 1 ;; esac
  case "$minor" in ''|*[!0-9]*) minor=0 ;; esac
  [ "$major" -eq 20 ] && [ "$minor" -ge 19 ] && return 0
  [ "$major" -gt 22 ] && return 0
  [ "$major" -eq 22 ] && [ "$minor" -ge 12 ] && return 0
  return 1
}

check_source_tools() {
  MISSING=""
  for tool in git make npm node; do
    command -v "$tool" >/dev/null 2>&1 || MISSING="$MISSING $tool"
  done
  if [ -n "$MISSING" ]; then
    say "!! cannot build from source — missing:$MISSING"
    die "install the tools above or download a release instead"
  fi
  node_ok || die "Node ^20.19 || >=22.12 is required (found $(node -v 2>/dev/null || echo none)) — Vite builds the panel"
  command -v go >/dev/null 2>&1 || die "Go 1.27+ is required to build from source (install go and re-run)"
}

check_go_version() {
  GOVERSION="$(cd "$TMP/src" && go env GOVERSION 2>/dev/null || true)"
  [ -n "$GOVERSION" ] || die "could not resolve the Go toolchain inside the checkout (set GOTOOLCHAIN=auto and retry)"
  gv="${GOVERSION#go}"
  major="${gv%%.*}"
  minor="${gv#*.}"; minor="${minor%%.*}"
  case "$major" in ''|*[!0-9]*) die "unexpected Go version $GOVERSION (need 1.27+)" ;; esac
  case "$minor" in ''|*[!0-9]*) minor=0 ;; esac
  if [ "$major" -gt 1 ] || { [ "$major" -eq 1 ] && [ "$minor" -ge 27 ]; }; then
    say "   go toolchain: $GOVERSION"
  else
    die "Go 1.27+ is required (go env GOVERSION reported $GOVERSION)"
  fi
}

build_from_source() {
  check_source_tools
  say ">> cloning $REPO (clean ref) and building from source"
  if [ -n "$WANT_TAG" ]; then
    CLONE_REF="$WANT_TAG"
  else
    CLONE_REF=""
  fi
  CLONE_URL="https://github.com/$REPO.git"
  if [ -n "${GITHUB_TOKEN:-}" ]; then
    CLONE_URL="https://x-access-token:${GITHUB_TOKEN}@github.com/$REPO.git"
  fi
  if [ -n "$CLONE_REF" ]; then
    git clone -q --depth 1 --branch "$CLONE_REF" "$CLONE_URL" "$TMP/src" \
      || die "clone of $CLONE_REF failed — is $REPO accessible with the supplied credential?"
  else
    git clone -q --depth 1 "$CLONE_URL" "$TMP/src" \
      || die "clone failed — is $REPO public or GITHUB_TOKEN valid?"
  fi
  check_go_version
  if [ "$DRY_RUN" -eq 1 ]; then
    BINARY_SRC=""
    return 0
  fi
  ( cd "$TMP/src" && make build ) || die "build failed — report it at https://github.com/$REPO/issues"
  cp "$TMP/src/hangar" "$TMP/binary"
  BINARY_SRC="$TMP/binary"
  say ">> built from source: $(cd "$TMP/src" && git describe --tags --always 2>/dev/null || echo "$TAG")"
}

# --- 3. obtain the binary (metadata/asset failures exit before writes) ------
if [ "$FROM_SOURCE" -eq 1 ]; then
  build_from_source
else
  resolve_release
  download_release_assets
fi

DEST="$BIN_DIR/hangar"
CONFIG="$HANGAR_DIR/config.yaml"
UNIT_NAME="$(basename "$UNIT_PATH")"

# --- 4. dry run --------------------------------------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
  say ""
  say "dry run — this is what a real install would do:"
  say "  architecture : linux/$ARCH"
  say "  release tag  : ${TAG:-<built from source>}"
  say "  binary       : $DEST (previous kept beside it)"
  say "  config + data: $HANGAR_DIR (bind 127.0.0.1:$PORT)"
  say "  service user : hangar:hangar (unprivileged)"
  say "  systemd unit : $UNIT_PATH (rendered by hangar service install)"
  say "  update helper: hangar-update.path + hangar-update.service (the panel's Update button)"
  say "  then         : enable + start, wait for /health, print the ssh tunnel"
  exit 0
fi

# --- 5. binary ---------------------------------------------------------------
say ">> installing the binary to $DEST"
SAY_OLD="$DEST.hangar-prev"
run_as_root mkdir -p "$BIN_DIR"
run_as_root install -m 0755 "$BINARY_SRC" "$DEST.new"
if [ -f "$DEST" ]; then
  run_as_root cp -p "$DEST" "$SAY_OLD"
fi
run_as_root mv -f "$DEST.new" "$DEST"
"$DEST" version || true
if [ -f "$SAY_OLD" ]; then
  say "   previous binary kept at $SAY_OLD"
fi

# --- 6. unprivileged service (the one unit renderer) ------------------------
CONFIG_EXISTED=0
if run_as_root test -f "$CONFIG"; then
  CONFIG_EXISTED=1
fi

say ">> provisioning the unprivileged service (user hangar:hangar)"
set -- service install --config "$CONFIG" --exec "$DEST" --unit-path "$UNIT_PATH"
if [ "${FORCE:-0}" = "1" ]; then
  set -- "$@" --force
fi
run_as_root env HANGAR_PORT="$PORT" "$DEST" "$@"

say ""
say ">> what changed on this machine:"
if [ -f "$SAY_OLD" ]; then
  say "   binary   $DEST (previous kept at $SAY_OLD)"
else
  say "   binary   $DEST"
fi
if [ "$CONFIG_EXISTED" -eq 1 ]; then
  say "   config   $CONFIG — preserved untouched"
else
  say "   config   $CONFIG — created with bind 127.0.0.1:$PORT"
fi
if [ "${FORCE:-0}" = "1" ]; then
  say "   unit     $UNIT_PATH — written (an existing unit was backed up beside it)"
else
  say "   unit     $UNIT_PATH — preserved unless FORCE=1"
fi
say "   service  $UNIT_NAME — started/restarted"
say "   updates  hangar-update.path + hangar-update.service: the panel's Update button"

# --- 7. health + next steps in plain words ----------------------------------
HEALTH_URL=""
if [ -n "${HANGAR_HEALTH_URL:-}" ]; then
  if ! HEALTH_URL="$(run_as_root env HANGAR_HEALTH_URL="$HANGAR_HEALTH_URL" "$DEST" status --health-url-only --config "$CONFIG" 2>"$TMP/status.err")"; then
    die "cannot derive the health URL from $CONFIG: $(head -n 1 "$TMP/status.err" 2>/dev/null || true)"
  fi
elif ! HEALTH_URL="$(run_as_root "$DEST" status --health-url-only --config "$CONFIG" 2>"$TMP/status.err")"; then
  die "cannot derive the health URL from $CONFIG: $(head -n 1 "$TMP/status.err" 2>/dev/null || true)"
fi
[ -n "$HEALTH_URL" ] || die "cannot derive the health URL from $CONFIG (empty answer)"
say ">> waiting for $HEALTH_URL"
i=0
healthy=0
while [ "$i" -lt 15 ]; do
  if curl -fsS -o /dev/null "$HEALTH_URL" 2>/dev/null; then
    healthy=1
    break
  fi
  i=$((i + 1))
  sleep 1
done
if [ "$healthy" -ne 1 ]; then
  die "$HEALTH_URL did not answer within 15s — unit $UNIT_NAME; check: journalctl -u $UNIT_NAME -n 50"
fi
say "   healthy"

BASE="${HEALTH_URL#http://}"; BASE="${BASE#https://}"; BASE="${BASE%/health}"
HOSTPART="${BASE%:*}"
PORTPART="${BASE##*:}"
TUNNEL="127.0.0.1:$PORTPART"
SSH_USER="${SUDO_USER:-}"
if [ -z "$SSH_USER" ]; then
  SSH_USER="$(id -un 2>/dev/null || echo user)"
fi
SERVER_HOST="$(hostname 2>/dev/null || echo localhost)"

say ""
say "hangar is installed and running.  Next:"
say ""
case "$HOSTPART" in
  127.0.0.1|localhost|"[::1]"|"::1")
    say "  from your laptop, open a tunnel:"
    say "    ssh -N -L 8080:$TUNNEL $SSH_USER@$SERVER_HOST"
    say "  then open:  http://127.0.0.1:8080"
    say "  (on this machine: http://127.0.0.1:$PORTPART)"
    ;;
  *)
    say "  panel:  http://$BASE"
    ;;
esac
say ""
say "  1. set the admin password on the first screen."
say "  2. add a provider account:"
say "       sudo -u hangar -H $DEST login --config $CONFIG <provider>"
say "     or panel -> Accounts -> Add account."
say "  3. create a consumer key, then run the first client call."
say "  4. for remote access beyond the tunnel, put an authenticated TLS"
say "     reverse proxy in front of 127.0.0.1:$PORTPART."
say ""
say "  status: hangar status    logs: hangar logs 50    update: hangar update (or the panel's Update button)"
