#!/usr/bin/env bash
# Rooktest van het hele platform op één computer, zonder Docker en zonder echte AI-aanroepen:
# wegwerp-PostgreSQL + Go-API (dev) + nep-OpenRouter + een gesimuleerde slingbag
# (python -m slingbag --simulatie).
# Alles staat in één tijdelijke map en wordt na afloop gestopt. Zie docs/e2e-rooktest.md.
#
# Gebruik (vanuit de root van de repository):
#   cloud/e2e/rooktest.sh
# Variabelen:
#   PYTHON         Python met flask (en liefst websockets + cryptography); standaard python3
#   ROOKTEST_DIR   werkmap; standaard een nieuwe map onder $TMPDIR
#   BEWAAR=1       werkmap (logs, database) niet opruimen
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PYTHON="${PYTHON:-python3}"
WORK="${ROOKTEST_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/slingbag-rooktest.XXXXXX")}"
mkdir -p "$WORK"

for bin in initdb pg_ctl psql go; do
  command -v "$bin" >/dev/null || { echo "$bin ontbreekt in PATH (macOS: export PATH=/opt/homebrew/bin:\$PATH)"; exit 2; }
done

free_port() { "$PYTHON" -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()'; }
PGPORT="$(free_port)"
APIPORT="$(free_port)"
ORPORT="$(free_port)"
PIPORT="$(free_port)"
ORPORT="$(free_port)"

API_PID=""
PI_PID=""
OR_PID=""
cleanup() {
  set +e
  [ -n "$PI_PID" ] && kill "$PI_PID" 2>/dev/null && wait "$PI_PID" 2>/dev/null
  [ -n "$API_PID" ] && kill "$API_PID" 2>/dev/null && wait "$API_PID" 2>/dev/null
  [ -n "$OR_PID" ] && kill "$OR_PID" 2>/dev/null && wait "$OR_PID" 2>/dev/null
  pg_ctl -D "$WORK/pg" -m fast -w stop >/dev/null 2>&1
  if [ "${BEWAAR:-}" = "1" ]; then
    echo "Werkmap bewaard: $WORK"
  else
    rm -rf "$WORK"
  fi
}
trap cleanup EXIT INT TERM

echo "== PostgreSQL starten (poort $PGPORT)"
initdb -D "$WORK/pg" -U postgres --auth=trust -E UTF8 --locale=C >"$WORK/initdb.log"
pg_ctl -D "$WORK/pg" -l "$WORK/postgres.log" -w \
  -o "-p $PGPORT -k $WORK -c listen_addresses=127.0.0.1 -c fsync=off" start >/dev/null
psql -h 127.0.0.1 -p "$PGPORT" -U postgres -q -v ON_ERROR_STOP=1 <<'SQL'
CREATE DATABASE slingbag;
-- Inlogrol van de API: geen eigenaar en geen superuser, zodat RLS altijd geldt.
CREATE ROLE slingbag_app NOLOGIN;
CREATE ROLE slingbag_api LOGIN PASSWORD 'rooktest' NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app;
SQL

echo "== Nep-OpenRouter starten (poort $ORPORT): vaste antwoorden, geen echte AI"
"$PYTHON" "$ROOT/cloud/e2e/nep_openrouter.py" --poort "$ORPORT" --log "$WORK/openrouter.jsonl" &
OR_PID=$!

echo "== Go-API bouwen en starten in dev-modus (poort $APIPORT)"
(cd "$ROOT/cloud/api" && go build -o "$WORK/api" ./cmd/api)
SIGNING_KEY="$("$PYTHON" -c 'import secrets; print(secrets.token_hex(32))')"
API_ENV=dev \
HTTP_ADDR="127.0.0.1:$APIPORT" \
API_PUBLIC_URL="http://127.0.0.1:$APIPORT" \
DATABASE_URL="postgres://slingbag_api:rooktest@127.0.0.1:$PGPORT/slingbag?sslmode=disable" \
MIGRATE_DATABASE_URL="postgres://postgres@127.0.0.1:$PGPORT/slingbag?sslmode=disable" \
CLOUD_SIGNING_KEY="$SIGNING_KEY" CLOUD_SIGNING_KEY_ID="rooktest-1" \
LOG_FORMAT=text TRENDS_SCHEDULER=uit \
AI_DEVICE_RATE_PER_MIN=6000 AI_DEVICE_BURST=500 \
OPENROUTER_API_KEY="nep-sleutel-rooktest" OPENROUTER_BASE_URL="http://127.0.0.1:$ORPORT/api/v1" \
  "$WORK/api" >"$WORK/api.log" 2>&1 &
API_PID=$!

echo "== Gesimuleerde slingbag starten (poort $PIPORT, zonder eigen OpenRouter-sleutel)"
# Nep-Piper met een leeg stemmodel: de slingbag doorloopt zijn gewone flow met stille spraak.
mkdir -p "$WORK/pi" "$WORK/stemmen"
for voice in nl_NL-pim-medium en_US-lessac-medium; do : >"$WORK/stemmen/$voice.onnx"; done
# De slingbag vertrouwt de sleutel en het adres van deze lokale API alleen via een ontwikkelbestand
# (--cloud-ontwikkelsleutels, chmod 600). Een echte slingbag kent alleen slingbag/cloud_keys.json;
# via de lokale app of een instellingenpakket kan niemand een sleutel toevoegen.
(umask 077 && cd "$ROOT" && "$PYTHON" - "$SIGNING_KEY" "http://127.0.0.1:$APIPORT" >"$WORK/ontwikkelsleutels.json" <<'PY'
import json, sys
from slingbag.cloud import ed25519
from slingbag.cloud.canonical import b64url
seed, base = bytes.fromhex(sys.argv[1]), sys.argv[2]
print(json.dumps({"keys": [{"key_id": "rooktest-1", "public_key": b64url(ed25519.public_key(seed))}], "api_bases": [base]}))
PY
)
chmod 600 "$WORK/ontwikkelsleutels.json"
(cd "$ROOT" && exec env -u OPENROUTER_API_KEY "$PYTHON" -m slingbag --simulatie \
  --cloud-ontwikkelsleutels "$WORK/ontwikkelsleutels.json" --data "$WORK/pi" \
  --piper "$ROOT/cloud/e2e/nep-piper" --stemmen "$WORK/stemmen" \
  --host 127.0.0.1 --poort "$PIPORT" --microfoon geen >"$WORK/pi.log" 2>&1) &
PI_PID=$!

echo "== Rooktest"
set +e
(cd "$ROOT" && "$PYTHON" cloud/e2e/rooktest.py --api "http://127.0.0.1:$APIPORT" --pi "http://127.0.0.1:$PIPORT" \
  --openrouter-log "$WORK/openrouter.jsonl" --pi-data "$WORK/pi")
STATUS=$?
set -e
if [ $STATUS -ne 0 ]; then
  echo "-- laatste regels api.log"; tail -n 30 "$WORK/api.log"
  echo "-- laatste regels pi.log"; tail -n 30 "$WORK/pi.log"
fi
exit $STATUS
