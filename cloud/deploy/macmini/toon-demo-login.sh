#!/bin/bash
# Toont de demo-logins en het demowachtwoord in je eigen terminal (het wachtwoord staat in
# ~/slingbag-cloud/env, chmod 600). Deel de uitvoer niet en plak hem nergens.
# Gebruik: cloud/deploy/macmini/toon-demo-login.sh
set -euo pipefail
# shellcheck source=lib.sh
. "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lib.sh"
laad_env

[ -n "${DEMO_PASSWORD:-}" ] || fout "Dit is geen demo-omgeving (SLINGBAG_DEMO=uit); er is geen demowachtwoord."
ip="$(huidig_ip)"
stap "Demo-omgeving: organisatie Demo Zorg"
[ -z "${SLINGBAG_PUBLIC_HOST:-}" ] || info "Publiek:       https://$SLINGBAG_PUBLIC_HOST"
info "Lokaal:        $(https_url "$SLINGBAG_HOSTNAME")${ip:+   of   $(https_url "$ip")}"
info "Wachtwoord:    $DEMO_PASSWORD"
info "Beheerder:     beheerder@demozorg.example   (alles, ook organisatie en medewerkers)"
info "Begeleider:    begeleider@demozorg.example  (sjablonen, cliënten en apparaten wijzigen)"
info "Alleen lezen:  lezer@demozorg.example       (kijken, niets wijzigen)"
info "In de inlogpagina kies je alleen de rol en vul je het wachtwoord in."
