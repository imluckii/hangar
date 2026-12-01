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
#   HANGAR_CODEX_DIR      optional  codex home (default /root/.codex-hangar)
#   HANGAR_LOCAL_URL      optional  a local forward to this hangar on THIS machine
#                                   (an ssh -L tunnel or a local proxy, e.g.
#                                   http://127.0.0.1:14096). Model traffic then
#                                   skips the public hop; enroll still uses
#                                   HANGAR_URL. Leave unset to go public.
#   FORCE=1               optional  allow overwriting an existing config.toml
#
# What it does: burns the enroll token for a one-time hangar API key, writes
# /root/.codex-hangar/{config.toml,auth.json} for the codex CLI, then prints
# the environment line and next steps that hand the key to a systemd user
# service. POSIX sh + curl only.
set -eu

HANGAR_URL="${HANGAR_URL%/}"
: "${HANGAR_URL:?set HANGAR_URL (e.g. https://hangar.example.com)}"
: "${HANGAR_ENROLL_TOKEN:?set HANGAR_ENROLL_TOKEN (mint one in the panel: Environments -> Add environment)}"

CODEX_DIR="${HANGAR_CODEX_DIR:-/root/.codex-hangar}"
CONFIG="$CODEX_DIR/config.toml"
AUTH="$CODEX_DIR/auth.json"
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

# Check before enrolling: on a re-pair the enroll call rotates the key, so a
# refusal after it would leave the machine holding a key that no longer works.
if [ -f "$CONFIG" ] && [ "${FORCE:-0}" != "1" ]; then
  echo "!! $CONFIG already exists; refusing to overwrite it." >&2
  echo "   re-run with FORCE=1 to replace it. Nothing was enrolled and the token is unspent." >&2
  exit 1
fi

echo "==> enrolling this machine with $HANGAR_URL"
ENROLL=$(curl -fsS -X POST "$HANGAR_URL/api/connect/enroll" \
  -H 'Content-Type: application/json' \
  -d "{\"token\":\"$HANGAR_ENROLL_TOKEN\"${NAME:+,\"name\":\"$NAME\"},\"platform\":\"$PLATFORM\",\"version\":\"hangar-connect-1\"}")
KEY=$(printf '%s' "$ENROLL" | json_field key)
if [ -z "$KEY" ]; then
  echo "!! enroll failed: no key in the reply" >&2
  printf '%s\n' "$ENROLL" >&2
  exit 1
fi

mkdir -p "$CODEX_DIR"
umask 077
printf '{"OPENAI_API_KEY":"%s"}\n' "$KEY" > "$AUTH"
cat > "$CONFIG" <<EOF
# written by hangar-connect on $(date -u '+%Y-%m-%dT%H:%M:%SZ')
# provider backed by $HANGAR_URL — re-run connect with FORCE=1 to re-point it.
model_provider = "hangar"

[model_providers.hangar]
name = "hangar"
base_url = "$CODEX_BASE/v1"
env_key = "HANGAR_API_KEY"
wire_api = "responses"
EOF
chmod 600 "$AUTH" "$CONFIG"

echo "==> done: $AUTH and $CONFIG written (mode 600)."
echo "    codex talks to: $CODEX_BASE/v1"
echo "    The key is shown exactly once below; it is already in auth.json."
echo ""
echo "1) hand the key to the t3 service (systemd --user):"
echo "   systemctl --user set-environment HANGAR_API_KEY='$KEY'"
echo "   (to survive a reboot instead: systemctl --user edit t3code, add a line"
echo "    Environment=HANGAR_API_KEY=... under [Service], then reload)"
echo "2) restart the service so it picks up the key:"
echo "   systemctl --user restart t3code"
echo "   (the unit name is whatever 'systemctl --user list-units | grep t3' shows)"
echo "3) verify the proxy answers:"
echo "   curl -fsS -H \"Authorization: Bearer ***\" $CODEX_BASE/v1/models"
echo "4) optional: keep the Environments page showing this machine as connected"
echo "   (a liveness ping every 5 minutes; nothing else rides on it):"
echo "   */5 * * * * curl -fsS -m 8 -X POST $HANGAR_URL/api/connect/heartbeat -H \"Authorization: Bearer ***\" -H 'Content-Type: application/json' -d '{\"platform\":\"'$(uname -s)'\",\"version\":\"codex-driver\"}' >/dev/null 2>&1"
if [ -n "${HANGAR_LOCAL_URL:-}" ]; then
  echo ""
  echo "Fast path: make the forward survive reboots as its own service, e.g."
  echo "   ssh -N -o ServerAliveInterval=30 -o ExitOnForwardFailure=yes -o BatchMode=yes \\"
  echo "       -L 127.0.0.1:PORT:127.0.0.1:8080 tunnel@<hangar-host>"
  echo "   (the hangar side needs a 'tunnel' user and PermitOpen 127.0.0.1:8080)"
fi
