#!/bin/bash
# Zet het slingbag-platform op de Mac mini neer: database en rollen in de bestaande Homebrew-
# PostgreSQL, geheimen in ~/slingbag-cloud/env (chmod 600), Go-API en web-app gebouwd en
# geïnstalleerd onder ~/slingbag-cloud, en twee LaunchAgents (API en Caddy).
#
# Veilig om opnieuw te draaien: bestaande geheimen, database en gegevens blijven staan; de software
# wordt opnieuw gebouwd en de diensten herstart. Zie README.md.
#
# Gebruik (vanuit een checkout van de repository):
#   cloud/deploy/macmini/setup.sh                 alles: database, bouwen, installeren, starten
#   cloud/deploy/macmini/setup.sh --zonder-start  wel installeren, niet (her)starten
#
# Instellingen (omgevingsvariabelen; een waarde die je meegeeft wint van ~/slingbag-cloud/env):
#   SLINGBAG_HOME        installatiemap                          standaard ~/slingbag-cloud
#   SLINGBAG_DB          naam van de database (ook voorvoegsel   standaard slingbag
#                        van de rollen <db>_owner en <db>_api)
#   SLINGBAG_LABEL       voorvoegsel van de launchd-labels        standaard nl.slingbag.cloud
#   SLINGBAG_HOSTNAME    hostnaam in het certificaat              standaard <LocalHostName>.local
#   SLINGBAG_EXTRA_HOSTS extra hostnamen, met spaties ertussen    standaard leeg
#   SLINGBAG_LAN_IP      IP-adres in het certificaat, of auto     standaard auto
#   SLINGBAG_HTTPS_PORT  HTTPS-poort van Caddy                    standaard 443
#   SLINGBAG_HTTP_PORT   HTTP-poort (CA-certificaat, doorsturen)  standaard 80
#   SLINGBAG_API_PORT    poort van de API op 127.0.0.1            standaard 8180
#   SLINGBAG_PG_HOST, SLINGBAG_PG_PORT   PostgreSQL               standaard 127.0.0.1, 5432
#   SLINGBAG_TUNNEL_PORT poort op 127.0.0.1 voor cloudflared        standaard 8190
#   SLINGBAG_PUBLIC_HOST publieke hostnaam via de tunnel (alleen     standaard leeg
#                        voor de weergave in status.sh)
#   SLINGBAG_DEMO        aan = demo-omgeving: demo-login met wachtwoord, demo-organisatie en
#                        voorbeeldgegevens; uit = open ontwikkel-login   standaard aan
#   SLINGBAG_NEP_OPENROUTER_PORT  alleen voor een testinstantie: de API praat dan met
#                        cloud/e2e/nep_openrouter.py op deze poort (rooktest.sh)
set -euo pipefail

# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"

START=1
for arg in "$@"; do
  case "$arg" in
    --zonder-start) START=0 ;;
    -h|--help) sed -n '2,34p' "$0"; exit 0 ;;
    *) fout "Onbekende optie: $arg" ;;
  esac
done

stap "Benodigdheden controleren"
for bin in go node npm caddy psql pg_isready openssl curl rsync; do
  command -v "$bin" >/dev/null || fout "$bin ontbreekt (brew install …; zie README.md)."
done
info "go $(go env GOVERSION), node $(node --version), $(caddy version | cut -d' ' -f1)"

# --- instellingen bepalen --------------------------------------------------------------------
CONFIG_VARS="SLINGBAG_DB SLINGBAG_LABEL SLINGBAG_HOSTNAME SLINGBAG_EXTRA_HOSTS SLINGBAG_LAN_IP
SLINGBAG_HTTPS_PORT SLINGBAG_HTTP_PORT SLINGBAG_API_PORT SLINGBAG_PG_HOST SLINGBAG_PG_PORT
SLINGBAG_NEP_OPENROUTER_PORT SLINGBAG_TUNNEL_PORT SLINGBAG_PUBLIC_HOST SLINGBAG_DEMO"
for v in $CONFIG_VARS; do
  if [ -n "${!v+x}" ]; then printf -v "MEEGEGEVEN_$v" '%s' "${!v}"; else printf -v "MEEGEGEVEN_$v" '%s' "__niet__"; fi
done
if [ -f "$ENV_FILE" ]; then
  info "Bestaande instellingen gevonden in $ENV_FILE (geheimen blijven gelijk)."
  set -a
  # shellcheck disable=SC1090
  . "$ENV_FILE"
  set +a
fi
for v in $CONFIG_VARS; do
  m="MEEGEGEVEN_$v"
  [ "${!m}" = "__niet__" ] || printf -v "$v" '%s' "${!m}"
done

default_host="$(scutil --get LocalHostName 2>/dev/null || hostname -s)"
: "${SLINGBAG_DB:=slingbag}"
: "${SLINGBAG_LABEL:=nl.slingbag.cloud}"
: "${SLINGBAG_HOSTNAME:=$(printf '%s.local' "$default_host" | tr '[:upper:]' '[:lower:]')}"
: "${SLINGBAG_EXTRA_HOSTS:=}"
: "${SLINGBAG_LAN_IP:=auto}"
: "${SLINGBAG_HTTPS_PORT:=443}"
: "${SLINGBAG_HTTP_PORT:=80}"
: "${SLINGBAG_API_PORT:=8180}"
: "${SLINGBAG_PG_HOST:=127.0.0.1}"
: "${SLINGBAG_PG_PORT:=5432}"
: "${SLINGBAG_NEP_OPENROUTER_PORT:=}"
: "${SLINGBAG_TUNNEL_PORT:=8190}"
: "${SLINGBAG_PUBLIC_HOST:=}"
: "${SLINGBAG_DEMO:=aan}"
SLINGBAG_HOSTNAME="$(printf '%s' "$SLINGBAG_HOSTNAME" | tr '[:upper:]' '[:lower:]')"

[[ "$SLINGBAG_DB" =~ ^[a-z][a-z0-9_]{0,40}$ ]] || fout "SLINGBAG_DB: alleen kleine letters, cijfers en _ (kreeg $SLINGBAG_DB)."
[[ "$SLINGBAG_LABEL" =~ ^[A-Za-z0-9.-]+$ ]] || fout "SLINGBAG_LABEL: alleen letters, cijfers, punten en streepjes."
for p in SLINGBAG_HTTPS_PORT SLINGBAG_HTTP_PORT SLINGBAG_API_PORT SLINGBAG_PG_PORT SLINGBAG_TUNNEL_PORT; do
  [[ "${!p}" =~ ^[0-9]{1,5}$ ]] || fout "$p moet een poortnummer zijn."
done
[[ "$SLINGBAG_DEMO" =~ ^(aan|uit)$ ]] || fout "SLINGBAG_DEMO: kies aan of uit."
[[ -z "$SLINGBAG_PUBLIC_HOST" || "$SLINGBAG_PUBLIC_HOST" =~ ^[a-z0-9.-]+$ ]] \
  || fout "SLINGBAG_PUBLIC_HOST: alleen een hostnaam, bijvoorbeeld slingbag.rikstokmans.com."
OWNER_ROLE="${SLINGBAG_DB}_owner"
API_ROLE="${SLINGBAG_DB}_api"
API_LABEL="$SLINGBAG_LABEL.api"
CADDY_LABEL="$SLINGBAG_LABEL.caddy"

# Poorten: alleen controleren als ze niet al door onze eigen diensten worden gebruikt.
poort_vrij() {
  local port="$1" label="$2" pid
  pid="$(lsof -nP -t -iTCP:"$port" -sTCP:LISTEN 2>/dev/null | head -1 || true)"
  [ -z "$pid" ] && return 0
  # run-*.sh doen exec, dus het proces van de LaunchAgent is zelf de luisteraar.
  [ "$pid" = "$(agent_pid "$label")" ] && return 0
  fout "Poort $port is al in gebruik door $(ps -o comm= -p "$pid" 2>/dev/null || echo "proces $pid"). Kies een andere poort (zie README.md)."
}
poort_vrij "$SLINGBAG_API_PORT" "$API_LABEL"
poort_vrij "$SLINGBAG_HTTPS_PORT" "$CADDY_LABEL"
poort_vrij "$SLINGBAG_HTTP_PORT" "$CADDY_LABEL"
poort_vrij "$SLINGBAG_TUNNEL_PORT" "$CADDY_LABEL"

# --- geheimen ----------------------------------------------------------------------------------
stap "Geheimen in $ENV_FILE"
mkdir -p "$SLINGBAG_HOME"
chmod 700 "$SLINGBAG_HOME"
nieuw=0
if [ -z "${CLOUD_SIGNING_KEY:-}" ]; then
  CLOUD_SIGNING_KEY="$(openssl rand -hex 32)"; nieuw=1
  CLOUD_SIGNING_KEY_ID="macmini-$(date +%Y%m%d)"
fi
: "${CLOUD_SIGNING_KEY_ID:=macmini-$(date +%Y%m%d)}"
[ -n "${DEV_TOKEN_SECRET:-}" ] || { DEV_TOKEN_SECRET="$(openssl rand -hex 32)"; nieuw=1; }
[ -n "${DB_OWNER_PASSWORD:-}" ] || { DB_OWNER_PASSWORD="$(openssl rand -hex 24)"; nieuw=1; }
[ -n "${DB_API_PASSWORD:-}" ] || { DB_API_PASSWORD="$(openssl rand -hex 24)"; nieuw=1; }
# Een testinstantie voor de rooktest gebruikt de open ontwikkel-login; die kent geen demo-modus.
[ -z "$SLINGBAG_NEP_OPENROUTER_PORT" ] || SLINGBAG_DEMO=uit
if [ "$SLINGBAG_DEMO" = "aan" ]; then
  # Gedeeld wachtwoord van de demo-omgeving (minstens 12 tekens). Zelf kiezen kan ook: geef
  # DEMO_PASSWORD mee bij de eerste installatie of zet het in ~/slingbag-cloud/env.
  if [ -z "${DEMO_PASSWORD:-}" ]; then
    DEMO_PASSWORD="$(openssl rand -base64 24 | tr -dc 'A-Za-z0-9' | cut -c1-18)"; nieuw=1
  fi
  [ "${#DEMO_PASSWORD}" -ge 12 ] || fout "DEMO_PASSWORD moet minstens 12 tekens hebben."
  DEMO_SEED=1
else
  DEMO_PASSWORD=""
  DEMO_SEED=""
fi
: "${OPENROUTER_API_KEY:=}"
: "${OPENROUTER_BASE_URL:=https://openrouter.ai/api/v1}"
: "${TRENDS_SCHEDULER:=aan}"
if [ -n "$SLINGBAG_NEP_OPENROUTER_PORT" ]; then
  # Alleen voor een testinstantie met de rooktest: nooit een echte AI-dienst.
  OPENROUTER_API_KEY="nep-sleutel-rooktest"
  OPENROUTER_BASE_URL="http://127.0.0.1:$SLINGBAG_NEP_OPENROUTER_PORT/api/v1"
  TRENDS_SCHEDULER="uit"
fi
if [ "$nieuw" = 1 ]; then info "Nieuwe geheimen gemaakt (niet getoond)."; else info "Bestaande geheimen hergebruikt."; fi

API_PUBLIC_URL="$(https_url "$SLINGBAG_HOSTNAME")"
DB_URL_BASE="$SLINGBAG_PG_HOST:$SLINGBAG_PG_PORT/$SLINGBAG_DB?sslmode=disable"

schrijf_env() {
  local tmp="$ENV_FILE.tmp.$$"
  (
    umask 077
    {
      echo "# Slingbag-platform op de Mac mini. Gemaakt door cloud/deploy/macmini/setup.sh."
      echo "# BEVAT GEHEIMEN: niet delen, niet in git, niet in logs. chmod 600."
      echo "# Na een wijziging: cloud/deploy/macmini/start.sh (herstart API en Caddy)."
      echo
      echo "# Instellingen van de installatie"
      for v in $CONFIG_VARS; do printf '%s=%q\n' "$v" "${!v}"; done
      printf 'CADDY_BIN=%q\n' "$(command -v caddy)"
      echo
      echo "# Go-API (zie cloud/api/README.md). Alleen de ontwikkel-login bestaat; daarom dev."
      echo "# Met SLINGBAG_DEMO=aan staat daar een demowachtwoord voor (DEMO_PASSWORD): alleen de"
      echo "# demomedewerkers kunnen dan inloggen, niemand kan zelf een organisatie of rol maken."
      echo "API_ENV=dev"
      printf 'DEMO_PASSWORD=%q\n' "$DEMO_PASSWORD"
      printf 'DEMO_SEED=%q\n' "$DEMO_SEED"
      printf 'HTTP_ADDR=%q\n' "127.0.0.1:$SLINGBAG_API_PORT"
      printf 'API_PUBLIC_URL=%q\n' "$API_PUBLIC_URL"
      echo "TRUST_PROXY_HEADERS=1"
      echo "TRUSTED_PROXY_HOPS=1"
      printf 'LOG_LEVEL=%q\n' "${LOG_LEVEL:-info}"
      printf 'LOG_FORMAT=%q\n' "${LOG_FORMAT:-text}"
      printf 'TRENDS_SCHEDULER=%q\n' "$TRENDS_SCHEDULER"
      echo
      echo "# Geheimen"
      printf 'CLOUD_SIGNING_KEY=%q\n' "$CLOUD_SIGNING_KEY"
      printf 'CLOUD_SIGNING_KEY_ID=%q\n' "$CLOUD_SIGNING_KEY_ID"
      printf 'DEV_TOKEN_SECRET=%q\n' "$DEV_TOKEN_SECRET"
      printf 'DB_OWNER_PASSWORD=%q\n' "$DB_OWNER_PASSWORD"
      printf 'DB_API_PASSWORD=%q\n' "$DB_API_PASSWORD"
      printf 'DATABASE_URL=%q\n' "postgres://$API_ROLE:$DB_API_PASSWORD@$DB_URL_BASE"
      printf 'MIGRATE_DATABASE_URL=%q\n' "postgres://$OWNER_ROLE:$DB_OWNER_PASSWORD@$DB_URL_BASE"
      echo "# Leeg = geen AI: de API geeft 503 op de AI-routes en de slingbag valt terug op Piper."
      printf 'OPENROUTER_API_KEY=%q\n' "$OPENROUTER_API_KEY"
      printf 'OPENROUTER_BASE_URL=%q\n' "$OPENROUTER_BASE_URL"
    } >"$tmp"
  )
  chmod 600 "$tmp"
  mv -f "$tmp" "$ENV_FILE"
}
schrijf_env
info "$ENV_FILE bijgewerkt (chmod 600)."

# --- database ----------------------------------------------------------------------------------
stap "PostgreSQL: database $SLINGBAG_DB met rollen $OWNER_ROLE en $API_ROLE"
pg_isready -q -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT" \
  || fout "PostgreSQL antwoordt niet op $SLINGBAG_PG_HOST:$SLINGBAG_PG_PORT (brew services start postgresql@16)."
PSQL_ADMIN=(psql -X -q -v ON_ERROR_STOP=1 -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT" -d postgres)
super="$("${PSQL_ADMIN[@]}" -Atc "SELECT rolsuper FROM pg_roles WHERE rolname = current_user")"
if [ "$super" != "t" ]; then
  fout "Je PostgreSQL-gebruiker ($(id -un)) is geen superuser. Maak de rollen en database dan zelf aan; zie README.md, paragraaf Database."
fi
# Wachtwoorden gaan via stdin naar psql, niet via de opdrachtregel (ps).
"${PSQL_ADMIN[@]}" <<SQL
\\set VERBOSITY terse
-- Groepsrol uit migrations/0001_schema.sql. Clusterbreed; heeft zelf geen inlog.
SELECT 'CREATE ROLE slingbag_app NOLOGIN'
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'slingbag_app') \gexec
-- Eigenaar van het schema: draait de migraties. Geen superuser.
SELECT 'CREATE ROLE $OWNER_ROLE LOGIN'
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '$OWNER_ROLE') \gexec
ALTER ROLE $OWNER_ROLE LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '$DB_OWNER_PASSWORD';
-- Inlogrol van de API: lid van slingbag_app, geen eigenaar en geen superuser, zodat RLS altijd geldt.
SELECT 'CREATE ROLE $API_ROLE LOGIN'
 WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '$API_ROLE') \gexec
ALTER ROLE $API_ROLE LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS PASSWORD '$DB_API_PASSWORD';
GRANT slingbag_app TO $API_ROLE;
SELECT 'CREATE DATABASE $SLINGBAG_DB OWNER $OWNER_ROLE ENCODING ''UTF8'' TEMPLATE template0'
 WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = '$SLINGBAG_DB') \gexec
ALTER DATABASE $SLINGBAG_DB OWNER TO $OWNER_ROLE;
-- slingbag_app is clusterbreed: alleen de eigen rollen mogen met deze database verbinden.
REVOKE ALL ON DATABASE $SLINGBAG_DB FROM PUBLIC;
GRANT CONNECT, TEMPORARY ON DATABASE $SLINGBAG_DB TO $OWNER_ROLE, $API_ROLE;
SQL
info "Database en rollen staan klaar (bestaande gegevens ongewijzigd)."

# --- bouwen en installeren -------------------------------------------------------------------
stap "Go-API bouwen"
mkdir -p "$SLINGBAG_HOME/bin" "$SLINGBAG_HOME/logs" "$SLINGBAG_HOME/run" "$SLINGBAG_HOME/web"
version="$(git -C "$REPO_ROOT" describe --tags --always --dirty 2>/dev/null || echo onbekend)-macmini"
(cd "$REPO_ROOT/cloud/api" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.Version=$version" \
  -o "$SLINGBAG_HOME/bin/slingbag-api.nieuw" ./cmd/api)
mv -f "$SLINGBAG_HOME/bin/slingbag-api.nieuw" "$SLINGBAG_HOME/bin/slingbag-api"
info "Geïnstalleerd: $SLINGBAG_HOME/bin/slingbag-api ($version)"
# Het zaaiprogramma voor de trend-demogegevens (cmd/demoseed); draait alleen op verzoek, niet als dienst.
(cd "$REPO_ROOT/cloud/api" && CGO_ENABLED=0 go build -trimpath -o "$SLINGBAG_HOME/bin/slingbag-demoseed.nieuw" ./cmd/demoseed)
mv -f "$SLINGBAG_HOME/bin/slingbag-demoseed.nieuw" "$SLINGBAG_HOME/bin/slingbag-demoseed"
info "Geïnstalleerd: $SLINGBAG_HOME/bin/slingbag-demoseed"

stap "Web-app bouwen (productie, zelfde adres als de API)"
WEB="$REPO_ROOT/cloud/web"
if [ ! -f "$WEB/node_modules/.package-lock.json" ] || ! cmp -s "$WEB/package-lock.json" "$WEB/node_modules/.package-lock.json" 2>/dev/null; then
  (cd "$WEB" && npm ci --no-audit --no-fund --loglevel=error)
fi
# VITE_API_BASE leeg: de web-app praat met /v1 op hetzelfde adres; Caddy stuurt dat naar de API.
web_auth=dev
[ "$SLINGBAG_DEMO" = "aan" ] && web_auth=demo
(cd "$WEB" && VITE_API_BASE="" VITE_API_MODE=echt VITE_AUTH_MODE="$web_auth" npm run build --silent)
rsync -a --delete "$WEB/dist/" "$SLINGBAG_HOME/web/"
info "Geïnstalleerd: $SLINGBAG_HOME/web"

stap "Startscripts, Caddyfile en LaunchAgents"
install -m 755 "$MACMINI_DIR/run-api.sh" "$SLINGBAG_HOME/bin/run-api.sh"
install -m 755 "$MACMINI_DIR/run-caddy.sh" "$SLINGBAG_HOME/bin/run-caddy.sh"
install -m 644 "$MACMINI_DIR/Caddyfile" "$SLINGBAG_HOME/Caddyfile"
mkdir -p "$LAUNCH_AGENTS"

schrijf_plist() {
  local label="$1" script="$2" log="$3"
  cat >"$LAUNCH_AGENTS/$label.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Slingbag-platform op de Mac mini; gemaakt door cloud/deploy/macmini/setup.sh. -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>$label</string>
	<key>ProgramArguments</key>
	<array>
		<string>/bin/bash</string>
		<string>$SLINGBAG_HOME/bin/$script</string>
	</array>
	<key>WorkingDirectory</key>
	<string>$SLINGBAG_HOME</string>
	<key>RunAtLoad</key>
	<true/>
	<!-- Opnieuw starten na een crash of foutcode, niet na een gewone stop. -->
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>$SLINGBAG_HOME/logs/$log</string>
	<key>StandardErrorPath</key>
	<string>$SLINGBAG_HOME/logs/$log</string>
</dict>
</plist>
PLIST
  plutil -lint -s "$LAUNCH_AGENTS/$label.plist"
}
schrijf_plist "$API_LABEL" run-api.sh launchd-api.log
schrijf_plist "$CADDY_LABEL" run-caddy.sh launchd-caddy.log
info "$LAUNCH_AGENTS/$API_LABEL.plist"
info "$LAUNCH_AGENTS/$CADDY_LABEL.plist"

if [ "$START" = 0 ]; then
  stap "Klaar (niet gestart). Start met: cloud/deploy/macmini/start.sh"
  exit 0
fi

stap "Diensten (her)starten"
# De plist kan zijn veranderd: eerst uitladen, dan opnieuw laden.
for label in "$API_LABEL" "$CADDY_LABEL"; do
  if agent_draait "$label"; then launchctl bootout "$GUI_DOMAIN/$label" 2>/dev/null || true; fi
  for _ in $(seq 1 20); do agent_draait "$label" || break; sleep 0.5; done
  agent_start "$label"
done

printf '    Wachten op de API'
for _ in $(seq 1 60); do
  if curl -fsS -o /dev/null "http://127.0.0.1:$SLINGBAG_API_PORT/readyz" 2>/dev/null; then break; fi
  printf '.'; sleep 1
done
echo
curl -fsS -o /dev/null "http://127.0.0.1:$SLINGBAG_API_PORT/readyz" \
  || fout "De API is niet gereed. Bekijk $SLINGBAG_HOME/logs/api.log (cloud/deploy/macmini/logs.sh api)."
if [ "$SLINGBAG_DEMO" = "aan" ]; then
  stap "Demo-organisatie en voorbeeldgegevens (veilig om opnieuw te draaien)"
  DEMO_PASSWORD="$DEMO_PASSWORD" node "$MACMINI_DIR/seed-demo.mjs" "http://127.0.0.1:$SLINGBAG_API_PORT" \
    || fout "De demo-gegevens konden niet gemaakt worden; zie $SLINGBAG_HOME/logs/api.log."
  stap "Trend-demogegevens: cliënten met 8 weken historie, patronen en demo-analyses (alleen Demo Zorg)"
  bash "$MACMINI_DIR/seed-trends.sh" --installed \
    || fout "De trend-demogegevens konden niet gemaakt worden (cloud/deploy/macmini/seed-trends.sh)."
fi
printf '    Wachten op Caddy'
for _ in $(seq 1 60); do
  if [ -f "$(root_ca)" ] && curl -fsS -o /dev/null --cacert "$(root_ca)" \
      --resolve "$SLINGBAG_HOSTNAME:$SLINGBAG_HTTPS_PORT:127.0.0.1" "$API_PUBLIC_URL/healthz" 2>/dev/null; then break; fi
  printf '.'; sleep 1
done
echo

SLINGBAG_HOME="$SLINGBAG_HOME" "$MACMINI_DIR/gezondheid.sh" || fout "De gezondheidscontrole faalt; zie hierboven."
SLINGBAG_HOME="$SLINGBAG_HOME" "$MACMINI_DIR/status.sh"
