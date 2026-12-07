#!/bin/bash
# Toont de logs van de API en Caddy (volgt ze, stop met Ctrl-C).
# Gebruik: cloud/deploy/macmini/logs.sh [api|caddy] [-n REGELS] [--niet-volgen]
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

wat="alles" regels=50 volgen=1
while [ $# -gt 0 ]; do
  case "$1" in
    api|caddy) wat="$1" ;;
    -n) regels="$2"; shift ;;
    --niet-volgen) volgen=0 ;;
    *) fout "Gebruik: logs.sh [api|caddy] [-n REGELS] [--niet-volgen]" ;;
  esac
  shift
done

L="$SLINGBAG_HOME/logs"
case "$wat" in
  api) files=("$L/api.log" "$L/launchd-api.log") ;;
  caddy) files=("$L/caddy.log" "$L/caddy-start.log" "$L/launchd-caddy.log") ;;
  *) files=("$L/api.log" "$L/caddy.log" "$L/caddy-start.log" "$L/launchd-api.log" "$L/launchd-caddy.log") ;;
esac
bestaand=()
for f in "${files[@]}"; do [ -f "$f" ] && bestaand+=("$f"); done
[ ${#bestaand[@]} -gt 0 ] || fout "Nog geen logbestanden in $L."
if [ "$volgen" = 1 ]; then exec tail -n "$regels" -F "${bestaand[@]}"; else exec tail -n "$regels" "${bestaand[@]}"; fi
