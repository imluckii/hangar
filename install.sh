#!/bin/sh
# hangar installer — one command, safe to re-run.
#
#   curl -fsSL https://<any-hangar-host>/install.sh | sh
#   curl -fsSL https://raw.githubusercontent.com/imluckii/hangar/main/install.sh | sh
#
# What it does (each step printed as it happens):
#   1. detects the CPU architecture (x86_64 -> amd64, aarch64 -> arm64)
#      and whether systemd is running
#   2. fetches the newest release binary from GitHub releases
#   3. no release there yet? says so plainly and builds from source
#      instead — provided go (>= 1.22), git and npm are installed;
#      otherwise prints exactly what is missing and stops
#   4. installs the binary to /usr/local/bin/hangar
#   5. seeds /var/lib/hangar/config.yaml (port HANGAR_PORT, default 8080),
#      writes a minimal systemd unit, enables + starts it
#   6. prints what to do next, in plain words
#
# Re-run safe: an existing config.yaml or unit is never touched unless
# FORCE=1 is set.
#
# Environment overrides:
#   HANGAR_REPO       GitHub repo slug         (default imluckii/hangar)
#   HANGAR_API        GitHub API base URL      (default https://api.github.com)
#   HANGAR_DL         download base URL        (default https://github.com)
#   HANGAR_BIN_DIR    binary install dir       (default /usr/local/bin)
#   HANGAR_DIR        config + data directory  (default /var/lib/hangar)
#   HANGAR_PORT       listen port              (default 8080)
#   HANGAR_UNIT_PATH  unit file to write       (default /etc/systemd/system/hangar.service)
#   GITHUB_TOKEN      token with repo read     (while the repo is private)
#   FORCE=1           replace an existing unit or config
#   --dry-run         print the plan, touch nothing

set -eu
# pipefail is not in every POSIX sh (older dash); enable it when supported.
(set -o pipefail) 2>/dev/null && set -o pipefail || true

REPO="${HANGAR_REPO:-imluckii/hangar}"
API="${HANGAR_API:-https://api.github.com}"
DL="${HANGAR_DL:-https://github.com}"
BIN_DIR="${HANGAR_BIN_DIR:-/usr/local/bin}"
HANGAR_DIR="${HANGAR_DIR:-/var/lib/hangar}"
PORT="${HANGAR_PORT:-8080}"
UNIT_PATH="${HANGAR_UNIT_PATH:-/etc/systemd/system/hangar.service}"
DRY_RUN=0

say() { printf '%s\n' "$*"; }
die() { printf 'hangar install: error: %s\n' "$*" >&2; exit 1; }

usage() { sed -n '2,40p' "$0" 2>/dev/null || say "see the script header for usage"; }

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown flag: $1 (supported: --dry-run)" ;;
  esac
  shift
done

# --- 1. architecture + systemd + curl --------------------------------------
case "$(uname -m)" in
  x86_64|amd64)   ARCH=amd64 ;;
  aarch64|arm64)  ARCH=arm64 ;;
  *) die "unsupported architecture: $(uname -m) (release builds exist for x86_64 and aarch64)" ;;
esac
HAVE_SYSTEMD=0
if [ -d /run/systemd/system ]; then HAVE_SYSTEMD=1; fi
command -v curl >/dev/null 2>&1 || die "curl is required (apt install curl)"
say ">> detected: linux/$ARCH, systemd: $([ "$HAVE_SYSTEMD" -eq 1 ] && echo yes || echo no)"

# --- privilege helper (binary + unit need root) -----------------------------
run_as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  elif command -v sudo >/dev/null 2>&1; then
    sudo "$@"
  else
    die "need root for this step — re-run as root or install sudo"
  fi
}

# --- 2. newest release from the GitHub API ----------------------------------
AUTH_HEADER=""
if [ -n "${GITHUB_TOKEN:-}" ]; then
  AUTH_HEADER="Authorization: Bearer $GITHUB_TOKEN"
fi
fetch() {
  if [ -n "$AUTH_HEADER" ]; then
    curl -fsSL -H "$AUTH_HEADER" "$@"
  else
    curl -fsSL "$@"
  fi
}

TAG=""
resolve_tag() {
  TAG="$(fetch "$API/repos/$REPO/releases/latest" 2>/dev/null \
    | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1 || true)"
}
resolve_tag

TMP="$(mktemp -d "${TMPDIR:-/tmp}/hangar-install.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

# --- 3. get the binary: release asset first, source build as fallback -------
# fetch_release_binary prints the path of the downloaded asset, or nothing
# when the release has no matching asset.
fetch_release_binary() {
  [ -n "$TAG" ] || return 1
  ASSET_URL="$DL/$REPO/releases/download/$TAG/hangar_${TAG}_linux_${ARCH}"
  if fetch "$ASSET_URL" -o "$TMP/binary" 2>/dev/null; then
    SIZE="$(wc -c < "$TMP/binary" | tr -d ' ')"
    [ "$SIZE" -gt 1000000 ] || return 1   # not a plausible binary
    # verify when the release carries a sha256sums asset
    if fetch "$DL/$REPO/releases/download/$TAG/sha256sums" -o "$TMP/sha256sums" 2>/dev/null; then
      WANT_HEX="$(sha256sum "$TMP/binary" | cut -d' ' -f1)"
      if ! grep -q "^$WANT_HEX[[:space:]].*hangar_${TAG}_linux_${ARCH}\$" "$TMP/sha256sums" 2>/dev/null; then
        die "checksum mismatch for hangar_${TAG}_linux_${ARCH} — keeping this machine clean"
      fi
      say ">> checksum ok (sha256sums from the release)"
    else
      say ">> note: release has no sha256sums asset — skipping checksum verification"
    fi
    return 0
  fi
  return 1
}

# build_from_source clones and builds when the toolchain is present; when
# it is not, it lists exactly what is missing and exits.
build_from_source() {
  say ">> no release binary is available (repo private with no token, or no"
  say "   release published yet) — trying to build from source instead."
  MISSING=""
  command -v git  >/dev/null 2>&1 || MISSING="$MISSING git"
  command -v make >/dev/null 2>&1 || MISSING="$MISSING make"
  command -v npm  >/dev/null 2>&1 || MISSING="$MISSING npm (builds the web panel)"
  GO_OK=0
  if command -v go >/dev/null 2>&1; then
    GO_VER="$(go version | awk '{print $3}' | sed 's/^go//')"   # e.g. 1.27.3
    GO_MAJ="${GO_VER%%.*}"
    GO_MIN="$(printf '%s' "$GO_VER" | cut -d. -f2)"
    GO_MIN="${GO_MIN%%[!0-9]*}"
    [ -n "$GO_MAJ" ] && [ -n "$GO_MIN" ] || GO_MIN=""
    if [ -n "$GO_MIN" ] && { [ "$GO_MAJ" -gt 1 ] || { [ "$GO_MAJ" -eq 1 ] && [ "$GO_MIN" -ge 22 ]; }; }; then
      GO_OK=1
    fi
    [ "$GO_OK" -eq 1 ] || MISSING="$MISSING 'go >= 1.22 (found $GO_VER)'"
  else
    MISSING="$MISSING 'go >= 1.22'"
  fi
  if [ -n "$MISSING" ]; then
    say ""
    say "!! cannot build from source — this machine is missing:"
    for m in $MISSING; do say "     - $m"; done
    say ""
    say "   Fix any of these to get further:"
    say "     a) publish a GitHub release (make release) so install.sh can"
    say "        just download a binary"
    say "     b) export GITHUB_TOKEN if the repo is private"
    say "     c) install the tools listed above and re-run"
    die "no way to obtain the hangar binary on this machine"
  fi
  say ">> cloning https://github.com/$REPO (shallow) and building"
  if [ -n "${GITHUB_TOKEN:-}" ]; then
    git clone -q --depth 1 "https://x-access-token:${GITHUB_TOKEN}@github.com/$REPO.git" "$TMP/src" \
      || die "clone failed — is GITHUB_TOKEN valid for $REPO?"
  else
    git clone -q --depth 1 "https://github.com/$REPO.git" "$TMP/src" \
      || die "clone failed — is $REPO public?"
  fi
  ( cd "$TMP/src" && make build ) || die "build failed — report it at https://github.com/$REPO/issues"
  cp "$TMP/src/hangar" "$TMP/binary"
  say ">> built from source: $(cd "$TMP/src" && git describe --tags --always 2>/dev/null || echo unknown)"
}

BINARY_SRC=""
if [ -n "$TAG" ] && fetch_release_binary; then
  BINARY_SRC="$TMP/binary"
  say ">> downloaded release $TAG ($(wc -c < "$TMP/binary" | tr -d ' ') bytes)"
else
  if [ "$DRY_RUN" -eq 1 ]; then
    say ">> note: no release binary is visible right now — a real run would"
    say "   build from source (git, make, npm, go >= 1.22) or list what is missing."
  else
    build_from_source
    BINARY_SRC="$TMP/binary"
  fi
fi

DEST="$BIN_DIR/hangar"

if [ "$DRY_RUN" -eq 1 ]; then
  say ""
  say "dry run — this is what a real install would do:"
  say "  architecture : linux/$ARCH"
  say "  release tag  : ${TAG:-<built from source>}"
  say "  binary       : $DEST"
  say "  config + data: $HANGAR_DIR (port $PORT)"
  say "  systemd unit : $UNIT_PATH (enable + start)"
  say "  then print   : next steps (panel, password, first account)"
  exit 0
fi

# --- 4. install the binary ---------------------------------------------------
say ">> installing the binary to $DEST"
run_as_root mkdir -p "$BIN_DIR"
run_as_root cp "$BINARY_SRC" "$DEST.new"
run_as_root chmod 0755 "$DEST.new"
run_as_root mv -f "$DEST.new" "$DEST"
"$DEST" version || true

# --- 5. config, unit, start (systemd boxes) ---------------------------------
if [ "$HAVE_SYSTEMD" -eq 0 ]; then
  say ""
  say ">> no systemd on this machine — the binary is installed, start it by hand:"
  say "     hangar serve          # http://localhost:8080, first run asks for the password"
  say "   (add HANGAR_DIR=$HANGAR_DIR/config.yaml to --config if you move it)"
  exit 0
fi

say ">> config: $HANGAR_DIR/config.yaml"
if [ -f "$HANGAR_DIR/config.yaml" ] && [ "${FORCE:-0}" != "1" ]; then
  say "   exists — leaving it alone (FORCE=1 to replace)"
else
  run_as_root mkdir -p "$HANGAR_DIR"
  run_as_root sh -c "printf 'server:\n  bind: \":%s\"\n' '$PORT' > '$HANGAR_DIR/config.yaml'"
  run_as_root chmod 0600 "$HANGAR_DIR/config.yaml"
  say "   written (bind :$PORT — the panel listens on every interface once"
  say "   an admin password is set; until then it stays loopback-only)"
fi

UNIT_NAME="$(basename "$UNIT_PATH")"
if [ -f "$UNIT_PATH" ] && [ "${FORCE:-0}" != "1" ]; then
  say ">> unit: $UNIT_PATH exists — leaving it alone (FORCE=1 to replace)"
else
  say ">> writing $UNIT_PATH"
  run_as_root sh -c "cat > '$UNIT_PATH' <<UNIT
# written by hangar install.sh — manage with: hangar status | logs | update | uninstall
[Unit]
Description=Hangar - one endpoint for every AI subscription account
Documentation=https://github.com/imluckii/hangar
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
DynamicUser=no
ExecStart=$DEST serve --config $HANGAR_DIR/config.yaml
WorkingDirectory=$HANGAR_DIR
Environment=HOME=$HANGAR_DIR
Restart=on-failure
RestartSec=5s
# config.yaml (0600) and account credentials live under the working dir
UMask=0077

[Install]
WantedBy=multi-user.target
UNIT"
fi

say ">> enabling + starting $UNIT_NAME"
run_as_root systemctl daemon-reload
if run_as_root systemctl is-active --quiet "$UNIT_NAME" 2>/dev/null; then
  run_as_root systemctl restart "$UNIT_NAME" || die "could not restart $UNIT_NAME (see: journalctl -u $UNIT_NAME -n 20)"
  say "   restarted (it was already running — now on the fresh binary)"
else
  run_as_root systemctl enable --now "$UNIT_NAME" || die "could not enable + start $UNIT_NAME (see: journalctl -u $UNIT_NAME -n 20)"
fi

# --- 6. health + next steps in plain words ----------------------------------
say ">> waiting for the service to answer on port $PORT"
i=0
while [ "$i" -lt 15 ]; do
  if curl -fsS -o /dev/null "http://127.0.0.1:$PORT/health" 2>/dev/null; then
    say "   healthy"
    break
  fi
  i=$((i + 1))
  sleep 1
done
[ "$i" -lt 15 ] || say "   (no /health answer within 15s — check: journalctl -u $UNIT_NAME -n 20)"

HOSTNAME_NOW="$(hostname 2>/dev/null || echo localhost)"
say ""
say "hangar is installed and running.  Next:"
say ""
say "  1. open the panel            http://$HOSTNAME_NOW:$PORT"
say "     first visit asks you to set the admin password — do that now."
say "  2. add an AI account         panel: Accounts -> Add account"
say "                               (or: hangar login codex)"
say "  3. connect a machine         panel: Environments -> Add environment,"
say "                               then run the one-liner it prints there."
say "  4. keep it fresh             sudo hangar update"
say "     remove it                 sudo hangar uninstall"
say ""
say "  status: hangar status        logs: hangar logs 50   (or: hangar logs -f)"
