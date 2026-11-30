# Slingbag-web-app

Web-app voor medewerkers van zorgorganisaties: Vite, React, TypeScript en react-router, installeerbaar als PWA. De typen voor de API komen rechtstreeks uit `../api/openapi.yaml`.

```sh
npm install
npm run dev         # http://localhost:5173, stuurt /v1 door naar de API op localhost:8080
npm run typecheck   # TypeScript zonder build
npm test            # vitest
npm run build       # typecheck + productiebuild in dist/ (met service worker)
npm run gen:api     # src/api/schema.d.ts opnieuw maken na een wijziging in openapi.yaml
npm run check:api   # controleren of schema.d.ts nog klopt met het contract
```

| Map | Inhoud |
|---|---|
| `src/api` | Getypte API-client (`openapi-fetch`) met token en organisatie in de headers; `schema.d.ts` is gegenereerd. |
| `src/auth` | Inlogstatus. Nu alleen de ontwikkel-login van de API (`VITE_AUTH_MODE=dev`); inloggen via Entra External ID (`oidc`) is nog niet gebouwd. |
| `src/layout` | De schil met het hoofdmenu: Organisatie, Sjablonen, Cliënten, Apparaten, Trends. |
| `src/pages/<domein>` | Eén map per domein; de eigenaar van dat domein bouwt daar zijn pagina's (zie `../README.md`). Nu nog lege pagina's. |

Instellingen: `VITE_API_BASE` (basis-URL van de API in productie, leeg = zelfde domein), `VITE_API_PROXY` (doel van de dev-proxy, standaard `http://localhost:8080`) en `VITE_AUTH_MODE`.

De sessie staat in `sessionStorage` van het tabblad en verdwijnt bij sluiten of na de vervaltijd van het token.
