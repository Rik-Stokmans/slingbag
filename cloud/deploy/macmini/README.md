# Het platform op de Mac mini (testhosting)

Om snel te kunnen testen draait het slingbag-platform voorlopig op de Mac mini thuis, in plaats van in Azure. Deze map zet dat reproduceerbaar neer: de Go-API, de web-app en een eigen Caddy voor HTTPS op het lokale netwerk, met de bestaande Homebrew-PostgreSQL als database. Azure blijft de latere optie (zie [`infra/README.md`](../../../infra/README.md)).

> **Demo-omgeving, geen productie.** De API draait met `API_ENV=dev` omdat de echte login (Entra External ID, OIDC) nog niet gebouwd is. Met `SLINGBAG_DEMO=aan` (standaard) staat de ontwikkel-login vast op een gedeeld demowachtwoord en op de drie demomedewerkers van de organisatie *Demo Zorg*: niemand kan zelf een organisatie of rol maken. Zonder demo-modus (`SLINGBAG_DEMO=uit`) kan iedereen die de web-app bereikt als willekeurige beheerder inloggen; zet de omgeving dan **nooit** achter een tunnel. Gebruik in beide gevallen geen echte gegevens van cliënten.
>
> Publiek bereikbaar maken kan via Cloudflare Tunnel met Cloudflare Access ervoor (zie *Publieke URL*). Voeg de sites van deze Caddy nooit toe aan een andere Caddy of tunnel zonder Access.

## Snel: één opdracht

```sh
scripts/install-macmini.sh          # installeren of bijwerken, toont daarna de demo-logins
scripts/install-macmini.sh --dns    # livegang van https://slingbag.rikstokmans.com (na Cloudflare Access)
scripts/register-runner.sh          # eenmalig: Mac mini als GitHub Actions-runner voor automatische uitrol
```

Het script controleert de benodigdheden, draait `setup.sh`, vult de demo-organisatie, zet de ingress-regel voor de tunnel en toont de logins (`toon-demo-login.sh`).

## Publieke URL (Cloudflare Tunnel)

Naast de HTTPS-ingang voor het lokale netwerk luistert Caddy op `http://127.0.0.1:8190` (alleen deze Mac; `SLINGBAG_TUNNEL_PORT`). De bestaande tunnel van deze Mac (`~/.cloudflared/config.yml`) krijgt daar een hostnaam naartoe, standaard `slingbag.rikstokmans.com`:

1. `scripts/install-macmini.sh` zet de ingress-regel (back-up `config.yml.bak.<tijd>`, validatie, herstart van cloudflared). Nog niets publiek.
2. Cloudflare-dashboard, Zero Trust, Access, Applications, *Add*, *Self-hosted*: hostnaam `slingbag.rikstokmans.com` (hele hostnaam), policy *Allow* met je e-mailadres (en dat van anderen die mogen meekijken, inlog met e-mailcode).
3. `scripts/install-macmini.sh --dns` maakt de DNS-route (`cloudflared tunnel route dns`). Pas dan is de site bereikbaar.

Cloudflare Access doet de eerste controle, het demowachtwoord de tweede. Slingbags (de Pi) praten niet via de tunnel maar via het lokale netwerk (zie *Een slingbag koppelen*), omdat Access apparaten zonder browser blokkeert.

## Automatisch uitrollen (CD)

`.github/workflows/deploy-macmini.yml` draait bij elke push naar `testing`: eerst `cloud.yml` en `tests.yml`, daarna `update.sh --zonder-pull` en `gezondheid.sh` op de Mac mini via een self-hosted runner. Eenmalig `scripts/register-runner.sh` draaien (downloadt de runner naar `~/actions-runner-slingbag`, registreert met label `slingbag-macmini`, installeert hem als LaunchAgent en zet de repositoryvariabele `MACMINI_DEPLOY=true`). De gezondheidscontrole kijkt ook naar de tunnelingang op de Mac zelf (niet naar de publieke URL: die zit achter Access). Zet in GitHub bij *Settings, Actions, General* ook *Require approval for all outside collaborators*: de repository is publiek en de runner is deze Mac.

## Hoe het eruitziet

```
 telefoon / laptop ──HTTPS :443──┐
                                 ▼
 slingbag (Pi) ──HTTPS + WSS──▶ Caddy (eigen instantie, "tls internal")
                                 │  /v1/*, /healthz, /readyz  ──▶ Go-API op 127.0.0.1:8180 ──▶ PostgreSQL 16 (Homebrew)
                                 │  de rest                   ──▶ web-app (bestanden)
 http://<ip>/slingbag-ca.crt ◀───┘  (HTTP :80: alleen het rootcertificaat en doorsturen naar HTTPS)
```

- **API**: luistert alleen op `127.0.0.1`, dus alleen bereikbaar via Caddy. `API_ENV=dev`, migraties bij de start, een vaste Ed25519-ondertekensleutel en geen OpenRouter-sleutel (de AI-routes geven dan 503 en de slingbag valt terug op Piper).
- **Web-app**: productiebouw met `VITE_API_BASE` leeg, dus de web-app praat met `/v1` op hetzelfde adres. Geen CORS nodig.
- **Caddy**: een eigen instantie naast een eventuele andere Caddy, met een eigen admin-socket, eigen opslag en eigen poorten. Certificaten komen van Caddy's eigen CA (`tls internal`), voor de hostnaam van de Mac (`<LocalHostName>.local`) en zijn IP-adres op het lokale netwerk. HTTPS is nodig omdat Web Bluetooth alleen in een veilige context werkt en de Pi alleen HTTPS praat.
- **Database**: een eigen database `slingbag` in de bestaande `postgresql@16`, met de rollen `slingbag_owner` (eigenaar, draait de migraties, geen superuser), `slingbag_api` (inlog van de API, lid van `slingbag_app`, geen superuser en geen `BYPASSRLS`, zodat RLS altijd geldt) en de groepsrol `slingbag_app` uit `migrations/0001_schema.sql`. Andere databases op dezelfde server blijven ongemoeid. Omdat `slingbag_app` voor de hele server geldt, mag alleen de eigen rol met deze database verbinden.

## Installeren

Nodig: Homebrew met `postgresql@16` (draaiend als service), `caddy`, Go 1.26 en Node. Je eigen macOS-gebruiker moet superuser zijn in PostgreSQL (zo is Homebrew standaard ingesteld).

```sh
export PATH=/opt/homebrew/bin:$PATH
cloud/deploy/macmini/setup.sh
```

Het script:

1. maakt de database en de rollen aan (bestaat alles al, dan blijven de gegevens staan);
2. maakt de geheimen: de Ed25519-ondertekensleutel van de cloud, het geheim voor ontwikkeltokens en de databasewachtwoorden. Ze staan in `~/slingbag-cloud/env` (chmod 600), buiten de repository, en worden nooit getoond. Bij opnieuw draaien blijven ze gelijk;
3. bouwt de Go-API en de web-app en zet ze in `~/slingbag-cloud/bin` en `~/slingbag-cloud/web`;
4. zet de startscripts, de `Caddyfile` en twee LaunchAgents neer en (her)start ze;
5. draait de gezondheidscontrole en laat de adressen zien.

Alles wat launchd start staat in `~/slingbag-cloud`, niet in de repository: launchd mag zonder extra rechten niets uit `~/Documents` lezen.

Zijn poort 443 of 80 al bezet, of wil je iets anders, geef dan instellingen mee (een meegegeven waarde wint van wat in `env` staat):

```sh
SLINGBAG_HTTPS_PORT=8443 SLINGBAG_HTTP_PORT=8081 cloud/deploy/macmini/setup.sh
```

| Variabele | Standaard | Betekenis |
|---|---|---|
| `SLINGBAG_HOME` | `~/slingbag-cloud` | Installatiemap met `env`, software, CA-gegevens en logs. |
| `SLINGBAG_DB` | `slingbag` | Database; de rollen heten `<db>_owner` en `<db>_api`. |
| `SLINGBAG_LABEL` | `nl.slingbag.cloud` | Voorvoegsel van de launchd-labels (`.api`, `.caddy`). |
| `SLINGBAG_HOSTNAME` | `<LocalHostName>.local` | Hostnaam in het certificaat en in `API_PUBLIC_URL`. |
| `SLINGBAG_EXTRA_HOSTS` | leeg | Extra hostnamen in het certificaat, met spaties ertussen. |
| `SLINGBAG_LAN_IP` | `auto` | IP-adres in het certificaat; `auto` bepaalt het bij elke start van Caddy. |
| `SLINGBAG_HTTPS_PORT`, `SLINGBAG_HTTP_PORT` | `443`, `80` | Poorten van Caddy. macOS staat poorten onder 1024 zonder sudo toe als Caddy op alle adressen luistert. |
| `SLINGBAG_API_PORT` | `8180` | Poort van de API op `127.0.0.1`. |
| `SLINGBAG_PG_HOST`, `SLINGBAG_PG_PORT` | `127.0.0.1`, `5432` | PostgreSQL. |
| `SLINGBAG_NEP_OPENROUTER_PORT` | leeg | Alleen voor een testinstantie met de rooktest (zie onder). |

Zelf iets aanpassen in `~/slingbag-cloud/env` kan ook, bijvoorbeeld een OpenRouter-sleutel als je de AI-functies wilt gebruiken. Herstart daarna met `start.sh`. Bedenk dat de AI-aanroepen dan echt geld kosten.

### Database zonder superuser

Is je PostgreSQL-gebruiker geen superuser, dan stopt `setup.sh`. Laat iemand met superuserrechten dan eenmalig dit uitvoeren (wachtwoorden zelf kiezen en daarna in `~/slingbag-cloud/env` zetten als `DB_OWNER_PASSWORD` en `DB_API_PASSWORD`):

```sql
CREATE ROLE slingbag_app NOLOGIN;
CREATE ROLE slingbag_owner LOGIN PASSWORD '…' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS;
CREATE ROLE slingbag_api LOGIN PASSWORD '…' NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app;
CREATE DATABASE slingbag OWNER slingbag_owner ENCODING 'UTF8' TEMPLATE template0;
REVOKE ALL ON DATABASE slingbag FROM PUBLIC;
GRANT CONNECT, TEMPORARY ON DATABASE slingbag TO slingbag_owner, slingbag_api;
```

## Beheren

| Script | Wat het doet |
|---|---|
| `status.sh` | Wat er draait, poorten, adressen, de vingerafdruk van het rootcertificaat en de publieke ondertekensleutel. |
| `gezondheid.sh` | Controleert PostgreSQL, de API (`/healthz`, `/readyz`, rechtstreeks en via Caddy), HTTPS met het rootcertificaat voor hostnaam en IP-adres, de WebSocket-route, de web-app en de download van het certificaat. Exitcode 1 bij een fout. |
| `start.sh [api\|caddy]` | Start of herstart de diensten. |
| `stop.sh [api\|caddy]` | Stopt ze; ze blijven ook na opnieuw inloggen uit, tot `start.sh`. |
| `logs.sh [api\|caddy] [-n REGELS] [--niet-volgen]` | Toont en volgt de logs in `~/slingbag-cloud/logs`. |
| `update.sh [--zonder-pull]` | Haalt de huidige branch van deze checkout op (alleen fast-forward), bouwt opnieuw, installeert en herstart. Nieuwe migraties draait de API zelf bij het starten. |
| `verwijder.sh [--ook-database] [--ook-bestanden]` | Stopt de diensten en verwijdert de LaunchAgents. Met `--ook-database` gaan de database en de rollen weg (alle gegevens), met `--ook-bestanden` ook `~/slingbag-cloud` (geheimen en het rootcertificaat; telefoons en de Pi moeten daarna opnieuw vertrouwen). |

De diensten zijn LaunchAgents van je eigen gebruiker:

| Label | Programma | Log |
|---|---|---|
| `nl.slingbag.cloud.api` | `~/slingbag-cloud/bin/run-api.sh` → `slingbag-api` op `127.0.0.1:8180` | `~/slingbag-cloud/logs/api.log` (bij een start boven 20 MB naar `api.log.1`) |
| `nl.slingbag.cloud.caddy` | `~/slingbag-cloud/bin/run-caddy.sh` → `caddy run` op `:443` en `:80` | `~/slingbag-cloud/logs/caddy.log` (Caddy roteert zelf), `caddy-start.log` |

Ze starten bij het inloggen en launchd start ze opnieuw na een crash of foutcode. Ze draaien als LaunchAgent, dus alleen zolang je bent ingelogd op de Mac mini. Wil je dat ze ook na een herstart zonder inloggen draaien, zet dan automatisch inloggen aan voor je gebruiker (Systeeminstellingen, Gebruikers en groepen).

Handmatig met launchctl:

```sh
launchctl print gui/$(id -u)/nl.slingbag.cloud.api           # status
launchctl kickstart -k gui/$(id -u)/nl.slingbag.cloud.api    # herstarten
```

## Telefoon: rootcertificaat vertrouwen

Telefoons vertrouwen Caddy's eigen CA niet vanzelf. Doe dit één keer per telefoon. Controleer daarbij de SHA-256-vingerafdruk uit `status.sh`, omdat het certificaat over gewone HTTP komt.

**iPhone (Safari)**

1. Open `http://<ip-van-de-mac>/slingbag-ca.crt` (het adres staat in `status.sh`, bijvoorbeeld `http://192.168.2.105/slingbag-ca.crt`) en kies *Sta toe*.
2. Instellingen → *Profiel gedownload* → *Installeer* (toegangscode, nogmaals *Installeer*).
3. Instellingen → Algemeen → Info → *Instellingen voor certificaatvertrouwen* → zet *Slingbag Mac mini (lokaal)* aan.
4. Open de web-app via `https://<hostnaam>.local` of `https://<ip-van-de-mac>`.

Safari op de iPhone heeft geen Web Bluetooth. Instellingen doorgeven via de telefoon werkt daar dus niet; de eerste installatie van een slingbag gaat op een iPhone via het netwerk "Slingbag" (pagina `/koppelen` van de slingbag).

**Android (Chrome)**

1. Open `http://<ip-van-de-mac>/slingbag-ca.crt`; het bestand wordt gedownload.
2. Instellingen → Beveiliging en privacy → Meer beveiligingsinstellingen → Versleuteling en inloggegevens → *Een certificaat installeren* → *CA-certificaat* → *Toch installeren* → kies het bestand. (De namen verschillen per merk; zoek in Instellingen op "certificaat".)
3. Open de web-app via `https://<ip-van-de-mac>`. Android vindt `.local`-namen niet altijd; het IP-adres werkt altijd. Web Bluetooth werkt in Chrome op Android zodra HTTPS vertrouwd is.

**Laptop**: macOS `sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain root.crt` (vraagt je wachtwoord), of open het bestand in Sleutelhangertoegang en zet het op *Altijd vertrouwen*. Op deze Mac mini zelf werkt dat ook; zonder dat geven browsers op de Mac mini een certificaatwaarschuwing. `curl` kan met `--cacert ~/slingbag-cloud/caddy/pki/authorities/local/root.crt`.

Het rootcertificaat is tien jaar geldig; Caddy vernieuwt de servercertificaten zelf. Krijgt de Mac een ander IP-adres, dan maakt Caddy bij de volgende start een certificaat voor het nieuwe adres (`start.sh caddy`). Geef de Mac mini in de router liever een vast adres (DHCP-reservering).

## Een slingbag koppelen

Een echte slingbag vertrouwt alleen cloudsleutels en API-adressen uit `slingbag/cloud_keys.json` in de software. Voor de Mac mini komen de sleutel en het adres uit een ontwikkelbestand dat de dienst alleen leest als hij met `--cloud-ontwikkelsleutels <pad>` is gestart (`slingbag/cloud/identity.py`). Dat bestand moet een gewoon bestand zijn (geen symbolische link), van root of van de dienstgebruiker, en mag geen rechten voor groep of anderen hebben (`chmod 600`); anders negeert de slingbag het. De dienst op de Pi draait als gewone gebruiker, dus het bestand is van die gebruiker: een bestand van root met `chmod 600` kan de dienst niet lezen. Via de lokale app of een instellingenpakket kan niemand een sleutel of adres toevoegen.

Koppelen kan alleen met een adres uit die lijst (`slingbag/cloud/sync.py`, `check_api_base`), en een `api_base` uit het koppelantwoord neemt de slingbag alleen over als het ook in de lijst staat. Het adres op de Pi moet daarom precies gelijk zijn aan `API_PUBLIC_URL` uit `status.sh`, bijvoorbeeld `https://riks-mac-mini-3569.local`.

### Met het hulpscript (aanbevolen)

1. Op de Mac mini: `cloud/deploy/macmini/status.sh`. Noteer het API-adres en de SHA-256-vingerafdruk van het rootcertificaat.
2. Kopieer het script naar de Pi en voer het daar uit (het vraagt om sudo):

   ```sh
   scp cloud/deploy/macmini/pi-verbind-macmini.sh pi@<slingbag>.local:
   ssh pi@<slingbag>.local
   bash pi-verbind-macmini.sh https://riks-mac-mini-3569.local --vingerafdruk A7:17:58:…
   ```

   Zit deze map al in de release op de Pi, dan staat het script daar ook als `~/slingbag/cloud/deploy/macmini/pi-verbind-macmini.sh` en is `scp` niet nodig.

   Liever geen download over HTTP? Kopieer dan `~/slingbag-cloud/caddy/pki/authorities/local/root.crt` met `scp` naar de Pi en gebruik `--ca root.crt` in plaats van `--vingerafdruk`.

   Het script:
   - zet het rootcertificaat in `/usr/local/share/ca-certificates/slingbag-macmini.crt` en draait `update-ca-certificates`, zodat Python (urllib en websockets) en curl de Mac mini vertrouwen;
   - controleert `https://…/healthz` en `/readyz` (vindt de Pi de `.local`-naam niet, controleer dan met `getent hosts riks-mac-mini-3569.local` en installeer zo nodig `libnss-mdns`);
   - haalt de publieke sleutel op via `/v1/cloud-keys` (over de nu vertrouwde HTTPS) en schrijft `/etc/slingbag/ontwikkelsleutels.json` met `keys` en `api_bases`, van de dienstgebruiker en `chmod 600`;
   - zet een systemd-override `/etc/systemd/system/slingbag.service.d/macmini.conf` die de bestaande opdracht uit `slingbag.service` aanvult met `--cloud-ontwikkelsleutels /etc/slingbag/ontwikkelsleutels.json`. Die override blijft staan als `deploy/install-pi.sh` de service opnieuw schrijft;
   - herstart de slingbag en laat zien welke sleutels hij nu vertrouwt.
3. Maak in de web-app bij de cliënt een koppelcode (*Apparaten*, koppelcode maken).
4. Zet de slingbag in koppelmodus: houd **geel en blauw samen 5 seconden** vast. Een nieuwe slingbag staat de eerste 10 minuten na de allereerste start vanzelf in koppelmodus.
5. Open de lokale app van de slingbag (`http://<slingbag>.local`), kaart *Cloud*, vul de koppelcode in en kies *Koppelen*. Daarna haalt de slingbag zijn instellingen op en verschijnt hij live in de web-app.

Terugdraaien op de Pi: `bash pi-verbind-macmini.sh --verwijder` (ontkoppel eerst in koppelmodus in de lokale app).

### Met de hand

```sh
# Op de Pi
sudo cp root.crt /usr/local/share/ca-certificates/slingbag-macmini.crt && sudo update-ca-certificates
curl https://riks-mac-mini-3569.local/v1/cloud-keys      # key_id en public_key overnemen
sudo install -d -m 755 /etc/slingbag
cat > /tmp/sleutels.json <<'EOF'
{"keys": [{"key_id": "<key_id>", "public_key": "<public_key>"}],
 "api_bases": ["https://riks-mac-mini-3569.local"]}
EOF
sudo install -m 600 -o pi -g pi /tmp/sleutels.json /etc/slingbag/ontwikkelsleutels.json
sudo systemctl edit slingbag     # [Service], ExecStart= (leeg), dan de bestaande ExecStart met
                                 # --cloud-ontwikkelsleutels /etc/slingbag/ontwikkelsleutels.json erachter
sudo systemctl restart slingbag
```

Vervang `pi` door de gebruiker uit `User=` in `/etc/systemd/system/slingbag.service`. Daarna stap 3 tot en met 5 hierboven.

Maak je de installatie op de Mac mini opnieuw met `--ook-bestanden`, dan krijgt de cloud een nieuwe ondertekensleutel en een nieuw rootcertificaat. Draai dan het hulpscript op de Pi opnieuw en koppel opnieuw.

## Testinstantie en rooktest

Een tweede, losse instantie naast de echte is handig om iets te proberen zonder de echte gegevens te raken. Kies een eigen map, database, label en poorten:

```sh
export SLINGBAG_HOME=~/slingbag-cloud-test SLINGBAG_DB=slingbag_test SLINGBAG_LABEL=nl.slingbag.cloud.test \
       SLINGBAG_HTTPS_PORT=18443 SLINGBAG_HTTP_PORT=18080 SLINGBAG_API_PORT=18180 \
       SLINGBAG_NEP_OPENROUTER_PORT=18099
cloud/deploy/macmini/setup.sh
```

Met `SLINGBAG_NEP_OPENROUTER_PORT` praat de API van die instantie met `cloud/e2e/nep_openrouter.py` in plaats van met OpenRouter (en staat de planner van de weekoverzichten uit). Dan kan de rooktest van het hele platform ertegen draaien, via Caddy, HTTPS en de WebSocket achter Caddy, met een gesimuleerde slingbag die alleen het rootcertificaat van Caddy vertrouwt:

```sh
python3 -m venv /tmp/rooktest-venv && /tmp/rooktest-venv/bin/pip install flask waitress websockets cryptography
PYTHON=/tmp/rooktest-venv/bin/python cloud/deploy/macmini/rooktest.sh    # met dezelfde SLINGBAG_HOME
```

`rooktest.sh` weigert een instantie zonder nep-OpenRouter: de rooktest maakt een organisatie, cliënten en apparaten aan en hoort niet in de echte database. Opruimen: `cloud/deploy/macmini/verwijder.sh --ook-database --ook-bestanden` (met dezelfde `SLINGBAG_HOME`).

Op 7 december 2026 is zo'n testinstantie op deze Mac mini opgezet: de gezondheidscontrole was in orde, de ontwikkel-login werkte via HTTPS (hostnaam en IP-adres) en de rooktest haalde 18 van de 18 stappen. Daarna is de testinstantie weer verwijderd en de echte instantie geïnstalleerd.

## Bekende beperkingen

- `API_ENV=dev`: geen echte login. Gebruik dit alleen thuis en zonder echte gegevens.
- De API krijgt bij het starten ook de verbinding als eigenaar (`MIGRATE_DATABASE_URL`) om te migreren. In Azure loopt dat net zo; voor een testopstelling is dat acceptabel.
- PostgreSQL van Homebrew staat standaard op `trust` voor verbindingen vanaf de Mac zelf; de wachtwoorden worden dan niet gecontroleerd. PostgreSQL luistert alleen op `localhost`, dus vanaf het netwerk kan niemand erbij.
- De diensten draaien alleen terwijl je ingelogd bent (LaunchAgent).
- Eén instantie van de API: de pogingenlimiet en de live-verbindingen staan in het geheugen van dat ene proces.

## Trend-demogegevens en demo-analyse

`seed-trends.sh` (door `setup.sh` aangeroepen) vult alleen de organisatie Demo Zorg met 6 verzonnen cliënten, 8 weken historie, patronen met suggesties, weekoverzichten en opgeslagen vragen (programma `cloud/api/cmd/demoseed`, code in `internal/demodata`). Idempotent; `seed-trends.sh --reset-demo` wist de gegevens van alleen Demo Zorg en bouwt ze opnieuw op (gebruikt de eigenaarsrol uit `MIGRATE_DATABASE_URL`). Zonder `OPENROUTER_API_KEY` draait de trendomgeving in demo-modus: weekoverzichten en vraagbox tonen opgeslagen analyses met het label "demo-analyse"; met een sleutel gebruikt de API de echte AI.
