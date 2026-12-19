#!/bin/bash
# Haalt het slingbag-platform van de Mac mini.
#
# Standaard: diensten stoppen en de LaunchAgents verwijderen. Database, geheimen, web-app en het
# rootcertificaat blijven staan, zodat setup.sh later alles terugzet met dezelfde sleutels.
#
# Gebruik: cloud/deploy/macmini/verwijder.sh [--ook-database] [--ook-bestanden]
#   --ook-database   database <db> en de rollen <db>_owner en <db>_api verwijderen (alle gegevens
#                    weg); slingbag_app alleen als geen andere database hem nog gebruikt
#   --ook-bestanden  ook $SLINGBAG_HOME verwijderen (geheimen, rootcertificaat van Caddy, logs).
#                    Telefoons en de Pi moeten daarna een nieuw rootcertificaat vertrouwen en de Pi
#                    een nieuwe cloudsleutel.
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

DB=0 FILES=0
for arg in "$@"; do
  case "$arg" in
    --ook-database) DB=1 ;;
    --ook-bestanden) FILES=1 ;;
    *) fout "Gebruik: verwijder.sh [--ook-database] [--ook-bestanden]" ;;
  esac
done

stap "Diensten stoppen en LaunchAgents verwijderen"
for label in "$CADDY_LABEL" "$API_LABEL"; do
  agent_stop "$label"
  launchctl enable "$GUI_DOMAIN/$label" 2>/dev/null || true  # geen 'disabled'-restant achterlaten
  rm -f "$LAUNCH_AGENTS/$label.plist"
  info "verwijderd: $label"
done

if [ "$DB" = 1 ]; then
  stap "Database $SLINGBAG_DB en rollen verwijderen"
  psql -X -q -v ON_ERROR_STOP=1 -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT" -d postgres <<SQL
DROP DATABASE IF EXISTS $SLINGBAG_DB WITH (FORCE);
DROP ROLE IF EXISTS ${SLINGBAG_DB}_api;
DROP ROLE IF EXISTS ${SLINGBAG_DB}_owner;
SQL
  leden="$(psql -X -q -At -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT" -d postgres -c \
    "SELECT count(*) FROM pg_auth_members m JOIN pg_roles r ON r.oid = m.roleid WHERE r.rolname = 'slingbag_app'")"
  if [ "$leden" = "0" ] && psql -X -q -h "$SLINGBAG_PG_HOST" -p "$SLINGBAG_PG_PORT" -d postgres \
      -c "DROP ROLE IF EXISTS slingbag_app" 2>/dev/null; then
    info "slingbag_app verwijderd."
  else
    info "slingbag_app blijft: een andere database gebruikt hem nog."
  fi
fi

if [ "$FILES" = 1 ]; then
  stap "$SLINGBAG_HOME verwijderen"
  rm -rf "$SLINGBAG_HOME"
fi
stap "Klaar"
