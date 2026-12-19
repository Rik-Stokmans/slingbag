#!/bin/bash
# Start (of herstart) de API en Caddy van het slingbag-platform op de Mac mini.
# Gebruik: cloud/deploy/macmini/start.sh [api|caddy]
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

case "${1:-alles}" in
  api) labels="$API_LABEL" ;;
  caddy) labels="$CADDY_LABEL" ;;
  alles) labels="$API_LABEL $CADDY_LABEL" ;;
  *) fout "Gebruik: start.sh [api|caddy]" ;;
esac
for label in $labels; do
  agent_start "$label"
  info "gestart: $label"
done
