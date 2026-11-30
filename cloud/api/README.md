# Slingbag-API (Go)

De API van het slingbag-platform: zorgorganisaties beheren hier sjablonen, cliënten en slingbags, en de slingbags halen er hun instellingen op. Geschreven in Go 1.26 met alleen de standaardbibliotheek voor HTTP (routing met patronen als `GET /v1/clients/{clientId}`), pgx v5 met handgeschreven SQL, PostgreSQL met Row-Level Security en `log/slog`.

Het contract staat in [`openapi.yaml`](openapi.yaml) (OpenAPI 3.1) en is leidend: eerst het contract aanpassen, dan de route bouwen. Het syncprotocol met de Pi staat in [`docs/protocol.md`](../../docs/protocol.md).

## Wat er al is en wat nog niet

| Onderdeel | Status |
|---|---|
| `cmd/api` | Werkt: configuratie, logging, migraties bij de start, health (`/healthz`, `/readyz`), publieke sleutels (`/v1/cloud-keys`), alle domeinpakketten aangesloten, netjes afsluiten (planner, live-hub en databasepool). Een wijziging aan een cliënt (`clients.OnChange`) laat `sync.MarkDirty` meteen een nieuw pakket maken en aan de slingbag melden. Een test controleert dat elke operatie uit het contract een route heeft. |
| `Dockerfile` | Meertraps: bouwen met `golang:1.26`, draaien op `distroless/static` als niet-root, migraties en tijdzonegegevens ingebed. Lokaal niet gebouwd (geen Docker); de workflow `cloud.yml` bouwt het image. Uitrollen: zie [`infra/README.md`](../../infra/README.md). |
| `internal/platform/*` | Werkt en is getest: config, database met RLS-scope, migraties, auth (OIDC en ontwikkel-login), HTTP-hulpmiddelen, testdatabase. |
| `internal/signing` | Werkt en is getest tegen de testvectoren: canonieke JSON en alle ondertekende berichten van het protocol. |
| `migrations/0001_schema.sql` | Volledig schema voor alle domeinen, met RLS op elke tabel van een organisatie. `0009_trends_planner.sql` voegt een functie toe waarmee de planner van de weekoverzichten de actieve organisaties vindt. |
| `migrations/0002_beveiliging_transcripten.sql` | Na de beveiligingsreview: mislukte pogingen per koppelcode (na 5 verbrand), tijdstip van de laatste ondertekende status, `zdr_only` instelbaar, en opt-in transcripties (`clients.transcripten_delen`, `organisations.transcript_bewaartermijn_dagen`, tabel `conversation_transcripts` met een strenger RLS-beleid en een opruimfunctie). |
| `migrations/0020_org_sjablonen_clienten.sql` | Concepten van sjablonen, spreekpauze per profiel en het koppelen van uitnodigingen bij de eerste login. |
| `internal/org` | Werkt en is getest: organisatie, locaties, medewerkers met uitnodigingen en rollen, auditlog (zie [`internal/org/README.md`](internal/org/README.md)). |
| `internal/templates` | Werkt en is getest: sjablonen, concepten en onveranderlijke versies. |
| `internal/clients` | Werkt en is getest: cliënten, activiteiten vastgepind op een sjabloonversie met aanpassingen en bijwerken (samenvoegen per stap), profielen, planning; lezen komt in het auditlog. |
| `internal/devices` | Werkt en is getest: koppelcodes, koppelen, challenge-response met apparaattokens, apparaatbeheer en ontkoppelen. |
| `internal/sync` | Werkt en is getest: instellingenpakketten bouwen, valideren en ondertekenen (gelijk aan de testvector), ophalen met versie of ETag, bevestigen met een door het apparaat ondertekend rapport, gebeurtenissen en gesprekssamenvattingen, relay via de telefoon (alleen admin en begeleider), opt-in transcripties met bewaartermijn en auditregel bij elk lezen. |
| `internal/live` | Werkt en is getest: WebSockets voor apparaten en medewerkers, live-opdrachten met ondertekende tokens, status en bevestigingen alleen als ondertekend apparaatrapport, volume-opdracht ook bij de cliënt bewaard, LISTEN/NOTIFY tussen instanties. |
| `internal/ai` | Werkt en is getest (tegen een nep-OpenRouter): AI-gateway voor de hulpknop (gesprek als stream, transcriptie, spraak, geheugen, vulzinnen), modellen per organisatie, `zdr_only` per organisatie, kosten per aanroep, maandbudget (de hulpknop gaat altijd door), limiet per apparaat. |
| `internal/trends` | Werkt en is getest (met een nep-model): aggregaten per cliënt en organisatie, AI-weekoverzicht met controle van elke uitspraak, planner, vraagbox met vijf vaste querytools, teksten van het apparaat alleen afgebakend in prompts, stopt bij een bereikt maandbudget. Ziet nooit transcripties. |

## Mappen

```
cmd/api/              main: configuratie, afhankelijkheden, routes, afsluiten
cmd/testvectors/      maakt docs/protocol-testvectors.json
internal/platform/
  config/             instellingen uit omgevingsvariabelen
  db/                 pgx-pool, WithOrgTx (RLS-scope per transactie), foutcodes
  httpx/              JSON lezen/schrijven, foutformaat, request-id, logging, CORS, herstel na panic
  auth/               Identity, OIDC-JWT (Entra External ID), ontwikkeltokens, apparaattokens, rollen
  migrate/            ingebedde SQL-migraties uitvoeren
  testdb/             wegwerp-PostgreSQL voor tests (initdb + pg_ctl)
  app/                Deps: alles wat een domeinpakket nodig heeft
internal/signing/     canonieke JSON en Ed25519 (protocol)
internal/<domein>/    org, templates, clients, devices, sync, live, trends, ai
migrations/           NNNN_naam.sql, ingebed in de binary
openapi.yaml          het contract
```

## Lokaal draaien

Vereist: Go 1.26 en PostgreSQL 16 (bijvoorbeeld `brew install postgresql@16`). Docker is niet nodig.

```sh
createdb slingbag

# 1. Eén keer migreren als eigenaar (maakt ook de rol slingbag_app aan).
MIGRATE_DATABASE_URL="postgres://$USER@localhost/slingbag?sslmode=disable" make run   # stop met Ctrl-C na "migraties bijgewerkt"

# 2. Inlogrol voor de API: geen eigenaar en geen superuser, zodat RLS altijd geldt.
psql slingbag -c "CREATE ROLE slingbag_api LOGIN PASSWORD 'dev' NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app"

# 3. Starten.
export DATABASE_URL="postgres://slingbag_api:dev@localhost/slingbag?sslmode=disable"
export MIGRATE_DATABASE_URL="postgres://$USER@localhost/slingbag?sslmode=disable"
make run
```

Inloggen in dev:

```sh
curl -s localhost:8080/v1/auth/dev/login -H 'Content-Type: application/json' \
  -d '{"email":"rik@example.org","org_slug":"demo-zorg","role":"admin"}'
```

Dit maakt zo nodig de organisatie, de medewerker en het lidmaatschap aan en geeft een token voor `Authorization: Bearer …`. In productie (`API_ENV=prod`) bestaat deze route niet.

### Omgevingsvariabelen

| Variabele | Standaard | Betekenis |
|---|---|---|
| `API_ENV` | `dev` | `dev`, `test` of `prod`. Alleen dev en test staan de ontwikkel-login toe. |
| `HTTP_ADDR` | `:8080` | Adres om op te luisteren. |
| `DATABASE_URL` | leeg | Verbinding als app-rol (RLS). Leeg in dev: de API draait zonder database. Verplicht in prod. |
| `MIGRATE_DATABASE_URL` | leeg | Verbinding als eigenaar; als gezet, migreert de API bij de start. |
| `LOG_LEVEL`, `LOG_FORMAT` | `info`, `json` | `debug`…`error`; `json` of `text`. |
| `SHUTDOWN_TIMEOUT` | `15s` | Tijd voor lopende verzoeken bij afsluiten. |
| `CORS_ORIGINS` | leeg | Kommagescheiden origins van de web-app (alleen nodig als die op een ander domein staat). |
| `OIDC_ISSUER`, `OIDC_AUDIENCE` | leeg | Entra External ID; verplicht in prod. |
| `OIDC_JWKS_URL` | `<issuer>/discovery/v2.0/keys` | Sleutels van de OIDC-aanbieder. |
| `OIDC_TRUST_EMAIL_ISSUERS` | leeg | Kommagescheiden issuers waarvan het e-mailadres ook zonder `email_verified: true` als geverifieerd geldt (bijvoorbeeld Entra External ID, dat het adres bij aanmelden controleert). Anders koppelt een login alleen een uitnodiging bij `email_verified: true`. |
| `DEV_TOKEN_SECRET` | willekeurig | Geheim voor ontwikkeltokens; verboden in prod. |
| `CLOUD_SIGNING_KEY`, `CLOUD_SIGNING_KEY_ID` | tijdelijk in dev | Ed25519-seed (32 bytes, base64url of hex) en id; verplicht in prod. |
| `CLOUD_PUBLIC_KEYS` | leeg | Oudere publieke sleutels die nog gelden: `id=base64url,…`. |
| `OPENROUTER_API_KEY`, `OPENROUTER_BASE_URL` | leeg, OpenRouter | Voor de AI-gateway en de trendomgeving. Zonder sleutel geven de AI-routes 503 (de Pi valt terug op Piper). |
| `AI_CHAT_MODEL`, `AI_MEMORY_MODEL`, `AI_TRENDS_MODEL` | `anthropic/claude-sonnet-5.5` | Standaardmodellen voor nieuwe organisaties. |
| `AI_TRANSCRIPTION_MODEL`, `AI_SPEECH_MODEL` | Voxtral, Gemini TTS | Zelfde modellen als de Pi nu gebruikt. |
| `DEVICE_TOKEN_TTL`, `COMMAND_TOKEN_TTL`, `PAIRING_CODE_TTL` | `15m`, `60s`, `15m` | Geldigheid van apparaattokens, opdrachten en koppelcodes. |
| `API_PUBLIC_URL` | leeg | Adres van de API zoals een slingbag het gebruikt (`api_base` bij het koppelen); leeg = afgeleid van het verzoek. |
| `TRUST_PROXY_HEADERS` | leeg | `1` achter een proxy (zoals Azure Container Apps): dan gelden `X-Forwarded-For` en `X-Forwarded-Proto` voor de pogingenlimiet en `api_base`. |
| `TRUSTED_PROXY_HOPS` | `1` | Aantal vertrouwde proxy's vóór de API. Het IP-adres van de aanvrager is de zoveelste waarde van rechts in `X-Forwarded-For`; wat de aanvrager zelf links toevoegt, telt niet. |
| `REPORT_TIMEZONE` | `Europe/Amsterdam` | Tijdzone voor dagen, uren en weken in trends en kostenoverzichten. |
| `AI_DEVICE_RATE_PER_MIN`, `AI_DEVICE_BURST` | `60`, `20` | Limiet op AI-verzoeken per apparaat (per API-instantie). |
| `USD_EUR_RATE` | `0.92` | Koers van dollar naar euro voor het AI-maandbudget (OpenRouter rekent in dollars). Is het budget van een organisatie bereikt, dan stoppen alleen de vraagbox en de weekoverzichten (402); de hulpknop gaat door met de header `X-Slingbag-Budget: overschreden`. |
| `AI_FILLER_DELAY_MS` | `1200` | Na zoveel ms zonder antwoord speelt de Pi een vulzin. |
| `TRENDS_MAX_TOOL_STEPS` | `6` | Harde grens op modelaanroepen per vraag in de vraagbox (hooguit 10). |
| `TRENDS_QUESTIONS_PER_HOUR` | `30` | Vragen per medewerker per uur. |
| `TRENDS_SCHEDULER`, `TRENDS_SCHEDULER_INTERVAL` | aan, `1h` | `uit` zet de planner van de weekoverzichten uit; in `API_ENV=test` staat hij altijd uit. |

## Testen

```sh
make test          # go vet + go test ./...
make test-db       # zelfde, maar faalt als PostgreSQL ontbreekt (voor CI)
make testvectors   # docs/protocol-testvectors.json opnieuw maken
```

Databasetests starten zelf een wegwerp-PostgreSQL (`internal/platform/testdb`): `initdb` in een tijdelijke map, luisteren op een vrije poort op 127.0.0.1, migraties uitvoeren en per test een verse database. Na afloop wordt de cluster gestopt en de map verwijderd. De binaries worden gezocht via `PG_BIN`, `PATH`, `/opt/homebrew/bin`, `/usr/local/bin` en `/usr/lib/postgresql/*/bin`; ontbreken ze, dan slaan de databasetests over.

Met `TESTDB_URL` (bijvoorbeeld `postgres://postgres@localhost:5432/postgres?sslmode=disable`) gebruiken de tests een bestaande server, zoals de PostgreSQL-servicecontainer in de workflow `cloud.yml`. Maak daar vooraf de rollen `slingbag_app` en `slingbag_api` aan, omdat de testpakketten tegelijk draaien.

`golangci-lint` (v2, instellingen in `.golangci.yml`) draait in de workflow; lokaal: `golangci-lint run ./...`.

De rooktest van het hele platform (API, PostgreSQL, nep-OpenRouter en een gesimuleerde slingbag) staat in [`docs/e2e-rooktest.md`](../../docs/e2e-rooktest.md).

Belangrijke tests:

- `internal/platform/db/rls_test.go`: vult twee organisaties via de app-rol en bewijst dat de ene niets van de andere ziet of kan wijzigen, in elke tabel; controleert ook dat elke tabel met `org_id` RLS heeft (bewaakt toekomstige migraties).
- `internal/signing`: canonieke JSON, ondertekenen, domeinscheiding, en controle van het testvectorbestand (actueel én onafhankelijk nagerekend).
- `cmd/api/openapi_test.go`: elke operatie heeft precies één eigenaar-tag, unieke operationId's, alle `$ref`'s bestaan.
- `cmd/api/openapi_test.go` (`TestEveryOperationHasRoute`): geen operatie uit het contract zonder route.
- `internal/org`, `internal/templates`, `internal/clients`: via de HTTP-API (met `internal/org/orgtest`) dat organisatie B voor elke route van organisatie A "niet gevonden" krijgt, dat `alleen_lezen` elke schrijfroute geweigerd krijgt, en dat de naam van een cliënt nooit in het log of het auditlog komt.

## Afspraken voor domeinpakketten

1. **Eén ingang:** `func Register(mux *http.ServeMux, d *app.Deps)`. `cmd/api/main.go` roept die al aan; je hoeft geen gedeelde bestanden te wijzigen.
2. **Routes** met Go-patronen en de helpers uit `app.Deps`:

   ```go
   mux.Handle("GET /v1/clients/{clientId}", d.Staff(getClient))         // iedere medewerker
   mux.Handle("PATCH /v1/clients/{clientId}", d.Writer(updateClient))   // admin en begeleider
   mux.Handle("PUT /v1/ai/settings", d.Admin(updateAISettings))         // alleen admin
   mux.Handle("POST /v1/device/events", d.Device(postEvents))           // apparaattoken
   ```

3. **Database alleen via `db.WithOrgTx`** met `auth.MustFromContext(ctx).Scope()`. Zet `org_id` ook expliciet in elke `INSERT`. Zonder scope ziet de app-rol niets.
4. **Fouten** als `*httpx.Error` teruggeven (`httpx.NotFound(…)`, `httpx.Validation(…)`); meldingen in gewoon Nederlands. Een rij van een andere organisatie is voor de API "niet gevonden".
5. **Schema wijzigen** = een nieuw migratiebestand (`0002_…sql`), nooit een bestaand bestand aanpassen. Nieuwe tabel met `org_id`: RLS aan en beleid erbij, anders faalt de RLS-test.
6. **Tests** met `testdb.New(t)` (en `TestMain` met `testdb.Main`). Nooit echte AI-aanroepen: gebruik nep-clients en opgenomen fixtures.
7. **Privacy:** log geen bodies, tokens of inhoud van gesprekken. `httpx.AccessLog` logt alleen methode, pad, status en duur.

## Hosting (doel, niet uitgerold)

Het beoogde doel is Azure: de API als container in Azure Container Apps, de web-app in Azure Static Web Apps en PostgreSQL Flexible Server, met de geheimen in Key Vault. De Bicep-code en de stappen staan in [`infra/`](../../infra/README.md); er is nog niets uitgerold. De workflow [`cloud.yml`](../../.github/workflows/cloud.yml) test de API (met een PostgreSQL-servicecontainer), draait golangci-lint, bouwt het image, test en bouwt de web-app en controleert de Bicep-code. De bestaande workflows van de slingbag blijven ongewijzigd.
