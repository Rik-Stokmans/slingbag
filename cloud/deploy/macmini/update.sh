#!/bin/bash
# Werkt het platform op de Mac mini bij: de branch van deze checkout ophalen (alleen fast-forward),
# opnieuw bouwen, installeren en herstarten. Geheimen en gegevens blijven staan; nieuwe migraties
# draait de API zelf bij het starten.
# Gebruik: cloud/deploy/macmini/update.sh [--zonder-pull]
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

if [ "${1:-}" != "--zonder-pull" ]; then
  branch="$(git -C "$REPO_ROOT" rev-parse --abbrev-ref HEAD)"
  stap "Branch $branch ophalen in $REPO_ROOT"
  if [ -n "$(git -C "$REPO_ROOT" status --porcelain --untracked-files=no)" ]; then
    fout "Er staan niet-gecommitte wijzigingen in $REPO_ROOT. Commit ze eerst (of gebruik --zonder-pull)."
  fi
  git -C "$REPO_ROOT" pull --ff-only
  info "Nu op $(git -C "$REPO_ROOT" log -1 --format='%h %s')"
fi

exec "$MACMINI_DIR/setup.sh"
