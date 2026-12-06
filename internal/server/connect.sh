#!/bin/sh
# hangar-connect — enroll this machine with a hangar proxy.
#
# Usage (one command, no repo checkout needed):
#   curl -fsSL https://<hangar>/connect.sh | \
#     HANGAR_URL=https://<hangar> HANGAR_ENROLL_TOKEN=<token> sh
#
# Inputs (environment):
#   HANGAR_URL            required  hangar base URL, no trailing slash
#   HANGAR_ENROLL_TOKEN   required  single-use token (panel: Environments -> Add)
#   HANGAR_ENV_NAME       optional  override the environment name (default: the
#                                   name chosen when the token was minted)
#   HANGAR_CODEX_DIR      optional  absolute codex home (default
#                                   $HOME/.codex-hangar; HOME must be set)
#   HANGAR_LOCAL_URL      optional  a local forward to this hangar on THIS machine
#                                   (an ssh -L tunnel or a local proxy, e.g.
#                                   http://127.0.0.1:14096). Model traffic then
#                                   skips the public hop; enroll still uses
#                                   HANGAR_URL. Leave unset to go public.
#   FORCE=1               optional  allow replacing an existing config.toml and
#                                   hangar.env (re-pair rotates the key)
#
# What it does: burns the enroll token for a one-time hangar API key, writes
# <dir>/{config.toml,hangar.env} at 0600 inside a 0700 directory, then prints
# how to load the key and verify the proxy. The key is never echoed, never
# written to argv and never stored outside hangar.env. No recurring job is
# installed. POSIX sh + curl only.
set -eu

# Private from the first byte this script creates: umask 077 makes every
# directory 0700 and every file 0600 without a later chmod race.
umask 077

HANGAR_URL="${HANGAR_URL%/}"
: "${HANGAR_URL:?set HANGAR_URL (e.g. https://hangar.example.com)}"
: "${HANGAR_ENROLL_TOKEN:?set HANGAR_ENROLL_TOKEN (mint one in the panel: Environments -> Add environment)}"

if [ -n "${HANGAR_CODEX_DIR:-}" ]; then
  CODEX_DIR="$HANGAR_CODEX_DIR"
else
  : "${HOME:?set HOME, or set HANGAR_CODEX_DIR to an absolute path}"
  CODEX_DIR="$HOME/.codex-hangar"
fi

case "$CODEX_DIR" in
  /*) ;;
  *)
    echo "!! HANGAR_CODEX_DIR must be an absolute path: $CODEX_DIR" >&2
    exit 1
    ;;
esac
CODEX_DIR="${CODEX_DIR%/}"
if [ -z "$CODEX_DIR" ]; then
  echo "!! HANGAR_CODEX_DIR must not be /" >&2
  exit 1
fi

CONFIG="$CODEX_DIR/config.toml"
ENVFILE="$CODEX_DIR/hangar.env"
CODEX_BASE="${HANGAR_LOCAL_URL:-$HANGAR_URL}"
CODEX_BASE="${CODEX_BASE%/}"

# json_field KEY: pull one string field out of a small flat JSON object.
# Values here are plain tokens/URLs with no escapes, so sed is enough and jq
# stays a non-dependency.
json_field() {
  sed -n 's/.*"'"$1"'"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p'
}

PLATFORM=$(uname -s 2>/dev/null || echo unknown)
NAME="${HANGAR_ENV_NAME:-}"

# Refuse before enrolling: on a re-pair the enroll call rotates the key, so a
# refusal after it would leave the machine holding a key that no longer works.
if [ "${FORCE:-0}" != "1" ]; then
  for existing in "$CONFIG" "$ENVFILE"; do
    if [ -e "$existing" ] || [ -L "$existing" ]; then
      echo "!! $existing already exists; refusing to overwrite it." >&2
      echo "   re-run with FORCE=1 to replace it. Nothing was enrolled and the token is unspent." >&2
      exit 1
    fi
  done
fi

# Prove the destination is private and writable before the token is burned.
# A file path, symlink or read-only directory here would otherwise fail after
# enrollment, when the key has already been minted and the old one rotated.
if [ -L "$CODEX_DIR" ]; then
  echo "!! $CODEX_DIR is a symlink; point HANGAR_CODEX_DIR at a real private directory" >&2
  exit 1
fi
if [ -e "$CODEX_DIR" ] && [ ! -d "$CODEX_DIR" ]; then
  echo "!! $CODEX_DIR exists and is not a directory" >&2
  exit 1
fi
if ! mkdir -p "$CODEX_DIR"; then
  echo "!! cannot create $CODEX_DIR; choose a writable HANGAR_CODEX_DIR" >&2
  exit 1
fi
if ! chmod 0700 "$CODEX_DIR"; then
  echo "!! cannot make $CODEX_DIR private (0700); choose a directory you own" >&2
  exit 1
fi
if [ ! -w "$CODEX_DIR" ] || [ ! -x "$CODEX_DIR" ]; then
  echo "!! $CODEX_DIR is not writable by this user" >&2
  exit 1
fi
for target in "$CONFIG" "$ENVFILE"; do
  if [ -L "$target" ]; then
    echo "!! $target is a symlink; refusing to write through it" >&2
    exit 1
  fi
  if [ -e "$target" ] && [ ! -f "$target" ]; then
    echo "!! $target exists and is not a regular file" >&2
    exit 1
  fi
done

# Stage both outputs in the destination directory before enrollment: a
# same-filesystem rename is atomic, and a failed probe here costs nothing.
STAGE_CONFIG="$CODEX_DIR/.config.toml.connect.$$"
STAGE_ENV="$CODEX_DIR/.hangar.env.connect.$$"
cleanup() {
  rm -f "$STAGE_CONFIG" "$STAGE_ENV"
}
trap cleanup 0
trap 'exit 1' HUP INT TERM
if ! : >"$STAGE_CONFIG" || ! : >"$STAGE_ENV"; then
  echo "!! cannot write $CODEX_DIR; choose a writable HANGAR_CODEX_DIR" >&2
  exit 1
fi
chmod 0600 "$STAGE_CONFIG" "$STAGE_ENV"

echo "==> enrolling this machine with $HANGAR_URL"
ENROLL=$(curl -fsS -X POST "$HANGAR_URL/api/connect/enroll" \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$HANGAR_ENROLL_TOKEN\"${NAME:+,\"name\":\"$NAME\"},\"platform\":\"$PLATFORM\",\"version\":\"hangar-connect-2\"}") || {
  echo "!! enroll request failed (see the curl error above); the token may be spent" >&2
  exit 1
}
KEY=$(printf '%s' "$ENROLL" | json_field key)
if [ -z "$KEY" ]; then
  echo "!! enroll failed: no key in the reply" >&2
  printf '%s\n' "$ENROLL" >&2
  exit 1
fi
case "$KEY" in
  *[!A-Za-z0-9._-]*)
    echo "!! enroll returned an unexpected key format; not writing it" >&2
    exit 1
    ;;
esac

cat >"$STAGE_CONFIG" <<EOF
# written by hangar-connect on $(date -u '+%Y-%m-%dT%H:%M:%SZ')
# provider backed by $HANGAR_URL — re-run connect with FORCE=1 to re-point it.
model_provider = "hangar"

[model_providers.hangar]
name = "hangar"
base_url = "$CODEX_BASE/v1"
env_key = "HANGAR_API_KEY"
wire_api = "responses"
EOF
# A single assignment: sourceable by POSIX shells and readable as a systemd
# EnvironmentFile. The value is validated above, so no quoting is needed.
printf 'HANGAR_API_KEY=%s\n' "$KEY" >"$STAGE_ENV"
chmod 0600 "$STAGE_CONFIG" "$STAGE_ENV"

# Publish the env file first: if the config rename then fails, the key is
# already safe on disk and the operator only has to write one text file.
if ! mv -f "$STAGE_ENV" "$ENVFILE"; then
  echo "!! enrollment succeeded but $ENVFILE could not be written." >&2
  echo "   The key was not kept; mint a fresh environment token and re-run." >&2
  exit 1
fi
if ! mv -f "$STAGE_CONFIG" "$CONFIG"; then
  echo "!! enrollment succeeded and $ENVFILE holds the key (0600), but" >&2
  echo "   $CONFIG could not be published. Save this as $CONFIG and re-run" >&2
  echo "   nothing else (re-running connect would rotate the key):" >&2
  echo "" >&2
  sed 's/^/    /' "$STAGE_CONFIG" >&2
  exit 1
fi
chmod 0600 "$CONFIG" "$ENVFILE"

echo "==> done: $CONFIG and $ENVFILE written (0600) in $CODEX_DIR (0700)."
echo "    codex talks to: $CODEX_BASE/v1"
echo "    The consumer key is only in $ENVFILE and is never printed."
echo ""
echo "1) foreground clients: load the key into the environment"
echo "   set -a; . \"$ENVFILE\"; set +a"
if [ "$PLATFORM" = "Darwin" ]; then
  echo ""
  echo "2) macOS: put that same line in your shell profile (~/.zshrc), open a"
  echo "   new shell, then launch the client from it."
else
  echo ""
  echo "2) a systemd --user service: add this line to its [Service] section"
  echo "   EnvironmentFile=$ENVFILE"
  echo "   then reload and restart it:"
  echo "   systemctl --user daemon-reload"
  echo "   systemctl --user restart t3code"
  echo "   (the unit name is whatever 'systemctl --user list-units | grep t3' shows)"
fi
echo ""
printf '%s\n' \
  '3) verify the key against the proxy (header read from stdin, never argv):' \
  "   . \"$ENVFILE\"" \
  "   printf 'Authorization: Bearer %s\\n' \"\$HANGAR_API_KEY\" | curl -fsS -H @- '$CODEX_BASE/v1/models'"
if [ -n "${HANGAR_LOCAL_URL:-}" ]; then
  echo ""
  echo "Fast path: make the forward survive reboots as its own service, e.g."
  echo "   ssh -N -o ServerAliveInterval=30 -o ExitOnForwardFailure=yes -o BatchMode=yes \\"
  echo "       -L 127.0.0.1:PORT:127.0.0.1:8080 tunnel@<hangar-host>"
  echo "   (the hangar side needs a 'tunnel' user and PermitOpen 127.0.0.1:8080)"
fi
