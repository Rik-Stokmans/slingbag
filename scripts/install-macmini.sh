#!/bin/bash
# Zet de slingbag-demo op deze Mac mini neer, in één opdracht, vanuit een checkout van de repository:
#
#   scripts/install-macmini.sh            installeren of bijwerken: database, API, web-app, Caddy,
#                                         LaunchAgents, demo-organisatie met voorbeeldgegevens en de
#                                         ingress-regel voor Cloudflare Tunnel. Toont daarna de logins.
#   scripts/install-macmini.sh --dns      livegang: maakt de DNS-route naar de tunnel. Doe dit pas
#                                         nadat de Cloudflare Access-toepassing bestaat.
#   scripts/install-macmini.sh --zonder-tunnel   alleen lokaal (geen aanpassing van cloudflared)
#
# Instellingen (omgevingsvariabelen, allemaal optioneel):
#   SLINGBAG_PUBLIC_HOST   publieke hostnaam   standaard slingbag.rikstokmans.com
#   DEMO_PASSWORD          zelf gekozen demowachtwoord (minstens 12 tekens), alleen bij de eerste keer
#   OPENROUTER_API_KEY     zet de AI-functies aan (kost echt geld); standaard leeg = geen AI
# De rest staat in cloud/deploy/macmini/README.md. Alles komt in ~/slingbag-cloud; geheimen staan in
# ~/slingbag-cloud/env (chmod 600) en niet in de repository.
set -euo pipefail

SCRIPTS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MACMINI="$SCRIPTS_DIR/../cloud/deploy/macmini"
export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:$PATH"
export SLINGBAG_PUBLIC_HOST="${SLINGBAG_PUBLIC_HOST:-slingbag.rikstokmans.com}"

TUNNEL=1
DNS=0
for arg in "$@"; do
  case "$arg" in
    --dns) DNS=1 ;;
    --zonder-tunnel) TUNNEL=0 ;;
    -h|--help) sed -n '2,16p' "$0"; exit 0 ;;
    *) echo "Onbekende optie: $arg" >&2; exit 1 ;;
  esac
done

if [ "$DNS" = 1 ]; then
  exec bash "$MACMINI/cloudflare-tunnel.sh" --dns
fi

echo "==> Benodigdheden"
missing=()
for bin in go node npm caddy psql pg_isready openssl curl rsync; do
  command -v "$bin" >/dev/null || missing+=("$bin")
done
if [ "${#missing[@]}" -gt 0 ]; then
  echo "Ontbrekend: ${missing[*]}" >&2
  echo "Installeer met: brew install go node caddy postgresql@16" >&2
  exit 1
fi
if [ "$TUNNEL" = 1 ] && ! command -v cloudflared >/dev/null; then
  echo "cloudflared ontbreekt (brew install cloudflared), of gebruik --zonder-tunnel." >&2
  exit 1
fi
if ! pg_isready -q -h 127.0.0.1 -p 5432; then
  echo "    PostgreSQL draait niet; starten via Homebrew."
  brew services start postgresql@16
  for _ in $(seq 1 30); do pg_isready -q -h 127.0.0.1 -p 5432 && break; sleep 1; done
fi

# Met bash aangeroepen, zodat het ook werkt als de uitvoerbit na het uitpakken ontbreekt.
bash "$MACMINI/setup.sh"

if [ "$TUNNEL" = 1 ]; then
  bash "$MACMINI/cloudflare-tunnel.sh"
fi

bash "$MACMINI/toon-demo-login.sh"

cat <<EOF

==> Wat nog moet voor de publieke URL (eenmalig, in het Cloudflare-dashboard)
    1. Zero Trust > Access > Applications > Add > Self-hosted, hostnaam $SLINGBAG_PUBLIC_HOST,
       policy Allow met jouw e-mailadres (en dat van wie mag meekijken).
    2. Daarna: $0 --dns
    Zonder Access beschermt alleen het demowachtwoord de site; wacht dus met stap 2 tot Access er is.
EOF
