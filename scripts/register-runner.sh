#!/bin/bash
# Registreert deze Mac mini als self-hosted GitHub Actions-runner voor Rik-Stokmans/slingbag, zodat
# .github/workflows/deploy-macmini.yml na elke push naar testing automatisch uitrolt. De runner draait
# als LaunchAgent van je eigen gebruiker, net als de andere runners op deze Mac.
#
# Gebruik: scripts/register-runner.sh
# Vereist: gh (ingelogd, met beheerrechten op de repository), curl, tar. Veilig om opnieuw te draaien.
#
# Let op: het is een publieke repository. De uitrol-workflow draait nooit op pull requests; zet in
# GitHub onder Settings > Actions > General ook "Require approval for all outside collaborators".
set -euo pipefail
export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:$PATH"

REPO="${SLINGBAG_REPO:-Rik-Stokmans/slingbag}"
DIR="${SLINGBAG_RUNNER_DIR:-$HOME/actions-runner-slingbag}"
NAME="${SLINGBAG_RUNNER_NAME:-riks-mac-mini-slingbag}"
LABEL="slingbag-macmini"

command -v gh >/dev/null || { echo "gh ontbreekt (brew install gh)." >&2; exit 1; }
gh auth status >/dev/null 2>&1 || { echo "Log eerst in met: gh auth login" >&2; exit 1; }

case "$(uname -m)" in
  arm64) arch=arm64 ;;
  x86_64) arch=x64 ;;
  *) echo "Onbekende architectuur $(uname -m)" >&2; exit 1 ;;
esac

if [ ! -x "$DIR/config.sh" ]; then
  echo "==> Runner downloaden naar $DIR"
  version="$(gh api repos/actions/runner/releases/latest --jq .tag_name)"
  version="${version#v}"
  mkdir -p "$DIR"
  curl -fsSL -o "$DIR/runner.tar.gz" \
    "https://github.com/actions/runner/releases/download/v$version/actions-runner-osx-$arch-$version.tar.gz"
  tar -xzf "$DIR/runner.tar.gz" -C "$DIR"
  rm -f "$DIR/runner.tar.gz"
fi

if [ ! -f "$DIR/.runner" ]; then
  echo "==> Registreren bij $REPO (label $LABEL)"
  token="$(gh api -X POST "repos/$REPO/actions/runners/registration-token" --jq .token)"
  (cd "$DIR" && ./config.sh --unattended --replace --url "https://github.com/$REPO" --token "$token" \
    --name "$NAME" --labels "$LABEL" --work _work)
else
  echo "==> Al geregistreerd ($DIR/.runner)"
fi

echo "==> Als LaunchAgent installeren en starten"
(cd "$DIR" && { ./svc.sh install 2>/dev/null || true; } && ./svc.sh start)

echo "==> Uitrollen in de workflow aanzetten (repositoryvariabele MACMINI_DEPLOY=true)"
gh variable set MACMINI_DEPLOY --body true -R "$REPO"

echo "Klaar. Controleer: gh api repos/$REPO/actions/runners --jq '.runners[].status'"
