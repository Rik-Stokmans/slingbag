#!/usr/bin/env bash
# Zet het Cloudflare Access-servicetoken op de Pi, zodat de slingbag door Cloudflare Access heen kan naar
# https://slingbag.rikstokmans.com. Het token komt nooit in de repository; het bestand is alleen voor de dienst.
#
# Gebruik (op de Pi):
#   SLINGBAG_CF_ACCESS_CLIENT_ID='xxxx.access' SLINGBAG_CF_ACCESS_CLIENT_SECRET='…' bash ~/slingbag/deploy/pi-cloud-toegang.sh
#   bash ~/slingbag/deploy/pi-cloud-toegang.sh --verwijder
# Zonder de variabelen vraagt het script ernaar (het geheim wordt niet getoond). Zie docs/cloudflare-access.md.
set -euo pipefail

SERVICE="${SLINGBAG_SERVICE:-slingbag}"
FILE="/etc/slingbag/cloud-toegang.json"
SUDO=""; [ "$(id -u)" = 0 ] || SUDO="sudo"

if [ "${1:-}" = "--verwijder" ]; then
  $SUDO rm -f "$FILE"
  $SUDO systemctl restart "$SERVICE" 2>/dev/null || true
  echo "Servicetoken verwijderd."
  exit 0
fi

SERVICE_USER="$(systemctl show -p User --value "$SERVICE" 2>/dev/null || true)"
[ -n "$SERVICE_USER" ] || SERVICE_USER="$(id -un)"

ID="${SLINGBAG_CF_ACCESS_CLIENT_ID:-}"
SECRET="${SLINGBAG_CF_ACCESS_CLIENT_SECRET:-}"
[ -n "$ID" ] || read -r -p "CF-Access-Client-Id: " ID
if [ -z "$SECRET" ]; then read -r -s -p "CF-Access-Client-Secret: " SECRET; echo; fi
[[ "$ID" =~ ^[A-Za-z0-9._-]{8,200}$ ]] || { echo "FOUT: ongeldige client-id." >&2; exit 1; }
[[ "$SECRET" =~ ^[A-Za-z0-9._-]{16,200}$ ]] || { echo "FOUT: ongeldig geheim." >&2; exit 1; }

TMP="$(mktemp)"; trap 'rm -f "$TMP"' EXIT
chmod 600 "$TMP"
printf '{"client_id": "%s", "client_secret": "%s"}\n' "$ID" "$SECRET" > "$TMP"
$SUDO install -d -m 755 -o root -g root /etc/slingbag
# Van de dienstgebruiker en chmod 600: de dienst draait niet als root; slingbag/cloud/toegang.py negeert
# het bestand als groep of anderen rechten hebben of als het een link is.
$SUDO install -m 600 -o "$SERVICE_USER" -g "$(id -gn "$SERVICE_USER")" "$TMP" "$FILE"
$SUDO systemctl restart "$SERVICE" 2>/dev/null || echo "LET OP: dienst niet herstart (nog niet geïnstalleerd?)."
echo "Servicetoken opgeslagen in $FILE (eigenaar $SERVICE_USER, chmod 600); dienst herstart."
