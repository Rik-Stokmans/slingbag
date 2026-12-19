#!/bin/bash
# Laat zien wat er draait: LaunchAgents, poorten, adressen, de CA-vingerafdruk en de publieke
# ondertekensleutel van de cloud (voor de Pi). Toont geen geheimen.
# Gebruik: cloud/deploy/macmini/status.sh
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

ip="$(huidig_ip)"
stap "Slingbag-platform op de Mac mini ($SLINGBAG_HOME)"
for label in "$API_LABEL" "$CADDY_LABEL"; do
  if agent_draait "$label"; then
    pid="$(agent_pid "$label")"
    if [ -n "$pid" ]; then info "$label: draait (pid $pid)"; else info "$label: geladen, niet actief"; fi
  else
    info "$label: niet geladen"
  fi
done
info "API:   http://127.0.0.1:$SLINGBAG_API_PORT (alleen op deze Mac, achter Caddy)"
info "HTTPS: poort $SLINGBAG_HTTPS_PORT, HTTP: poort $SLINGBAG_HTTP_PORT (rootcertificaat en doorsturen)"
info "Database: $SLINGBAG_DB op $SLINGBAG_PG_HOST:$SLINGBAG_PG_PORT"

stap "Adressen"
info "Web-app:      $(https_url "$SLINGBAG_HOSTNAME")"
[ -n "$ip" ] && info "Web-app (IP): $(https_url "$ip")"
info "API-adres voor de Pi (api_base): $API_PUBLIC_URL"
if [ -n "${SLINGBAG_PUBLIC_HOST:-}" ]; then
  info "Publiek (Cloudflare Tunnel): https://$SLINGBAG_PUBLIC_HOST  (cloudflared wijst naar http://127.0.0.1:${SLINGBAG_TUNNEL_PORT:-8190})"
fi
if [ -n "${DEMO_PASSWORD:-}" ]; then
  info "Demo: organisatie demo-zorg; inloggen als beheerder@demozorg.example, begeleider@demozorg.example of"
  info "      lezer@demozorg.example met het demowachtwoord (DEMO_PASSWORD in $ENV_FILE; toon met: toon-demo-login.sh)"
fi
if [ "$SLINGBAG_HTTP_PORT" = "80" ]; then http_base="http://${ip:-$SLINGBAG_HOSTNAME}"; else http_base="http://${ip:-$SLINGBAG_HOSTNAME}:$SLINGBAG_HTTP_PORT"; fi
info "Rootcertificaat downloaden: $http_base/slingbag-ca.crt"

stap "Rootcertificaat van Caddy"
if [ -f "$(root_ca)" ]; then
  info "Bestand: $(root_ca)"
  info "SHA-256: $(openssl x509 -in "$(root_ca)" -noout -fingerprint -sha256 | cut -d= -f2)"
  info "Geldig tot: $(openssl x509 -in "$(root_ca)" -noout -enddate | cut -d= -f2)"
else
  info "Nog niet gemaakt (Caddy maakt het bij de eerste start)."
fi

stap "Publieke ondertekensleutel van de cloud (voor het ontwikkelbestand op de Pi)"
if keys="$(curl -fsS "http://127.0.0.1:$SLINGBAG_API_PORT/v1/cloud-keys" 2>/dev/null)"; then
  printf '%s' "$keys" | python3 -c 'import json,sys
for k in json.load(sys.stdin)["keys"]:
    print("    key_id %s  public_key %s" % (k["key_id"], k["public_key"]))'
else
  info "De API antwoordt niet."
fi
