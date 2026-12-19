#!/bin/bash
# Draait de rooktest (cloud/e2e/rooktest.py) tegen een geïnstalleerde instantie op deze Mac mini,
# dus via Caddy, HTTPS en de WebSocket achter Caddy, met een gesimuleerde slingbag die het
# rootcertificaat van Caddy vertrouwt.
#
# Alleen voor een TESTINSTANTIE: de rooktest maakt een organisatie, cliënten en apparaten aan, en de
# AI-stappen hebben een nep-OpenRouter nodig. Zet zo'n instantie op met een eigen database, poorten
# en label, en met SLINGBAG_NEP_OPENROUTER_PORT (zie README.md, paragraaf Testinstantie).
#
# Gebruik: SLINGBAG_HOME=<map van de testinstantie> PYTHON=<python met flask, waitress, websockets> \
#            cloud/deploy/macmini/rooktest.sh
# BEWAAR=1 laat de werkmap (logs, datamap van de slingbag) staan.
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

PYTHON="${PYTHON:-python3}"
[ -n "${SLINGBAG_NEP_OPENROUTER_PORT:-}" ] \
  || fout "Deze instantie praat niet met een nep-OpenRouter. Draai de rooktest alleen tegen een testinstantie (README.md)."
"$PYTHON" -c 'import flask, waitress, websockets' 2>/dev/null \
  || fout "$PYTHON mist flask, waitress of websockets (python3 -m venv … && pip install flask waitress websockets)."
CA="$(root_ca)"
[ -f "$CA" ] || fout "Rootcertificaat van Caddy ontbreekt; draait Caddy?"
BASE="$API_PUBLIC_URL"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/slingbag-macmini-rooktest.XXXXXX")"
OR_PID="" PI_PID=""
# shellcheck disable=SC2329  # via trap
cleanup() {
  set +e
  [ -n "$PI_PID" ] && kill "$PI_PID" 2>/dev/null && wait "$PI_PID" 2>/dev/null
  [ -n "$OR_PID" ] && kill "$OR_PID" 2>/dev/null && wait "$OR_PID" 2>/dev/null
  if [ "${BEWAAR:-}" = "1" ]; then echo "Werkmap bewaard: $WORK"; else rm -rf "$WORK"; fi
}
trap cleanup EXIT INT TERM

# Python (urllib en websockets) vertrouwt zo alleen het rootcertificaat van Caddy, zoals de Pi.
export SSL_CERT_FILE="$CA"

echo "== Nep-OpenRouter op 127.0.0.1:$SLINGBAG_NEP_OPENROUTER_PORT"
"$PYTHON" "$REPO_ROOT/cloud/e2e/nep_openrouter.py" --poort "$SLINGBAG_NEP_OPENROUTER_PORT" --log "$WORK/openrouter.jsonl" &
OR_PID=$!

echo "== Ontwikkelbestand voor de slingbag: sleutel van $BASE/v1/cloud-keys"
(umask 077 && "$PYTHON" - "$BASE" >"$WORK/ontwikkelsleutels.json" <<'PY'
import json, sys, urllib.request
base = sys.argv[1]
keys = json.load(urllib.request.urlopen(base + "/v1/cloud-keys", timeout=10))["keys"]
print(json.dumps({"keys": [{"key_id": k["key_id"], "public_key": k["public_key"]} for k in keys],
                  "api_bases": [base]}))
PY
)
chmod 600 "$WORK/ontwikkelsleutels.json"

PIPORT="$("$PYTHON" -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
echo "== Gesimuleerde slingbag op 127.0.0.1:$PIPORT"
mkdir -p "$WORK/pi" "$WORK/stemmen"
for voice in nl_NL-pim-medium en_US-lessac-medium; do : >"$WORK/stemmen/$voice.onnx"; done
(cd "$REPO_ROOT" && exec env -u OPENROUTER_API_KEY "$PYTHON" -m slingbag --simulatie \
  --cloud-ontwikkelsleutels "$WORK/ontwikkelsleutels.json" --data "$WORK/pi" \
  --piper "$REPO_ROOT/cloud/e2e/nep-piper" --stemmen "$WORK/stemmen" \
  --host 127.0.0.1 --poort "$PIPORT" --microfoon geen >"$WORK/pi.log" 2>&1) &
PI_PID=$!

echo "== Rooktest tegen $BASE"
set +e
(cd "$REPO_ROOT" && "$PYTHON" cloud/e2e/rooktest.py --api "$BASE" --pi "http://127.0.0.1:$PIPORT" \
  --openrouter-log "$WORK/openrouter.jsonl" --pi-data "$WORK/pi")
STATUS=$?
set -e
if [ $STATUS -ne 0 ]; then
  echo "-- laatste regels pi.log"; tail -n 30 "$WORK/pi.log"
  echo "-- laatste regels api.log"; tail -n 30 "$SLINGBAG_HOME/logs/api.log"
fi
exit $STATUS
