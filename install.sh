#!/usr/bin/env bash
# hangar installer — one endpoint for every AI subscription account.
#
# Usage (interactive):
#   curl -fsSL <raw-url>/install.sh | sh
# or, to just see what it would do:
#   curl -fsSL <raw-url>/install.sh | sh -s -- --dry-run
#
# What it does:
#   1. detects the CPU architecture (x86_64 -> amd64, aarch64/arm64 -> arm64)
#   2. asks the GitHub API for the newest release tag of the repo
#   3. downloads the matching static binary (panel embedded)
#   4. installs it to /usr/local/bin/hangar (root or sudo required)
#   5. when running on a TTY, offers `hangar service install` (systemd)
#   6. prints the local panel URL
#
# Headless-safe: piped stdin never blocks on prompts (the service offer is
# skipped), no TTY is assumed. Idempotent: re-running replaces the binary;
# an existing systemd unit is never touched without --force.
#
# Environment overrides (mainly for testing):
#   HANGAR_REPO     GitHub repo                  (default imluckii/hangar)
#   HANGAR_API      API base URL                 (default https://api.github.com)
#   HANGAR_DL       download base URL            (default https://github.com)
#   HANGAR_BIN_DIR  install directory            (default /usr/local/bin)
#   GITHUB_TOKEN    token with repo read access  (required while the repo is private)

set -eu
# pipefail is not in every POSIX sh (older dash); enable it when supported.
(set -o pipefail) 2>/dev/null && set -o pipefail || true

REPO="${HANGAR_REPO:-imluckii/hangar}"
API="${HANGAR_API:-https://api.github.com}"
DL="${HANGAR_DL:-https://github.com}"
BIN_DIR="${HANGAR_BIN_DIR:-/usr/local/bin}"
DRY_RUN=0

say() { printf '%s\n' "$*"; }
die() { printf 'hangar install: error: %s\n' "$*" >&2; exit 1; }

usage() {
  sed -n '2,30p' "$0" 2>/dev/null || say "see the script header for usage"
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown flag: $1 (supported: --dry-run)" ;;
  esac
  shift
done

command -v curl >/dev/null 2>&1 || die "curl is required (apt install curl)"

# --- 1. architecture ------------------------------------------------------
case "$(uname -m)" in
  x86_64|amd64)   ARCH=amd64 ;;
  aarch64|arm64)  ARCH=arm64 ;;
  *) die "unsupported architecture: $(uname -m) (release builds exist for x86_64 and aarch64)" ;;
esac
say ">> detected: linux/$ARCH"

# --- 2. newest release tag (gh api pattern, curl edition) ------------------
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

LATEST_URL="$API/repos/$REPO/releases/latest"
TAG="$(fetch "$LATEST_URL" 2>/dev/null | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1 || true)"
if [ -z "$TAG" ]; then
  if [ "$DRY_RUN" -eq 1 ]; then
    TAG="(unresolved — no release visible; set GITHUB_TOKEN if the repo is private)"
  else
    die "could not resolve the newest release from $LATEST_URL
     - if the repo is private, export GITHUB_TOKEN first
     - if no release exists yet, build from source: make build"
  fi
fi

ASSET="$DL/$REPO/releases/download/$TAG/hangar_${TAG}_linux_${ARCH}"
DEST="$BIN_DIR/hangar"

# --- dry run: print the plan, touch nothing --------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
  DISPLAY_TAG="$TAG"
  if [ "${TAG#(unresolved}" != "$TAG" ]; then
    DISPLAY_TAG="<resolved-at-install-time>"
  fi
  say ""
  say "dry run — this is what a real install would do:"
  say "  architecture : linux/$ARCH"
  say "  release tag  : $DISPLAY_TAG"
  say "  download     : $DL/$REPO/releases/download/$DISPLAY_TAG/hangar_${DISPLAY_TAG}_linux_${ARCH}"
  say "  install to   : $DEST  (root or sudo)"
  say "  systemd      : offer 'hangar service install' only when run on a TTY"
  say "  then print   : the local panel URL"
  exit 0
fi

# --- 3. download -----------------------------------------------------------
TMP="$(mktemp "${TMPDIR:-/tmp}/hangar-install.XXXXXX")"
trap 'rm -f "$TMP"' EXIT
say ">> downloading $ASSET"
fetch "$ASSET" -o "$TMP"
SIZE="$(wc -c < "$TMP" | tr -d ' ')"
[ "$SIZE" -gt 1000000 ] || die "downloaded file is only ${SIZE} bytes — not a plausible hangar binary"
say ">> got ${SIZE} bytes (sha256 $(sha256sum "$TMP" | cut -d' ' -f1))"

# --- 4. install ------------------------------------------------------------
run_as_root() {
  if [ "$(id -u)" -eq 0 ]; then
    "$@"
  elif command -v sudo >/dev/null 2>&1; then
    sudo "$@"
  else
    die "need root to write $BIN_DIR (re-run as root or install sudo)"
  fi
}
run_as_root mkdir -p "$BIN_DIR"
run_as_root cp "$TMP" "$DEST.new"
run_as_root chmod 0755 "$DEST.new"
run_as_root mv -f "$DEST.new" "$DEST"
say ">> installed: $DEST"

"$DEST" version

# --- 5. optional systemd service (interactive only) ------------------------
if [ -t 0 ] && [ -t 1 ]; then
  if [ "$(id -u)" -eq 0 ] || command -v sudo >/dev/null 2>&1; then
    printf '>> install the systemd service now? [y/N] '
    read -r ANSWER
    case "$ANSWER" in
      y|Y|yes|YES)
        run_as_root "$DEST" service install
        ;;
      *)
        say "   skipped — later: hangar service install"
        ;;
    esac
  fi
fi

# --- 6. pointers -------------------------------------------------------------
say ""
say "hangar is installed. Next:"
say "  hangar serve          # first run on a TTY asks for the admin password"
say "  hangar login codex    # add a ChatGPT-plan account (device-code flow)"
say "  open http://localhost:8080  (the panel)"
say ""
say "With the systemd service instead: journalctl -u hangar -f shows the"
say "first-run bootstrap hint; the panel starts loopback-only until the"
say "admin password is set."
