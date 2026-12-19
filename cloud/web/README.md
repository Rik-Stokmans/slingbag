# Slingbag-web-app

Web-app voor medewerkers van zorgorganisaties: Vite, React, TypeScript en react-router, installeerbaar als PWA. De typen voor de API komen rechtstreeks uit `../api/openapi.yaml`. De app werkt ook op telefoonbreedte en is met toetsenbord en schermlezer te bedienen.

```sh
npm install
npm run dev         # http://localhost:5173, stuurt /v1 door naar de API op localhost:8080
npm run demo        # zelfde, maar met de nep-API in de browser (geen Go-server nodig)
npm run typecheck   # TypeScript zonder build
npm test            # vitest + Testing Library
npm run build       # typecheck + productiebuild in dist/ (met service worker) + controle dat er geen nep-API in zit
npm run gen:api     # src/api/schema.d.ts opnieuw maken na een wijziging in openapi.yaml
npm run check:api   # controleren of schema.d.ts nog klopt met het contract
```

## Echte API of nep-API

| `VITE_API_MODE` | Wat gebeurt er |
|---|---|
| leeg (standaard) | De app praat met de Go-API (`VITE_API_BASE`, in dev via de proxy naar `VITE_API_PROXY`, standaard `http://localhost:8080`). Live-updates via de WebSocket `/v1/live/ws`. |
| `mock` | Een nep-API (MSW) draait in de browser met verzonnen voorbeelddata van een fictieve organisatie. Ook live-updates en twee nagebootste slingbags voor Bluetooth zitten erin. Niets verlaat de browser. De PWA-cache staat in deze modus uit, omdat de service workers van MSW en de PWA niet samen kunnen. |

De productiebouw bevat niets van de nep-API: `main.tsx` kijkt rechtstreeks naar `import.meta.env.VITE_API_MODE`, zodat Vite de code van `src/mocks` en MSW weglaat, en de service worker van MSW wordt uit `dist/` gehaald. Mock-chunks en `mockServiceWorker.js` staan bovendien in `globIgnores` van de PWA-precache. `npm run build` draait daarna `scripts/controleer-productiebouw.mjs`, dat stopt met een fout als er toch een mock-chunk, de MSW-worker of voorbeelddata in de bouw of de precache zit.

Inloggen gaat in beide gevallen met de ontwikkel-login (`VITE_AUTH_MODE=dev`): een e-mailadres, een korte organisatienaam en een rol. Inloggen via Entra External ID (`oidc`) is nog niet gebouwd. De sessie staat in `sessionStorage` van het tabblad en verdwijnt bij sluiten of na de vervaltijd van het token.

## Schermen

| Menu | Inhoud |
|---|---|
| Organisatie | Naam, locaties, medewerkers met hun rol en uitnodigen (beheerder), AI-instellingen (modellen, ‘alleen aanbieders zonder dataopslag’ dat standaard aan staat en dat alleen een beheerder bewust kan uitzetten, maandbudget met wat er deze maand is uitgegeven, bewaartermijn van transcripten als instelling van de organisatie) met kosten, auditlog (beheerder). Is het maandbudget op, dan krijgt een beheerder bovenaan elke pagina een melding: alleen de vraagbox en de automatische weekoverzichten staan dan stil, de hulpknop werkt door. |
| Sjablonen | Lijst met zoeken en categorie; een sjabloon bewerken (stappen met tekst, korte versie en Engelse tekst), publiceren als nieuwe versie, versies bekijken en als basis gebruiken. |
| Cliënten | Lijst en nieuwe cliënt; per cliënt activiteiten (met ‘update beschikbaar’ en bijwerken met behoud van aanpassingen, aanpassingen per stap), profielen (spreeksnelheid, antwoord wachttijd, knopuitleg, korte stappen) en spreekpauze, planning, instellingen, gesprekssamenvattingen en patronen en suggesties. Onder de samenvattingen zien beheerders en begeleiders de transcripten: alleen een beheerder zet ‘Transcripten delen’ per cliënt aan (standaard uit, met uitleg over wat er gedeeld wordt, de bewaartermijn en wie het mag lezen), en elke keer dat iemand een transcript opent, staat in het auditlog. ‘Alleen lezen’ ziet de instelling en de transcripten niet. |
| Apparaten | Slingbags met status, koppelcode maken, per apparaat live status, live bediening via de cloud (volume, begeleiderhulp ‘Iets gezegd/Voorgedaan/Overgenomen’, profiel wisselen, starten en stoppen), instellingen versturen, opdrachten en logboek. |
| Apparaten › Bluetooth | Web Bluetooth (alleen Chrome en Edge op Android en computer; op een iPhone een uitleg over de cloud en de hotspot): eerste installatie met wifi en koppelcode, bediening dichtbij en de brug die het ondertekende instellingenpakket naar de slingbag en het logboek naar de cloud doorgeeft (`docs/protocol.md` 8). Doorgeven kan alleen een begeleider of beheerder. Bij verbinden gaan instellingen en logboek één keer mee; het logboek elke minuut doorgeven staat standaard uit en is met een vinkje aan te zetten. Status en bevestigingen komen van de slingbag als ondertekend apparaatrapport (`{device_id, kind, body, ts, signature}`, `docs/protocol.md` 7.4) en gaan byte voor byte door; een melding zonder geldige rapportvorm geeft de app niet door. |
| Trends | Per organisatie of per cliënt: kerncijfers, hulpvragen per uur, onderwerpen, uitkomsten, herhaalde vragen, begeleiderhulp per stap, vergeleken met de vorige periode; AI-weekoverzichten per cliënt en een vraagbox. Overal staat dat het signalen zijn, geen diagnoses. Is het AI-budget op (de API antwoordt 402), dan legt de vraagbox in gewone taal uit dat hij tijdelijk stilstaat. Onder de cijfers van de organisatie staan de actieve patronen en suggesties van alle cliënten; een weekoverzicht noemt nieuwe patronen en openstaande suggesties. |
| Cliënt › Patronen en suggesties | Vragen en hulpvragen die bij de cliënt steeds terugkomen: hoe vaak in het venster (standaard 14 dagen), sinds wanneer, of het toeneemt of afneemt, een paar voorbeelden zonder namen en een label "Nieuw" in de eerste week. Per patroon 1 tot 3 praktische suggesties (bijvoorbeeld een label met een foto op de kast) met de knoppen Gedaan en Niet nuttig en een optionele notitie; na "gedaan" staat erbij hoe vaak het patroon vóór en na de aanpassing voorkwam. Alleen lezen ziet alles zonder knoppen. Er staat bij dat het signalen zijn, geen diagnoses. |

Wat een medewerker ziet, hangt af van de rol: met ‘alleen lezen’ verdwijnen alle bewerkknoppen, en organisatiebeheer is alleen voor de beheerder. De API controleert dit zelf ook.

## Mappen

| Map | Inhoud |
|---|---|
| `src/api` | Getypte API-client (`openapi-fetch`) met token en organisatie in de headers, laad- en actiehooks, live-bron (WebSocket), budgetstatus. `schema.d.ts` is gegenereerd uit `openapi.yaml` (ook budgetstatus, transcripten en bewaartermijn). |
| `src/auth` | Inlogstatus en rechten per rol. |
| `src/bluetooth` | Frames knippen en plakken (8.3), verbinding met terugval op 14 bytes (8.4), brug (8.5–8.6), eerste installatie, browsercontrole, nagebootste slingbag. |
| `src/components` | Gedeelde bouwstenen: formulieren, tabbladen, grafieken (SVG met tabelweergave), sjablooneditor. |
| `src/layout` | De schil met het hoofdmenu. |
| `src/mocks` | Nep-API (MSW) met voorbeelddata; gebruikt door de demomodus en de tests. |
| `src/pages/<domein>` | Eén map per domein (zie `../README.md`). |
