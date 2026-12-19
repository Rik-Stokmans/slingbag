#!/bin/bash
# Gezondheidscontrole van het slingbag-platform op de Mac mini: PostgreSQL, de API (/healthz en
# /readyz, rechtstreeks en via Caddy), HTTPS met het eigen rootcertificaat, de WebSocket-route en
# de web-app. Stopt met exitcode 1 als iets faalt. Toont geen geheimen.
# Gebruik: cloud/deploy/macmini/gezondheid.sh
set -uo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

fouten=0
ok() { printf '  OK    %s\n' "$*"; }
nok() { printf '  FOUT  %s\n' "$*"; fouten=$((fouten + 1)); }
check() { local naam="$1"; shift; if "$@" >/dev/null 2>&1; then ok "$naam"; else nok "$naam"; fi; }

CA="$(root_ca)"
ip="$(huidig_ip)"
API="http://127.0.0.1:$SLINGBAG_API_PORT"

# curl naar een HTTPS-adres op deze Mac met het rootcertificaat van Caddy. Voor de hostnaam houdt
# --resolve de controle los van mDNS; hostnaam en certificaat worden wel echt gecontroleerd.
https_curl() {
  local host="$1" path="$2" resolve=()
  shift 2
  # Een IP-adres rechtstreeks: zonder SNI kiest Caddy het certificaat bij het adres van de verbinding.
  [[ "$host" =~ ^[0-9.]+$ ]] || resolve=(--resolve "$host:$SLINGBAG_HTTPS_PORT:127.0.0.1")
  curl -fsS --max-time 10 --cacert "$CA" ${resolve[@]+"${resolve[@]}"} "$@" "$(https_url "$host")$path"
}
index_ok() { https_curl "$1" / | grep -q '<div id="root"'; }

echo "Gezondheid van het slingbag-platform ($SLINGBAG_HOME)"

check "LaunchAgent $API_LABEL draait" test -n "$(agent_pid "$API_LABEL")"
check "LaunchAgent $CADDY_LABEL draait" test -n "$(agent_pid "$CADDY_LABEL")"

check "PostgreSQL antwoordt ($SLINGBAG_PG_HOST:$SLINGBAG_PG_PORT)" \
  pg_isready -q -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT"
# Inloggen als de app-rol van de API (zonder het wachtwoord te tonen).
check "Database $SLINGBAG_DB bereikbaar als ${SLINGBAG_DB}_api" \
  psql -X -q -At "$DATABASE_URL" -c "SELECT 1"
check "API-rol is geen superuser en omzeilt RLS niet" test "$(psql -X -q -At "$DATABASE_URL" \
  -c "SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname = current_user" 2>/dev/null)" = "f"

check "API /healthz (rechtstreeks)" curl -fsS --max-time 5 "$API/healthz"
check "API /readyz (rechtstreeks, met database)" curl -fsS --max-time 5 "$API/readyz"
check "API luistert alleen op 127.0.0.1" test -z "$(lsof -nP -iTCP:"$SLINGBAG_API_PORT" -sTCP:LISTEN 2>/dev/null \
  | awk 'NR > 1 && $9 !~ /^127\.0\.0\.1:/')"

if [ -f "$CA" ]; then
  ok "rootcertificaat van Caddy aanwezig"
else
  nok "rootcertificaat van Caddy ontbreekt ($CA)"
fi

hosts="$SLINGBAG_HOSTNAME"
[ -n "$ip" ] && hosts="$hosts $ip"
for host in $hosts; do
  check "HTTPS $host: /healthz via Caddy" https_curl "$host" /healthz
  check "HTTPS $host: /readyz via Caddy" https_curl "$host" /readyz
  check "HTTPS $host: web-app (index.html)" index_ok "$host"
done
check "web-app: service worker (sw.js)" https_curl "$SLINGBAG_HOSTNAME" /sw.js
check "web-app: route van de app valt terug op index.html" https_curl "$SLINGBAG_HOSTNAME" /clienten
check "API-route via Caddy (/v1/cloud-keys)" https_curl "$SLINGBAG_HOSTNAME" /v1/cloud-keys

# WebSocket: zonder token hoort de API te weigeren (401), niet Caddy (404/502).
ws_status="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 --http1.1 --cacert "$CA" \
  --resolve "$SLINGBAG_HOSTNAME:$SLINGBAG_HTTPS_PORT:127.0.0.1" \
  -H 'Connection: Upgrade' -H 'Upgrade: websocket' -H 'Sec-WebSocket-Version: 13' \
  -H 'Sec-WebSocket-Key: c2xpbmdiYWctY29udHJvbGU=' -H 'Sec-WebSocket-Protocol: slingbag.v1' \
  "$(https_url "$SLINGBAG_HOSTNAME")/v1/live/ws" 2>/dev/null)"
if [ "$ws_status" = "401" ]; then ok "WebSocket /v1/live/ws bereikt de API (401 zonder token)"; else nok "WebSocket /v1/live/ws gaf $ws_status (verwacht 401)"; fi

# De ingang voor cloudflared (gewone HTTP op 127.0.0.1).
TUNNEL="http://127.0.0.1:${SLINGBAG_TUNNEL_PORT:-8190}"
check "Tunnelingang $TUNNEL: /readyz" curl -fsS --max-time 5 "$TUNNEL/readyz"
check "Tunnelingang: web-app (index.html)" test -n "$(curl -fsS --max-time 5 "$TUNNEL/" | grep '<div id="root"')"
check "Tunnelingang luistert alleen op 127.0.0.1" test -z "$(lsof -nP -iTCP:"${SLINGBAG_TUNNEL_PORT:-8190}" -sTCP:LISTEN 2>/dev/null \
  | awk 'NR > 1 && $9 !~ /^127\.0\.0\.1:/')"
check "Tunnelingang geeft het rootcertificaat niet weg" test -z "$(curl -s --max-time 5 "$TUNNEL/slingbag-ca.crt" | grep 'BEGIN CERTIFICATE')"
if [ -n "${DEMO_PASSWORD:-}" ]; then
  # Demo-omgeving: inloggen zonder (goed) wachtwoord en als onbekende medewerker moet geweigerd worden.
  demo_status() {
    curl -s -o /dev/null -w '%{http_code}' --max-time 10 -X POST "$API/v1/auth/dev/login" \
      -H 'Content-Type: application/json' -d "$1"
  }
  check "Demo: inloggen zonder wachtwoord wordt geweigerd" \
    test "$(demo_status '{"email":"beheerder@demozorg.example","org_slug":"demo-zorg","role":"admin"}')" = "401"
  check "Demo: onbekende medewerker krijgt geen eigen organisatie" \
    test "$(demo_status '{"email":"x@example.org","org_slug":"geen-demo","role":"admin"}')" = "401"
fi

http_status="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 "http://127.0.0.1:$SLINGBAG_HTTP_PORT/slingbag-ca.crt" 2>/dev/null)"
if [ "$http_status" = "200" ]; then ok "rootcertificaat via HTTP (/slingbag-ca.crt)"; else nok "rootcertificaat via HTTP gaf $http_status"; fi

if [ "$fouten" -gt 0 ]; then
  echo "$fouten controle(s) mislukt. Logs: cloud/deploy/macmini/logs.sh"
  exit 1
fi
echo "Alles in orde."
