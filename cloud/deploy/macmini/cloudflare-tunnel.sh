#!/bin/bash
# Zet het slingbag-platform achter een hostnaam van de bestaande Cloudflare Tunnel van deze Mac
# (standaard slingbag.rikstokmans.com). Twee stappen, in deze volgorde:
#
#   cloudflare-tunnel.sh            zet de ingress-regel in ~/.cloudflared/config.yml (met back-up en
#                                   controle) en herstart cloudflared. Nog niets publiek: de hostnaam
#                                   bestaat pas bij stap 2.
#   cloudflare-tunnel.sh --dns      maakt de DNS-route. Dit is de livegang. Maak eerst in het Cloudflare-
#                                   dashboard de Access-toepassing voor de hostnaam (zie README.md).
#
# De hostnaam komt uit het eerste argument zonder --, uit SLINGBAG_PUBLIC_HOST of uit de installatie.
# Veilig om opnieuw te draaien. Raakt de andere hostnamen in de configuratie niet aan.
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

DNS=0
HOST="${SLINGBAG_PUBLIC_HOST:-}"
for arg in "$@"; do
  case "$arg" in
    --dns) DNS=1 ;;
    -h|--help) sed -n '2,14p' "$0"; exit 0 ;;
    -*) fout "Onbekende optie: $arg" ;;
    *) HOST="$arg" ;;
  esac
done
[ -n "$HOST" ] || HOST="slingbag.rikstokmans.com"
[[ "$HOST" =~ ^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$ && "$HOST" == *.* ]] || fout "Ongeldige hostnaam: $HOST"

CF_CONFIG="${CLOUDFLARED_CONFIG:-$HOME/.cloudflared/config.yml}"
CF_LABEL="${CLOUDFLARED_LABEL:-com.cloudflare.cloudflared}"
PORT="${SLINGBAG_TUNNEL_PORT:-8190}"
command -v cloudflared >/dev/null || fout "cloudflared ontbreekt (brew install cloudflared)."
[ -f "$CF_CONFIG" ] || fout "Geen $CF_CONFIG gevonden."
tunnel_id="$(awk '/^tunnel:/ {print $2; exit}' "$CF_CONFIG")"
[ -n "$tunnel_id" ] || fout "Geen 'tunnel:' in $CF_CONFIG."

stap "Ingress-regel voor $HOST in $CF_CONFIG"
if grep -qE "^[[:space:]]*-[[:space:]]*hostname:[[:space:]]*${HOST}[[:space:]]*\$" "$CF_CONFIG"; then
  info "Staat er al; niets gewijzigd."
else
  backup="$CF_CONFIG.bak.$(date +%Y%m%d-%H%M%S)"
  cp -p "$CF_CONFIG" "$backup"
  info "Back-up: $backup"
  tmp="$CF_CONFIG.tmp.$$"
  # De regel komt vlak boven de laatste regel zonder hostnaam (de catch-all, http_status:404).
  awk -v host="$HOST" -v port="$PORT" '
    { lines[NR] = $0 }
    /^[[:space:]]*-[[:space:]]*service:[[:space:]]*http_status:/ { last = NR }
    END {
      if (!last) { exit 2 }
      for (i = 1; i <= NR; i++) {
        if (i == last) {
          print "  # Slingbag-platform (demo): eigen Caddy-ingang op 127.0.0.1, Cloudflare Access ervoor."
          print "  - hostname: " host
          print "    service: http://127.0.0.1:" port
          print ""
        }
        print lines[i]
      }
    }' "$CF_CONFIG" >"$tmp" || { rm -f "$tmp"; fout "Geen catch-all (service: http_status:404) gevonden in $CF_CONFIG; niets gewijzigd."; }
  cat "$tmp" >"$CF_CONFIG"
  rm -f "$tmp"
  if ! cloudflared --config "$CF_CONFIG" tunnel ingress validate; then
    cp -p "$backup" "$CF_CONFIG"
    fout "De nieuwe configuratie is ongeldig; de oude is teruggezet."
  fi
  cloudflared --config "$CF_CONFIG" tunnel ingress rule "https://$HOST/" || true
  info "Ingress-regel toegevoegd."
  if launchctl print "$GUI_DOMAIN/$CF_LABEL" >/dev/null 2>&1; then
    launchctl kickstart -k "$GUI_DOMAIN/$CF_LABEL"
    info "cloudflared herstart ($CF_LABEL)."
  else
    info "LaunchAgent $CF_LABEL niet gevonden: herstart cloudflared zelf."
  fi
fi

if [ "$DNS" = 1 ]; then
  stap "DNS-route: $HOST wijst nu naar de tunnel (livegang)"
  cloudflared tunnel route dns "$tunnel_id" "$HOST"
  info "Klaar: https://$HOST"
else
  stap "Nog niet publiek"
  info "Maak nu in het Cloudflare-dashboard de Access-toepassing voor $HOST (README.md, paragraaf Cloudflare),"
  info "en draai daarna: $0 --dns"
fi
