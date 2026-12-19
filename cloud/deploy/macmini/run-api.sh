#!/bin/bash
# Start de Go-API voor launchd. setup.sh zet dit script in ~/slingbag-cloud/bin/ en de LaunchAgent
# roept het daar aan (launchd mag geen bestanden in ~/Documents lezen, dus alles staat in die map).
# Leest de instellingen en geheimen uit ../env; toont ze nooit.
set -euo pipefail

HOME_DIR="$(cd "$(dirname "$0")/.." && pwd)"
LOG="$HOME_DIR/logs/api.log"
mkdir -p "$HOME_DIR/logs"

# Eenvoudige logrotatie bij elke start: boven 20 MB wordt api.log api.log.1.
if [ -f "$LOG" ] && [ "$(stat -f %z "$LOG")" -gt 20971520 ]; then
  mv -f "$LOG" "$LOG.1"
fi
exec >>"$LOG" 2>&1

set -a
# shellcheck disable=SC1091
. "$HOME_DIR/env"
set +a

# Alleen wat de API nodig heeft gaat mee; de rest van de omgeving niet.
exec env -i \
  HOME="$HOME" PATH="/usr/bin:/bin" TZ="${TZ:-Europe/Amsterdam}" \
  API_ENV="$API_ENV" HTTP_ADDR="$HTTP_ADDR" \
  DATABASE_URL="$DATABASE_URL" MIGRATE_DATABASE_URL="$MIGRATE_DATABASE_URL" \
  LOG_LEVEL="$LOG_LEVEL" LOG_FORMAT="$LOG_FORMAT" \
  DEV_TOKEN_SECRET="$DEV_TOKEN_SECRET" \
  DEMO_PASSWORD="${DEMO_PASSWORD:-}" DEMO_SEED="${DEMO_SEED:-}" \
  CLOUD_SIGNING_KEY="$CLOUD_SIGNING_KEY" CLOUD_SIGNING_KEY_ID="$CLOUD_SIGNING_KEY_ID" \
  API_PUBLIC_URL="$API_PUBLIC_URL" \
  TRUST_PROXY_HEADERS="$TRUST_PROXY_HEADERS" TRUSTED_PROXY_HOPS="$TRUSTED_PROXY_HOPS" \
  OPENROUTER_API_KEY="${OPENROUTER_API_KEY:-}" OPENROUTER_BASE_URL="${OPENROUTER_BASE_URL:-https://openrouter.ai/api/v1}" \
  TRENDS_SCHEDULER="${TRENDS_SCHEDULER:-aan}" \
  "$HOME_DIR/bin/slingbag-api"
