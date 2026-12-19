# Slingbag-platform (cloud)

Het slingbag-platform maakt van de slingbag iets wat een zorgorganisatie voor veel cliënten tegelijk kan inzetten. Een organisatie heeft een eigen omgeving. Medewerkers maken daar **sjablonen** van activiteiten (zoals koffiezetten) die meer medewerkers voor meer cliënten gebruiken. Per cliënt komen daar een planning, gebruikersprofielen en een gekoppelde slingbag bij. De slingbag haalt zijn instellingen zelf op via de thuiswifi; als dat niet lukt, kan de telefoon van een begeleider via Bluetooth helpen. Professionals zien in een trendomgeving hoe de hulpknop wordt gebruikt.

Deze map bevat de cloudkant. De software op de Pi staat in [`slingbag/`](../slingbag) en blijft zelfstandig werken, ook zonder cloud.

## Opbouw

```
cloud/
  api/          Go-API (stdlib net/http, pgx, PostgreSQL met RLS) — zie api/README.md
    openapi.yaml  contract voor alle domeinen (leidend)
    migrations/   SQL-schema
  web/          web-app voor medewerkers: Vite + React + TypeScript, installeerbaar als PWA
  e2e/          rooktest van het hele platform (zie docs/e2e-rooktest.md)
  deploy/macmini/  huidige testhosting op de Mac mini thuis (launchd, Caddy, Homebrew-PostgreSQL)
infra/          Bicep voor Azure (Container Apps, Static Web Apps, PostgreSQL, Key Vault); latere optie, niet uitgerold
docs/
  protocol.md              syncprotocol Pi ↔ cloud (ook via Bluetooth)
  protocol-testvectors.json  Ed25519-testvectoren voor Go én Python
  e2e-rooktest.md          rooktest: stappen en laatste resultaat
```

```
 Medewerker (browser/PWA) ──HTTPS──▶  Go-API  ──▶ PostgreSQL (RLS per organisatie)
        │                               ▲  │
        │ Web Bluetooth (Android/desktop)│  └──▶ OpenRouter (AI-gateway, zonder opslag)
        ▼                               │
     Slingbag (Pi) ──HTTPS + WebSocket──┘   (thuiswifi; iPhone: hotspot bij de eerste installatie)
```

Belangrijkste keuzes:

- **Eén organisatie, één afgeschermde omgeving.** Elke tabel met gegevens van een organisatie heeft `org_id` en Row-Level Security. De API zet per verzoek de organisatie in de databasetransactie; zonder die scope ziet de API niets.
- **Contract eerst.** `api/openapi.yaml` beschrijft alle routes. De web-app genereert er zijn typen uit (`npm run gen:api`).
- **Eén protocol, twee routes.** Instellingen, gebeurtenissen en opdrachten zijn dezelfde JSON-berichten over HTTPS of via de telefoon over Bluetooth. Alles wat ertoe doet is ondertekend (Ed25519), zodat de telefoon niets kan veranderen.
- **Privacy.** Geen transcripties van hulpknopgesprekken in de cloud: alleen een korte, gestructureerde samenvatting per gesprek. Herinneringen blijven op de Pi.
- **Rollen:** `admin` (beheer), `begeleider` (wijzigen) en `alleen_lezen`.

## Eigenaarschap

Het platform is zo opgezet dat meer ontwikkelaars (of agents) tegelijk kunnen bouwen zonder elkaars bestanden te wijzigen. Elk domein heeft één eigenaar en een eigen Go-pakket met een `Register`-functie die `cmd/api/main.go` al aanroept. In `openapi.yaml` is elke operatie getagd met dat pakket.

| Eigenaar (tag) | Go-pakket | Web-app | Wat | Tabellen |
|---|---|---|---|---|
| `platform`, `auth` | `cmd/api`, `internal/platform/*`, `internal/signing` | `src/api`, `src/auth`, `src/layout`, `App.tsx` | Basis: configuratie, database en RLS, migraties, inloggen, foutformaat, ondertekenen, testdatabase, app-shell | `schema_migrations`; schema in `0001_schema.sql` |
| `org` | `internal/org` | `src/pages/organisatie` | Organisatie, locaties, medewerkers en rollen, auditlog | `organisations`, `locations`, `users`, `memberships`, `audit_log` |
| `templates` | `internal/templates` | `src/pages/sjablonen` | Sjablonen met onveranderlijke versies | `activity_templates`, `template_versions` |
| `clients` | `internal/clients` | `src/pages/clienten` | Cliënten, activiteiten per cliënt (vastgepind op een versie, met aanpassingen en "update beschikbaar"), profielen, planning | `clients`, `profiles`, `client_activities`, `schedules` |
| `devices` | `internal/devices` | `src/pages/apparaten` | Koppelcodes, koppelen, apparaat-authenticatie, apparaten beheren | `devices`, `pairing_codes` |
| `sync` | `internal/sync` | `src/pages/apparaten` (samen met devices) | Instellingenpakketten maken en ondertekenen, gebeurtenissen en gesprekssamenvattingen ontvangen, relay via de telefoon | `settings_packages`, `device_events`, `conversation_summaries` |
| `live` | `internal/live` | `src/pages/apparaten` (live-paneel) | Live-opdrachten, WebSocket, status, LISTEN/NOTIFY tussen instanties | `device_commands` |
| `trends` | `internal/trends` | `src/pages/trends` | Aggregaten, AI-weekoverzicht per cliënt, vraagbox met vaste querytools | `trend_digests`, `trend_questions` |
| `ai` | `internal/ai` | (instellingen onder Organisatie) | AI-gateway voor de hulpknop (gesprek, spraak, transcriptie, geheugen, vulzinnen), modellen per organisatie, kosten | `org_ai_settings`, `ai_usage` |
| Pi-kant | `slingbag/` (Python) | — | Cloudclient op de Pi: koppelen, apparaattoken, pakketten toepassen, outbox voor gebeurtenissen, WebSocket, Bluetooth-GATT-server, lokale koppelpagina voor de hotspot, gesprekssamenvatting, vulzinnen | lokaal |

Regels voor iedereen:

- Werk alleen in je eigen pakket en je eigen pagina-map. Een wijziging in een gedeeld bestand (`internal/platform/*`, `internal/signing`, `cmd/api/main.go`, `migrations/0001_schema.sql`, `src/api`, `src/auth`, `App.tsx`, `Shell.tsx`) overleg je eerst met de basis.
- Schema-uitbreidingen gaan in een **nieuw** migratiebestand met een eigen nummer (`0002_…`). Spreek het nummer af om botsingen te voorkomen.
- Wijzig je het contract, draai dan `npm run gen:api` in `web/` en commit `schema.d.ts` mee.
- Wijzig je iets in `internal/signing`, draai dan `make testvectors` en laat de Pi-kant opnieuw testen.
- Geen echte AI-aanroepen in tests en geen tokens, transcripties of bodies in logs.

## Snel starten

```sh
# API (zie api/README.md voor de database)
cd cloud/api && make test && make run

# Web-app (in een tweede terminal); stuurt /v1 door naar localhost:8080
cd cloud/web && npm install && npm run dev
```

Open `http://localhost:5173` en log in met de ontwikkel-login (een e-mailadres, een korte organisatienaam en een rol). `cloud/web/.env.development` zet de web-app op de echte API; `npm run demo` gebruikt de nep-API in de browser.

Alles samen testen (API, database, nep-OpenRouter en een gesimuleerde slingbag): `cloud/e2e/rooktest.sh`, zie [`docs/e2e-rooktest.md`](../docs/e2e-rooktest.md).

## Hosting

Om te demonstreren draait het platform op de Mac mini thuis: de Go-API en de web-app achter een eigen Caddy (HTTPS met eigen CA op het lokale netwerk, en een loopback-ingang voor Cloudflare Tunnel), met de Homebrew-PostgreSQL als database en launchd voor het starten. `scripts/install-macmini.sh` zet alles in één opdracht neer; [`deploy/macmini/README.md`](deploy/macmini/README.md) beschrijft de installatie, de publieke URL achter Cloudflare Access, het vertrouwen van het rootcertificaat op telefoons en de Pi en het koppelen van een slingbag. Inloggen gaat in de demo-omgeving met een gedeeld demowachtwoord als een van drie demomedewerkers (beheerder, begeleider, alleen lezen) van de organisatie *Demo Zorg*; de echte login (Entra External ID) volgt later. Na elke push naar `testing` rolt `.github/workflows/deploy-macmini.yml` automatisch uit via een self-hosted runner.

Azure (Container Apps, Static Web Apps, PostgreSQL Flexible Server) is de latere optie voor echte organisaties, zodra er een echte login is. De Bicep-code staat in [`infra/`](../infra/README.md); daar is nog niets uitgerold.

## Nog af te spreken

De volgende keuzes zijn als standaard ingevuld en blijven instelbaar; Rik moet ze nog bevestigen:

- Alles in één repository (cloud onder `cloud/`, gedeelde documenten onder `docs/`).
- De privacygrens: alleen een gestructureerde samenvatting per gesprek, geen transcripties.
- Het gespreksmodel blijft `anthropic/claude-sonnet-5.5` tot een betaalde vergelijking is goedgekeurd; `anthropic/claude-haiku-5.5` is per organisatie te kiezen. Het geheugenmodel is een eigen instelling, ook standaard Sonnet.
- Hosting: voorlopig op de Mac mini thuis om te testen (zie *Hosting*); later Azure (Container Apps, Static Web Apps, PostgreSQL Flexible Server). In Azure is nog niets uitgerold.
