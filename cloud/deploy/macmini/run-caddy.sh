#!/bin/bash
# Start Caddy voor launchd. setup.sh zet dit script in ~/slingbag-cloud/bin/.
# Bepaalt bij elke start het IP-adres van de Mac (SLINGBAG_LAN_IP=auto), zodat het certificaat
# meeverandert als de router een ander adres geeft. Geeft Caddy geen geheimen mee.
set -euo pipefail

HOME_DIR="$(cd "$(dirname "$0")/.." && pwd)"
mkdir -p "$HOME_DIR/logs" "$HOME_DIR/run" "$HOME_DIR/caddy" "$HOME_DIR/caddy-config"
exec >>"$HOME_DIR/logs/caddy-start.log" 2>&1

set -a
# shellcheck disable=SC1091
. "$HOME_DIR/env"
set +a

ip="${SLINGBAG_LAN_IP:-auto}"
if [ "$ip" = "auto" ]; then
  ip=""
  # Na het opstarten kan het netwerk nog even nodig hebben.
  for _ in $(seq 1 30); do
    iface="$(route -n get default 2>/dev/null | awk '/interface:/ {print $2}')"
    [ -n "$iface" ] && ip="$(ipconfig getifaddr "$iface" 2>/dev/null || true)"
    [ -n "$ip" ] && break
    sleep 2
  done
fi

port_suffix=""
[ "$SLINGBAG_HTTPS_PORT" = "443" ] || port_suffix=":$SLINGBAG_HTTPS_PORT"
sites="https://$SLINGBAG_HOSTNAME$port_suffix"
for extra in ${SLINGBAG_EXTRA_HOSTS:-}; do
  sites="$sites, https://$extra$port_suffix"
done
if [ -n "$ip" ]; then
  sites="$sites, https://$ip$port_suffix"
else
  echo "$(date '+%F %T') geen IP-adres gevonden; alleen $SLINGBAG_HOSTNAME krijgt een certificaat"
fi
echo "$(date '+%F %T') Caddy start voor: $sites"

exec env -i \
  HOME="$HOME" PATH="/usr/bin:/bin" \
  XDG_DATA_HOME="$HOME_DIR/caddy-data" XDG_CONFIG_HOME="$HOME_DIR/caddy-config" \
  SLINGBAG_HOME="$HOME_DIR" SLINGBAG_SITES="$sites" \
  SLINGBAG_HTTP_PORT="$SLINGBAG_HTTP_PORT" SLINGBAG_HTTPS_PORT="$SLINGBAG_HTTPS_PORT" \
  SLINGBAG_API_PORT="$SLINGBAG_API_PORT" \
  SLINGBAG_TUNNEL_PORT="${SLINGBAG_TUNNEL_PORT:-8190}" \
  "$CADDY_BIN" run --adapter caddyfile --config "$HOME_DIR/Caddyfile"
