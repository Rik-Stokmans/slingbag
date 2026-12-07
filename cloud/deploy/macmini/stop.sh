#!/bin/bash
# Stopt de API en Caddy. Ze blijven uit, ook na opnieuw inloggen, tot start.sh.
# Gebruik: cloud/deploy/macmini/stop.sh [api|caddy]
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

case "${1:-alles}" in
  api) labels="$API_LABEL" ;;
  caddy) labels="$CADDY_LABEL" ;;
  alles) labels="$CADDY_LABEL $API_LABEL" ;;
  *) fout "Gebruik: stop.sh [api|caddy]" ;;
esac
for label in $labels; do
  agent_stop "$label"
  info "gestopt: $label"
done
