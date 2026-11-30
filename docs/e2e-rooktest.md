# Rooktest van het hele platform

De rooktest laat op één computer zien dat de onderdelen van het platform samenwerken: de Go-API, PostgreSQL met RLS, de AI-gateway, de trendomgeving en de cloudkoppeling van de slingbag. Er is geen Docker voor nodig en er gaat geen enkel verzoek naar een echte AI-dienst: een nep-OpenRouter geeft vaste antwoorden.

## Wat er draait

| Onderdeel | Hoe |
|---|---|
| PostgreSQL | Wegwerpcluster (`initdb` + `pg_ctl`) in een tijdelijke map, op een vrije poort. |
| Go-API | `cloud/api`, gebouwd en gestart met `API_ENV=dev`, een vaste ondertekensleutel voor deze run en migraties bij het starten. |
| Nep-OpenRouter | `cloud/e2e/nep_openrouter.py`: vaste antwoorden voor gesprek, geheugen, spraak en transcriptie. Het logt per verzoek alleen pad, model, aanbiedersregels en het begin van de sleutel. |
| Slingbag | `python -m slingbag --simulatie` met eigen datamap, zonder eigen OpenRouter-sleutel. `cloud/e2e/nep-piper` maakt stille spraak, zodat de slingbag zijn gewone flow doorloopt zonder stemmodel. |
| Testscript | `cloud/e2e/rooktest.py`: praat met de API zoals de web-app dat doet en met de lokale app van de slingbag zoals een begeleider dat doet. |

## Snel draaien

Vanuit de root van de repository:

```sh
export PATH=/opt/homebrew/bin:$PATH        # macOS met Homebrew: go, initdb, pg_ctl, psql
PYTHON=/pad/naar/venv/bin/python cloud/e2e/rooktest.sh
```

De Python-omgeving heeft `flask` en `waitress` nodig, en voor de live-stap ook `websockets`. `cryptography` maakt het ondertekenen sneller, maar is niet verplicht. Met `BEWAAR=1` blijft de werkmap met `api.log`, `pi.log`, `openrouter.jsonl` en de datamap van de slingbag bewaard. Het script stopt na afloop altijd alle processen en de database, ook als een stap mislukt.

In GitHub kan dezelfde test handmatig worden gestart: workflow **cloud**, *Run workflow*, met het vinkje voor de rooktest aan.

## De stappen

Elke stap print `OK` of `FOUT`; bij de eerste fout stopt de test.

1. **Beschikbaarheid.** `/readyz` van de API en `/api/status` van de slingbag antwoorden. De publieke sleutel van de cloud komt uit `/v1/cloud-keys`.
2. **Organisatie en medewerkers.** Een admin logt in met de ontwikkel-login (de organisatie wordt aangemaakt), geeft de organisatie een naam, maakt locatie De Linde en nodigt begeleider Bea uit. Bea logt daarna voor het eerst in, en daarmee wordt de uitnodiging gekoppeld (de medewerkerslijst heeft twee mensen). Er logt ook iemand met de rol alleen-lezen in.
3. **Sjabloon.** Bea maakt het sjabloon Koffie zetten met twee stappen (één met een korte versie) en een afsluiting; dat is meteen versie 1. Alleen-lezen krijgt 403 bij het maken van een sjabloon.
4. **Cliënt.** Bea maakt cliënt C-0001 aan, voegt de activiteit uit het sjabloon toe, maakt profiel Rustig (spreeksnelheid 0,9, wachttijd 90 s, korte stappen, spreekpauze 2,0 s), zet dat profiel actief met volume 60 en plant de activiteit op werkdagen om 10:30. Het voorbeeld van het instellingenpakket heeft geen fouten.
5. **Koppelen.** Bea maakt een koppelcode. De slingbag krijgt het adres van de lokale API en vertrouwt (alleen in dev) de sleutel van deze API. De code wordt ingetypt zoals een mens dat doet: kleine letters, met een spatie in plaats van het streepje. Daarna hoort de slingbag bij C-0001 en is de code niet nog een keer te gebruiken.
6. **Instellingenpakket.** De slingbag haalt het ondertekende pakket op, controleert het en past het toe: activiteit, profiel met spreekpauze, actief profiel, volume, planning en de naam van de gebruiker. De cloud ziet de bevestiging (ack).
7. **Live-opdracht.** Bea opent de WebSocket voor medewerkers. Zodra de slingbag online is, stuurt ze de opdracht volume 35. De slingbag voert die uit, de cloud krijgt de bevestiging en Bea ziet `command_result` (ok) en de apparaatstatus op haar WebSocket.
8. **Wijziging komt vanzelf door.** Bea verandert de spreeksnelheid van het profiel in de cloud. De cloud maakt een nieuw pakket en meldt dat via de WebSocket van de slingbag (`settings_available`); de slingbag haalt het op zonder dat iemand op synchroniseren drukt.
9. **Gebruik op de slingbag.** Bea nodigt via een live-opdracht uit voor Koffie zetten, de gebruiker drukt op groen (beginnen), Bea markeert via een live-opdracht dat ze een aanwijzing gaf, en de activiteit wordt gestopt.
10. **Hulpknop via de AI-gateway.** De slingbag staat op *hulpknop via de cloud* en heeft zelf geen sleutel. Er volgt een hulpgesprek met twee getypte beurten (simulatie zonder microfoon): "Welke dag is het vandaag?" en "Dank je, dat was het." Beide gespreksbeurten, het opwarmen, de spraak en de geheugenupdate gaan via de gateway naar de nep-OpenRouter. Gecontroleerd wordt dat elk verzoek `provider: {zdr: true, data_collection: "deny"}` en de sleutel van de cloud meestuurt, dat het gespreksmodel `anthropic/claude-sonnet-5.5` is en dat de kosten per aanroep in `/v1/ai/usage` staan. Het nepgeheugenmodel noemt de cliënt bij naam in zijn samenvatting; de slingbag moet die naam vervangen voordat iets de Pi verlaat.
11. **Gebeurtenissen en samenvatting in de cloud.** De gebeurtenissen `uitnodiging`, `keuze`, `hulp_begeleider` en `gesprek_samenvatting` staan in de cloud. De gesprekssamenvatting bevat geen naam en geen gesprekstekst, alleen de vaste velden.
12. **Trends.** Met de rol alleen-lezen: de aggregaten van vandaag tonen minstens één hulpgesprek, uitnodiging, gestarte activiteit en begeleiderhulp, en de begeleiderhulp per stap staat in de reeks. Het overzicht van de organisatie toont de cliënt. De vraagbox geeft een antwoord van het nepmodel. Een andere organisatie krijgt 404 op de trends van deze cliënt en op het apparaat.
13. **Ontkoppelen.** Bea ontkoppelt het apparaat in de cloud. Bij de volgende synchronisatie weigert de cloud de slingbag, en de slingbag stopt met synchroniseren.

## Handmatig, onderdeel voor onderdeel

Zo kun je dezelfde opstelling zelf opbouwen, bijvoorbeeld om de web-app ernaast te gebruiken. Kies vrije poorten; hieronder 55432 (PostgreSQL), 8080 (API), 8099 (nep-OpenRouter) en 8091 (slingbag).

```sh
W=$(mktemp -d)
initdb -D $W/pg -U postgres --auth=trust -E UTF8 --locale=C
pg_ctl -D $W/pg -l $W/postgres.log -w -o "-p 55432 -k $W -c listen_addresses=127.0.0.1" start
psql -h 127.0.0.1 -p 55432 -U postgres \
  -c "CREATE DATABASE slingbag" \
  -c "CREATE ROLE slingbag_app NOLOGIN" \
  -c "CREATE ROLE slingbag_api LOGIN PASSWORD 'rooktest' NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app"

python3 cloud/e2e/nep_openrouter.py --poort 8099 --log $W/openrouter.jsonl &

(cd cloud/api && go build -o $W/api ./cmd/api)
API_ENV=dev HTTP_ADDR=127.0.0.1:8080 API_PUBLIC_URL=http://127.0.0.1:8080 \
  DATABASE_URL="postgres://slingbag_api:rooktest@127.0.0.1:55432/slingbag?sslmode=disable" \
  MIGRATE_DATABASE_URL="postgres://postgres@127.0.0.1:55432/slingbag?sslmode=disable" \
  CLOUD_SIGNING_KEY=$(openssl rand -hex 32) CLOUD_SIGNING_KEY_ID=rooktest-1 \
  OPENROUTER_API_KEY=nep-sleutel OPENROUTER_BASE_URL=http://127.0.0.1:8099/api/v1 \
  LOG_FORMAT=text TRENDS_SCHEDULER=uit $W/api &

mkdir -p $W/stemmen && touch $W/stemmen/nl_NL-pim-medium.onnx $W/stemmen/en_US-lessac-medium.onnx
python3 -m slingbag --simulatie --data $W/pi --piper cloud/e2e/nep-piper --stemmen $W/stemmen \
  --host 127.0.0.1 --poort 8091 --microfoon geen &

python3 cloud/e2e/rooktest.py --api http://127.0.0.1:8080 --pi http://127.0.0.1:8091 \
  --openrouter-log $W/openrouter.jsonl
```

De web-app kan daarnaast met `cd cloud/web && VITE_API_PROXY=http://127.0.0.1:8080 npm run dev`; log in met de organisatie `rooktest-zorg`. De lokale app van de slingbag staat op http://127.0.0.1:8091.

Opruimen: stop de achtergrondprocessen (`kill %1 %2 %3`), dan `pg_ctl -D $W/pg -m fast stop` en `rm -rf $W`.

## Resultaat van de laatste run

Op 30 november 2026, op een Mac (Apple-chip) met Go 1.26, PostgreSQL 16 en Python 3.14 met `websockets` en `cryptography`: **13 van 13 stappen geslaagd**. Alle processen en de database waren na afloop gestopt.

Tijdens het bouwen van deze test kwam één echte fout boven, die nu is opgelost: de AI-gateway weigerde de gespreksverzoeken van de slingbag met 400. Sinds 0.5.1 stuurt de slingbag de systeemprompt als tekstdeel met `cache_control` (voor de promptcache), en de gateway accepteerde alleen gewone tekst. Hij accepteert nu ook tekstdelen en geeft ze ongewijzigd door.

Stap 8 controleert verder een koppeling die bij het samenvoegen is gelegd: na elke wijziging aan een cliënt die de slingbag raakt, maakt de API meteen een nieuw pakket en meldt dat aan de slingbag. Daarvoor kwam een wijziging pas door als de slingbag zelf weer kwam vragen (zonder WebSocket elke 15 minuten).

## Wat deze test niet laat zien

- Echte hardware: knoppen, lampje, geluid, microfoon en Bluetooth (de GATT-server via `bless`). Bluetooth meldt in de simulatie dat het alleen op de Raspberry Pi werkt.
- Echte AI: antwoorden, snelheid en kosten van OpenRouter. De nep-OpenRouter controleert alleen wat de gateway meestuurt.
- De web-app in een browser: de test gebruikt dezelfde API-routes, maar klikt niet door de schermen.
- Inloggen via Entra External ID: alleen de ontwikkel-login.
- Opvallend tijdens de test: na de live-opdracht volume 35 zette het volgende instellingenpakket het volume terug op 60, de waarde van de cliënt in de cloud. Of een live-volume blijvend moet zijn, moeten we nog afspreken.
