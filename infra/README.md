# Infrastructuur in Azure

> **Huidige testhosting: de Mac mini thuis.** Om snel te testen draait het platform voorlopig op de Mac mini, alleen op het lokale netwerk en met de ontwikkel-login; zie [`cloud/deploy/macmini/README.md`](../cloud/deploy/macmini/README.md). Azure, zoals hieronder beschreven, is de latere optie voor echte organisaties, zodra de web-app een echte login (OIDC) heeft.

In deze map staat de infrastructuur van het slingbag-platform als Bicep-code. Er is nog **niets uitgerold**. De template is gecontroleerd met `bicep build` en `bicep lint` (lokaal en in de workflow `cloud.yml`), maar nog niet tegen een echt Azure-abonnement uitgevoerd.

## Wat er wordt aangemaakt

Alles staat in één resourcegroep in een EU-regio (standaard West-Europa), zodat gegevens van cliënten in de EU blijven.

| Resource | Waarvoor |
|---|---|
| Container Apps-omgeving + Container App `slingbag-api-<omgeving>` | De Go-API (image uit `cloud/api/Dockerfile`). Minstens één replica, omdat slingbags een WebSocket openhouden en de planner van de weekoverzichten in de API draait. Bij meer replica's verdelen ze live-opdrachten via PostgreSQL LISTEN/NOTIFY. |
| PostgreSQL Flexible Server 16 (Burstable B1ms) + database `slingbag` | Alle gegevens, met Row-Level Security per organisatie. TLS verplicht. |
| Static Web App (Free) | De web-app voor medewerkers (`cloud/web`, PWA). |
| Key Vault (RBAC, purge protection) | De ondertekensleutel van de cloud, de OpenRouter-sleutel en de twee databaseverbindingen. |
| Beheerde identiteit `id-<prefix>-<omgeving>-api` | Leest de geheimen uit Key Vault en haalt het image uit de registry. Er staan geen wachtwoorden in de configuratie van de Container App. |
| Container Registry (Basic) | Het image van de API. |
| Log Analytics-werkruimte | Logboeken van de API (JSON, zonder tokens, transcripties of namen van cliënten). |

## Uitrollen, stap voor stap

Nodig: de Azure CLI (`az`) met Bicep, `psql` en rechten om rollen toe te wijzen in de resourcegroep. Docker is niet nodig: `az acr build` bouwt het image in Azure.

1. Maak een resourcegroep:

   ```sh
   az group create --name rg-slingbag-test --location westeurope
   ```

2. Zet de geheimen in omgevingsvariabelen van je eigen shell. Ze komen nooit in een bestand of in git:

   ```sh
   export SLINGBAG_CLOUD_SIGNING_KEY="$(openssl rand -hex 32)"   # Ed25519-seed van de cloud
   export SLINGBAG_PG_ADMIN_PASSWORD="$(openssl rand -base64 24)"
   export SLINGBAG_PG_APP_PASSWORD="$(openssl rand -base64 24)"
   export SLINGBAG_OIDC_ISSUER="https://<tenant>.ciamlogin.com/<tenant-id>/v2.0"
   export SLINGBAG_OIDC_AUDIENCE="<client-id van de API-registratie>"
   # Alleen als de tokens van Entra External ID geen email_verified=true meesturen: dan de issuer
   # hierboven, anders koppelt een eerste login geen uitnodiging. Leeg laten als de claim er wel is.
   export SLINGBAG_OIDC_TRUST_EMAIL_ISSUERS=""
   export SLINGBAG_OPENROUTER_API_KEY="<sleutel>"   # mag leeg blijven; dan geven de AI-routes 503
   ```

   Bewaar de ondertekensleutel ook veilig buiten Azure. Met dezelfde seed blijft de publieke sleutel gelijk, en die moet in `slingbag/cloud_keys.json` staan voordat slingbags pakketten van deze cloud vertrouwen.

3. Eerste uitrol, nog zonder API (de registry bestaat dan nog niet):

   ```sh
   az deployment group create --resource-group rg-slingbag-test \
     --template-file infra/main.bicep --parameters infra/main.bicepparam
   ```

4. Bouw het image in de registry die net is gemaakt (`registryLoginServer` in de uitvoer):

   ```sh
   az acr build --registry <acr-naam> --image slingbag-api:0.1.0 --build-arg VERSION=0.1.0 cloud/api
   ```

5. Maak de twee databaserollen aan. Sta daarvoor tijdelijk je eigen IP-adres toe in de firewall van de PostgreSQL-server en log in als beheerder:

   ```sh
   psql "host=<postgresHost> dbname=slingbag user=slingbagbeheer sslmode=require" \
     -c "CREATE ROLE slingbag_app NOLOGIN" \
     -c "CREATE ROLE slingbag_api LOGIN PASSWORD '$SLINGBAG_PG_APP_PASSWORD' NOSUPERUSER NOBYPASSRLS IN ROLE slingbag_app"
   ```

   De API migreert zelf bij het starten (als beheerder, via `MIGRATE_DATABASE_URL`) en werkt daarna als `slingbag_api`, zodat RLS altijd geldt. Haal de tijdelijke firewallregel daarna weer weg.

6. Tweede uitrol, nu met de API:

   ```sh
   export SLINGBAG_DEPLOY_API=true
   export SLINGBAG_API_IMAGE="<acr-naam>.azurecr.io/slingbag-api:0.1.0"
   az deployment group create --resource-group rg-slingbag-test \
     --template-file infra/main.bicep --parameters infra/main.bicepparam
   ```

   Controleer daarna `https://<apiUrl>/readyz` en `https://<apiUrl>/v1/cloud-keys`.

7. Bouw de web-app met het adres van de API en zet hem op de Static Web App:

   ```sh
   cd cloud/web
   VITE_API_BASE="<apiUrl>" npm run build
   npx @azure/static-web-apps-cli deploy dist --deployment-token "$(az staticwebapp secrets list \
     --name <staticWebAppName> --query properties.apiKey -o tsv)" --env production
   ```

   `public/staticwebapp.config.json` regelt de terugval naar `index.html` en een paar beveiligingsheaders. De CORS-instelling van de API staat het adres van de Static Web App al toe.

8. Zet in de GitHub-repository de variabele `SLINGBAG_API_BASE` op het adres van de API, zodat de workflow de web-app met dat adres bouwt.

## Wat er nog ontbreekt

- **Inloggen in productie.** De API controleert in productie tokens van Entra External ID, maar de tenant en de app-registraties moeten nog worden ingericht, en de web-app kent alleen de ontwikkel-login. Tot dat klaar is, is een uitrol met `API_ENV=prod` alleen bruikbaar voor slingbags en voor tests van de API.
- **Netwerk.** De database is bereikbaar voor alle Azure-diensten (met wachtwoord en TLS). Een VNet met private toegang voor PostgreSQL en Key Vault is de logische volgende stap.
- **Uitrollen vanuit GitHub.** De workflow `cloud.yml` bouwt en test alleen. Uitrollen (met OIDC-federatie naar Azure in plaats van opgeslagen sleutels) is bewust nog niet toegevoegd.
- **Limieten per replica.** De pogingenlimiet bij koppelen en de AI-limiet per apparaat houdt elke replica in zijn eigen geheugen bij.
- **Sleutelrotatie.** Een nieuwe ondertekensleutel kan via `CLOUD_SIGNING_KEY` en `CLOUD_SIGNING_KEY_ID`; oude publieke sleutels blijven geldig via `CLOUD_PUBLIC_KEYS`. Die variabele zit nog niet in de template.
