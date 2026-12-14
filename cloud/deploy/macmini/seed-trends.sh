#!/bin/bash
# Vult de demo-organisatie "Demo Zorg" met verzonnen trendgegevens: 6 cliënten met een slingbag, 8 weken
# gebruik met een paar uit te leggen patronen, patronen met suggesties, weekoverzichten en opgeslagen
# vragen (label "demo-analyse" zolang er geen OPENROUTER_API_KEY is). Raakt alleen Demo Zorg aan.
#
#   cloud/deploy/macmini/seed-trends.sh                 vult als het er nog niet staat (veilig om opnieuw te draaien)
#   cloud/deploy/macmini/seed-trends.sh --reset-demo    wist de gegevens van alleen Demo Zorg en bouwt ze opnieuw op
#
# setup.sh roept dit zelf aan (met --installed). De API moet minstens één keer met DEMO_SEED=1 gedraaid
# hebben. De verbinding gebruikt de eigenaarsrol (MIGRATE_DATABASE_URL uit ~/slingbag-cloud/env); die
# komt alleen in de omgeving van dit ene proces en wordt nooit getoond.
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

[ "${SLINGBAG_DEMO:-uit}" = "aan" ] || fout "Dit is geen demo-installatie (SLINGBAG_DEMO=aan ontbreekt); niets gedaan."
args=()
for a in "$@"; do
  case "$a" in
    --reset-demo) args+=(--reset-demo) ;;
    --installed) ;;
    *) fout "Gebruik: seed-trends.sh [--reset-demo]" ;;
  esac
done
bin="$SLINGBAG_HOME/bin/slingbag-demoseed"
if [ ! -x "$bin" ]; then
  stap "Zaaiprogramma bouwen"
  mkdir -p "$SLINGBAG_HOME/bin"
  (cd "$REPO_ROOT/cloud/api" && CGO_ENABLED=0 go build -trimpath -o "$bin" ./cmd/demoseed)
fi
exec env -i HOME="$HOME" PATH="/usr/bin:/bin" TZ="${TZ:-Europe/Amsterdam}" \
  MIGRATE_DATABASE_URL="$MIGRATE_DATABASE_URL" \
  "$bin" ${args[@]+"${args[@]}"}
