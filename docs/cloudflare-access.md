# Slingbag achter Cloudflare Access

De cloud op **https://slingbag.rikstokmans.com** (Go-API achter Caddy, achter een Cloudflare Tunnel) staat achter
Cloudflare Access met interactieve login voor een paar e-mailadressen. Een slingbag kan niet inloggen in een browser.

## Gekozen: Access-servicetoken (niet "Bypass")

| | Servicetoken (gekozen) | Bypass-beleid |
|---|---|---|
| Wie komt erdoor | alleen wie het token heeft (de Pi's) | iedereen op internet |
| Koppelcode-raden (`/v1/pairing/claim`) | alleen met token | vanaf elk IP, alleen begrensd door de ratelimit van de API |
| Intrekken | token verwijderen of roteren in Cloudflare | beleid aanpassen |
| Kosten | geen: een Access-app met een Service Auth-beleid | geen |

Het servicetoken laat Access de apparaat-routes kennen zonder ze open te zetten; de API beveiligt ze daarnaast met
koppelcodes, een uitdaging met de apparaatsleutel en kortlevende apparaattokens. Een Bypass zou de koppelroutes voor het hele
internet openzetten en wordt daarom niet gebruikt.

De slingbag stuurt `CF-Access-Client-Id` en `CF-Access-Client-Secret` mee op elk verzoek naar de cloud (ook de WebSocket
`/v1/device/ws`), alleen over `https://`. Staat het token er niet of klopt het niet, dan toont de app
"Cloudflare Access blokkeert de slingbag" (en niet "apparaat ingetrokken").

## Stappen in Cloudflare (Zero Trust)

Het bestaande, herbruikbare beleid "only access to Rik" en de bestaande Access-app voor de hostnaam blijven ongewijzigd.

1. **Service token maken**: Zero Trust, Access, Service Auth, Service Tokens, *Create Service Token*. Naam
   `slingbag-pi`, looptijd bijvoorbeeld 1 jaar (zet een herinnering voor verlenging). Kopieer **direct** de `Client ID`
   en `Client Secret`; het geheim wordt maar een keer getoond.
2. **Nieuwe Access-app voor alleen de apparaat-routes**: Access, Applications, *Add an application*, *Self-hosted*.
   - Naam: `slingbag-apparaten`.
   - Destinations (allemaal hostnaam `slingbag.rikstokmans.com`, met pad):
     `v1/device/*` (ook de WebSocket `/v1/device/ws`), `v1/pairing/claim`, `v1/cloud-keys`.
     (Cloudflare gebruikt de meest specifieke app voor een pad, dus deze gaat voor de app van de hele hostnaam.)
   - Beleid: nieuw beleid `slingbag-pi-servicetoken`, actie **Service Auth**, include: *Service Token* = `slingbag-pi`.
     Voeg **geen** Allow- of Bypass-regel voor e-mailadressen of "Everyone" toe. Maak een nieuw beleid; hergebruik of wijzig
     "only access to Rik" niet.
   - Sessieduur en CORS laat je op de standaardwaarden.
3. Controle vanaf een computer (de uitvoer hoort JSON met `keys` te zijn):
   ```
   curl -s https://slingbag.rikstokmans.com/v1/cloud-keys \
     -H "CF-Access-Client-Id: <id>" -H "CF-Access-Client-Secret: <geheim>"
   curl -s -o /dev/null -w '%{http_code}\n' https://slingbag.rikstokmans.com/v1/cloud-keys   # zonder token: 302 naar de login
   curl -s -o /dev/null -w '%{http_code}\n' https://slingbag.rikstokmans.com/                  # web-app: nog steeds alleen interactief
   ```
4. Websockets staan standaard aan in Cloudflare (Network, WebSockets); controleer dat dit zo is.

Het token werkt alleen op deze paden. De web-app en de beheerroutes (`/`, `/v1/clients/*/pairing-codes`, `/v1/devices/*`, `/v1/live/ws`)
blijven achter de interactieve login. Pas de destinations aan als de API nieuwe apparaat-routes krijgt (zie `cloud/api/openapi.yaml`).

## Stappen op de Mac mini (server)

Er is op de server niets nieuws nodig voor het servicetoken: Access beslist voordat het verzoek bij Caddy komt.
Optioneel, zodat `api_base` in het koppelantwoord het publieke adres is (de slingbag valt anders terug op het adres
waarmee hij koppelde, dat is ook goed):

```
# ~/slingbag-cloud/env
API_PUBLIC_URL=https://slingbag.rikstokmans.com
TRUST_PROXY_HEADERS=1     # alleen als dat al zo stond
```
Herstart daarna de API (`stop.sh` en `start.sh` uit `cloud/deploy/macmini`).

De ondertekensleutel van de cloud is `CLOUD_SIGNING_KEY` (privé, alleen in `~/slingbag-cloud/env`) met
`CLOUD_SIGNING_KEY_ID`. De publieke helft staat in `slingbag/cloud_keys.json`. Na het roteren van de sleutel
voeg je de nieuwe publieke sleutel (`curl http://127.0.0.1:$SLINGBAG_API_PORT/v1/cloud-keys`) eerst toe aan
`cloud_keys.json`, zet de software op de Pi's, en pas dan de sleutel in `env` om.

## Stappen op de Pi

Eenmalig, met de gegevens uit stap 1:

```
SLINGBAG_CF_ACCESS_CLIENT_ID='<id>' SLINGBAG_CF_ACCESS_CLIENT_SECRET='<geheim>' \
  bash ~/slingbag/deploy/pi-cloud-toegang.sh
```
Dit schrijft `/etc/slingbag/cloud-toegang.json` (van de dienstgebruiker, `chmod 600`) en herstart de dienst. Dezelfde
variabelen werken ook bij een (her)installatie met `deploy/install-pi.sh` of `install.sh`. Het token staat nergens
anders: niet in de repository, niet in `config.json` en niet in een instellingenpakket uit de cloud. Verwijderen:
`bash ~/slingbag/deploy/pi-cloud-toegang.sh --verwijder`. Een ander pad: `--cloud-toegang <bestand>`.

Koppelen: koppelmodus op de slingbag (geel en blauw 5 seconden), in de lokale app Instellingen, Cloud: het cloudadres staat
standaard op `https://slingbag.rikstokmans.com`, vul de koppelcode in en kies Koppelen. Alleen adressen uit
`slingbag/cloud_keys.json` (en het ontwikkelbestand) worden geaccepteerd.
