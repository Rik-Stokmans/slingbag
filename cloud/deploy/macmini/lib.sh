# shellcheck shell=bash disable=SC2034
# Gedeelde functies voor de scripts in cloud/deploy/macmini. Niet los uitvoeren: wordt ingelezen
# met `. lib.sh`.
#
# Alle instellingen staan in één bestand buiten de repository: $SLINGBAG_HOME/env (chmod 600).
# setup.sh maakt het; de andere scripts lezen het alleen.

export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:$PATH"

MACMINI_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$MACMINI_DIR/../../.." && pwd)"
SLINGBAG_HOME="${SLINGBAG_HOME:-$HOME/slingbag-cloud}"
ENV_FILE="$SLINGBAG_HOME/env"
GUI_DOMAIN="gui/$(id -u)"
LAUNCH_AGENTS="$HOME/Library/LaunchAgents"

stap() { printf '\n==> %s\n' "$*"; }
info() { printf '    %s\n' "$*"; }
fout() { printf 'FOUT: %s\n' "$*" >&2; exit 1; }

# Leest $ENV_FILE in. Het bestand bevat geheimen: nooit tonen of naar een log schrijven.
laad_env() {
  [ -f "$ENV_FILE" ] || fout "Geen $ENV_FILE gevonden. Draai eerst cloud/deploy/macmini/setup.sh (of zet SLINGBAG_HOME)."
  set -a
  # shellcheck disable=SC1090
  . "$ENV_FILE"
  set +a
  API_LABEL="$SLINGBAG_LABEL.api"
  CADDY_LABEL="$SLINGBAG_LABEL.caddy"
}

# Het IP-adres van de Mac op het lokale netwerk (interface van de standaardroute).
lan_ip() {
  local iface ip
  iface="$(route -n get default 2>/dev/null | awk '/interface:/ {print $2}')"
  [ -n "$iface" ] && ip="$(ipconfig getifaddr "$iface" 2>/dev/null || true)"
  [ -n "${ip:-}" ] || ip="$(ipconfig getifaddr en0 2>/dev/null || ipconfig getifaddr en1 2>/dev/null || true)"
  printf '%s' "${ip:-}"
}

# Het IP-adres dat Caddy en de documentatie gebruiken: vast uit env, of automatisch.
huidig_ip() {
  if [ "${SLINGBAG_LAN_IP:-auto}" = "auto" ]; then lan_ip; else printf '%s' "$SLINGBAG_LAN_IP"; fi
}

# https://host of https://host:poort (zonder :443).
https_url() {
  local host="$1"
  if [ "$SLINGBAG_HTTPS_PORT" = "443" ]; then printf 'https://%s' "$host"; else printf 'https://%s:%s' "$host" "$SLINGBAG_HTTPS_PORT"; fi
}

root_ca() { printf '%s' "$SLINGBAG_HOME/caddy/pki/authorities/local/root.crt"; }

agent_draait() { launchctl print "$GUI_DOMAIN/$1" >/dev/null 2>&1; }

agent_pid() {
  launchctl print "$GUI_DOMAIN/$1" 2>/dev/null | awk '/^\tpid = / {print $3; exit}'
}

# Laadt een LaunchAgent (opnieuw) en start hem.
agent_start() {
  local label="$1" plist="$LAUNCH_AGENTS/$1.plist"
  [ -f "$plist" ] || fout "$plist ontbreekt. Draai eerst setup.sh."
  launchctl enable "$GUI_DOMAIN/$label" 2>/dev/null || true
  if agent_draait "$label"; then
    launchctl kickstart -k "$GUI_DOMAIN/$label"
  else
    launchctl bootstrap "$GUI_DOMAIN" "$plist"
  fi
}

# Stopt een LaunchAgent en laat hem ook na opnieuw inloggen uit (tot start.sh).
agent_stop() {
  local label="$1"
  launchctl disable "$GUI_DOMAIN/$label" 2>/dev/null || true
  if agent_draait "$label"; then
    launchctl bootout "$GUI_DOMAIN/$label" 2>/dev/null || true
  fi
}
