#!/bin/bash
# Draai dit OP DE PI (Raspberry Pi OS). Zet de slingbag klaar om te koppelen met het platform op de
# Mac mini:
#   1. het rootcertificaat van Caddy op de Mac mini vertrouwen (systeembrede CA-lijst);
#   2. de publieke ondertekensleutel van de cloud en het API-adres in het ontwikkelbestand
#      /etc/slingbag/ontwikkelsleutels.json zetten (van de dienstgebruiker, chmod 600);
#   3. de dienst laten starten met --cloud-ontwikkelsleutels via een systemd-override
#      (/etc/systemd/system/slingbag.service.d/macmini.conf; blijft staan na install-pi.sh).
# Daarna koppel je zoals altijd: koppelmodus op de slingbag (geel en blauw 5 seconden) en de
# koppelcode uit de web-app. Zie cloud/deploy/macmini/README.md.
#
# Gebruik:
#   bash pi-verbind-macmini.sh https://riks-mac-mini.local --ca ~/slingbag-ca.crt
#   bash pi-verbind-macmini.sh https://riks-mac-mini.local --vingerafdruk AB:CD:…   (downloadt het
#        certificaat van http://<host>/slingbag-ca.crt en controleert de vingerafdruk)
#   bash pi-verbind-macmini.sh --verwijder      alles terugdraaien
# Opties: --ca-url URL (ander downloadadres), --dienst NAAM (standaard slingbag).
set -euo pipefail

BASE="" CA_FILE="" CA_URL="" FINGERPRINT="" SERVICE="slingbag" REMOVE=0
while [ $# -gt 0 ]; do
  case "$1" in
    --ca) CA_FILE="$2"; shift ;;
    --ca-url) CA_URL="$2"; shift ;;
    --vingerafdruk) FINGERPRINT="$2"; shift ;;
    --dienst) SERVICE="$2"; shift ;;
    --verwijder) REMOVE=1 ;;
    -h|--help) sed -n '2,20p' "$0"; exit 0 ;;
    https://*) BASE="${1%/}" ;;
    *) echo "Onbekende optie: $1 (zie --help)" >&2; exit 2 ;;
  esac
  shift
done

step() { printf '\n==> %s\n' "$*"; }
die() { echo "FOUT: $*" >&2; exit 1; }

CA_DEST="/usr/local/share/ca-certificates/slingbag-macmini.crt"
KEYS_DIR="/etc/slingbag"
KEYS_FILE="$KEYS_DIR/ontwikkelsleutels.json"
DROPIN_DIR="/etc/systemd/system/$SERVICE.service.d"
DROPIN="$DROPIN_DIR/macmini.conf"

command -v systemctl >/dev/null || die "Dit script is voor de Pi (systemd)."
SUDO=""; [ "$(id -u)" = 0 ] || SUDO="sudo"

if [ "$REMOVE" = 1 ]; then
  step "Koppeling met de Mac mini terugdraaien"
  $SUDO rm -f "$DROPIN" "$KEYS_FILE"
  $SUDO rmdir "$DROPIN_DIR" 2>/dev/null || true
  $SUDO rm -f "$CA_DEST"
  $SUDO update-ca-certificates --fresh >/dev/null
  $SUDO systemctl daemon-reload
  $SUDO systemctl restart "$SERVICE"
  echo "Klaar. Een bestaande koppeling ontkoppel je in de lokale app (in koppelmodus)."
  exit 0
fi

[ -n "$BASE" ] || die "Geef het API-adres, bijvoorbeeld https://riks-mac-mini.local (zie status.sh op de Mac mini)."
UNIT="/etc/systemd/system/$SERVICE.service"
[ -f "$UNIT" ] || die "$UNIT niet gevonden; installeer eerst de slingbag (deploy/install-pi.sh)."
SERVICE_USER="$(systemctl show -p User --value "$SERVICE")"
[ -n "$SERVICE_USER" ] || SERVICE_USER="root"
EXEC="$(grep -m1 '^ExecStart=' "$UNIT" | cut -d= -f2-)"
[ -n "$EXEC" ] || die "Geen ExecStart in $UNIT."

norm() { tr -d ':' | tr '[:lower:]' '[:upper:]'; }

step "Rootcertificaat van de Mac mini"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
if [ -n "$CA_FILE" ]; then
  cp "$CA_FILE" "$TMP/ca.crt"
else
  [ -n "$FINGERPRINT" ] || die "Downloaden gaat over gewone HTTP: geef --vingerafdruk (SHA-256 uit status.sh op de Mac mini) of kopieer het bestand en gebruik --ca."
  host="${BASE#https://}"; host="${host%%/*}"; host="${host%%:*}"
  curl -fsS --max-time 10 -o "$TMP/ca.crt" "${CA_URL:-http://$host/slingbag-ca.crt}" \
    || die "Downloaden mislukt. Kopieer root.crt met scp en gebruik --ca."
fi
openssl x509 -in "$TMP/ca.crt" -noout >/dev/null 2>&1 || die "Dit is geen geldig certificaat."
actual="$(openssl x509 -in "$TMP/ca.crt" -noout -fingerprint -sha256 | cut -d= -f2)"
echo "    SHA-256: $actual"
if [ -n "$FINGERPRINT" ] && [ "$(printf '%s' "$actual" | norm)" != "$(printf '%s' "$FINGERPRINT" | norm)" ]; then
  die "De vingerafdruk klopt niet met wat je opgaf. Niet vertrouwd."
fi
$SUDO install -m 644 -o root -g root "$TMP/ca.crt" "$CA_DEST"
$SUDO update-ca-certificates >/dev/null
echo "    Geïnstalleerd in $CA_DEST (update-ca-certificates)."

step "HTTPS naar $BASE controleren"
curl -fsS --max-time 10 "$BASE/healthz" >/dev/null || die "Geen HTTPS-verbinding met $BASE/healthz. Klopt het adres en draait de Mac mini?"
python3 - "$BASE" <<'PY' || die "Python vertrouwt het certificaat niet."
import sys, urllib.request
urllib.request.urlopen(sys.argv[1] + "/readyz", timeout=10).read()
PY
echo "    curl en Python vertrouwen de Mac mini."

step "Ontwikkelbestand $KEYS_FILE"
python3 - "$BASE" >"$TMP/keys.json" <<'PY'
import json, sys, urllib.request
base = sys.argv[1]
keys = json.load(urllib.request.urlopen(base + "/v1/cloud-keys", timeout=10))["keys"]
if not keys:
    sys.exit("geen cloudsleutels ontvangen")
for k in keys:
    print(f"    sleutel {k['key_id']}: {k['public_key']}", file=sys.stderr)
print(json.dumps({"keys": [{"key_id": k["key_id"], "public_key": k["public_key"]} for k in keys],
                  "api_bases": [base]}, indent=2))
PY
$SUDO install -d -m 755 -o root -g root "$KEYS_DIR"
# Van de dienstgebruiker en chmod 600: de dienst draait niet als root en moet het kunnen lezen.
# identity.py negeert het bestand als groep of anderen rechten hebben of als het een link is.
$SUDO install -m 600 -o "$SERVICE_USER" -g "$(id -gn "$SERVICE_USER")" "$TMP/keys.json" "$KEYS_FILE"
echo "    Eigenaar $SERVICE_USER, chmod 600; API-adres $BASE."

step "Dienst $SERVICE met --cloud-ontwikkelsleutels"
case "$EXEC" in
  *--cloud-ontwikkelsleutels*) NEW_EXEC="$EXEC" ;;
  *) NEW_EXEC="$EXEC --cloud-ontwikkelsleutels $KEYS_FILE" ;;
esac
$SUDO install -d -m 755 "$DROPIN_DIR"
printf '# Gemaakt door pi-verbind-macmini.sh: koppelen met het platform op de Mac mini.\n[Service]\nExecStart=\nExecStart=%s\n' \
  "$NEW_EXEC" | $SUDO tee "$DROPIN" >/dev/null
$SUDO systemctl daemon-reload
$SUDO systemctl restart "$SERVICE"
echo "    $DROPIN"

step "Controle"
port="$(printf '%s' "$NEW_EXEC" | sed -n 's/.*--poort \([0-9]*\).*/\1/p')"
local_app="http://127.0.0.1:${port:-8080}"
for _ in $(seq 1 30); do
  curl -fsS "$local_app/api/cloud" -o "$TMP/cloud.json" 2>/dev/null && break
  sleep 1
done
python3 - "$TMP/cloud.json" <<'PY' || echo "    De lokale app antwoordt nog niet; kijk met: journalctl -u slingbag -n 50"
import json, sys
ov = json.load(open(sys.argv[1]))
print("    Ontwikkelsleutels:", ov.get("ontwikkelsleutels") or "-")
print("    Vertrouwde sleutels:", ", ".join(k["key_id"] for k in ov.get("sleutels", [])) or "geen")
print("    API-adres:", ov.get("api_adres") or "-")
print("    Gekoppeld:", "ja" if ov.get("gekoppeld") else "nee")
PY

cat <<EOF

Klaar. Koppelen:
  1. Maak in de web-app ($BASE) bij de cliënt een koppelcode.
  2. Zet de slingbag in koppelmodus: geel en blauw samen 5 seconden vasthouden.
  3. Open de lokale app van de slingbag (http://$(hostname).local), kaart Cloud, vul de code in en kies Koppelen.
EOF
