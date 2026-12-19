// Azure-infrastructuur voor het slingbag-platform (nog niet uitgerold; zie infra/README.md).
//
// Container Apps (Go-API) + Static Web Apps (web-app) + PostgreSQL Flexible Server, alles in een
// EU-regio. Geheimen (ondertekensleutel, OpenRouter-sleutel, databaseverbindingen) staan in Key
// Vault; de API leest ze via een beheerde identiteit, niet als platte omgevingsvariabele.
targetScope = 'resourceGroup'

// --- parameters ----------------------------------------------------------------------------------

@description('EU-regio voor alle resources (gegevens van cliënten blijven in de EU).')
@allowed([
  'westeurope'
  'northeurope'
  'swedencentral'
  'germanywestcentral'
  'francecentral'
])
param location string = 'westeurope'

@description('Regio van de Static Web App (alleen de hosting van de statische bestanden).')
@allowed([
  'westeurope'
])
param staticWebAppLocation string = 'westeurope'

@description('Voorvoegsel voor de namen van resources.')
@minLength(3)
@maxLength(12)
param namePrefix string = 'slingbag'

@description('Naam van de omgeving, bijvoorbeeld test of prod.')
@allowed([
  'test'
  'prod'
])
param environmentName string = 'test'

@description('Image van de API, bijvoorbeeld <acr>.azurecr.io/slingbag-api:0.1.0. Eerst bouwen en pushen.')
param containerImage string = ''

@description('false bij de eerste uitrol: dan bestaat de registry nog niet en is er nog geen image.')
param deployApi bool = true

@description('Uitgever (issuer) van Entra External ID voor medewerkers.')
param oidcIssuer string

@description('Audience (client-id van de API-registratie) in Entra External ID.')
param oidcAudience string

@description('Kommagescheiden issuers waarvan het e-mailadres ook zonder email_verified=true als gecontroleerd geldt. Leeg = een uitnodiging koppelt alleen bij email_verified=true.')
param oidcTrustEmailIssuers string = ''

@description('Id van de ondertekensleutel van de cloud (komt in elk pakket als key_id).')
param signingKeyId string = 'cloud-1'

@description('Ed25519-seed van de cloud (32 bytes, hex of base64url). Nooit in een bestand zetten.')
@secure()
param cloudSigningKey string

@description('OpenRouter-sleutel van de organisatie die het platform beheert. Leeg = AI-routes geven 503.')
@secure()
param openRouterApiKey string = ''

@description('Beheerder van PostgreSQL (eigenaar van het schema; draait de migraties).')
param postgresAdminLogin string = 'slingbagbeheer'

@secure()
@minLength(16)
param postgresAdminPassword string

@description('Wachtwoord van de inlogrol slingbag_api (zonder eigenaarsrechten; RLS geldt altijd).')
@secure()
@minLength(16)
param postgresAppPassword string

@description('Extra origins voor CORS naast de Static Web App, bijvoorbeeld een eigen domein.')
param corsExtraOrigins array = []

@minValue(1)
@maxValue(10)
param apiMaxReplicas int = 3

// --- namen ----------------------------------------------------------------------------------------

var suffix = take(uniqueString(resourceGroup().id), 6)
var baseName = '${namePrefix}-${environmentName}'
var names = {
  logs: 'log-${baseName}'
  identity: 'id-${baseName}-api'
  keyVault: take('kv${namePrefix}${environmentName}${suffix}', 24)
  registry: take('acr${namePrefix}${environmentName}${suffix}', 50)
  postgres: 'psql-${baseName}-${suffix}'
  environment: 'cae-${baseName}'
  api: take('${namePrefix}-api-${environmentName}', 32)
  web: 'swa-${baseName}'
}
var tags = {
  project: 'slingbag'
  omgeving: environmentName
}

// Ingebouwde rollen.
var roleKeyVaultSecretsUser = '4633458b-17de-408a-b874-0445c86b69e6'
var roleAcrPull = '7f951dda-4ed3-4680-a7ca-43fe172d538d'

// --- logging en identiteit --------------------------------------------------------------------------

resource logs 'Microsoft.OperationalInsights/workspaces@2023-09-01' = {
  name: names.logs
  location: location
  tags: tags
  properties: {
    sku: { name: 'PerGB2018' }
    retentionInDays: 30
  }
}

resource apiIdentity 'Microsoft.ManagedIdentity/userAssignedIdentities@2023-01-31' = {
  name: names.identity
  location: location
  tags: tags
}

// --- Key Vault met de geheimen ----------------------------------------------------------------------

resource vault 'Microsoft.KeyVault/vaults@2023-07-01' = {
  name: names.keyVault
  location: location
  tags: tags
  properties: {
    tenantId: subscription().tenantId
    sku: { family: 'A', name: 'standard' }
    enableRbacAuthorization: true
    enableSoftDelete: true
    softDeleteRetentionInDays: 90
    enablePurgeProtection: true
    publicNetworkAccess: 'Enabled'
  }
}

resource vaultReader 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(vault.id, apiIdentity.id, roleKeyVaultSecretsUser)
  scope: vault
  properties: {
    principalId: apiIdentity.properties.principalId
    principalType: 'ServicePrincipal'
    roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', roleKeyVaultSecretsUser)
  }
}

resource secretSigningKey 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = {
  parent: vault
  name: 'cloud-signing-key'
  properties: { value: cloudSigningKey, contentType: 'Ed25519-seed' }
}

resource secretOpenRouter 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = if (!empty(openRouterApiKey)) {
  parent: vault
  name: 'openrouter-api-key'
  properties: { value: openRouterApiKey }
}

resource secretDatabaseUrl 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = {
  parent: vault
  name: 'database-url'
  properties: {
    value: 'postgres://slingbag_api:${uriComponent(postgresAppPassword)}@${postgres.properties.fullyQualifiedDomainName}:5432/slingbag?sslmode=require'
  }
}

resource secretMigrateUrl 'Microsoft.KeyVault/vaults/secrets@2023-07-01' = {
  parent: vault
  name: 'migrate-database-url'
  properties: {
    value: 'postgres://${postgresAdminLogin}:${uriComponent(postgresAdminPassword)}@${postgres.properties.fullyQualifiedDomainName}:5432/slingbag?sslmode=require'
  }
}

// --- container registry ---------------------------------------------------------------------------

resource registry 'Microsoft.ContainerRegistry/registries@2023-07-01' = {
  name: names.registry
  location: location
  tags: tags
  sku: { name: 'Basic' }
  properties: {
    adminUserEnabled: false
  }
}

resource registryPull 'Microsoft.Authorization/roleAssignments@2022-04-01' = {
  name: guid(registry.id, apiIdentity.id, roleAcrPull)
  scope: registry
  properties: {
    principalId: apiIdentity.properties.principalId
    principalType: 'ServicePrincipal'
    roleDefinitionId: subscriptionResourceId('Microsoft.Authorization/roleDefinitions', roleAcrPull)
  }
}

// --- PostgreSQL ---------------------------------------------------------------------------------------

resource postgres 'Microsoft.DBforPostgreSQL/flexibleServers@2024-08-01' = {
  name: names.postgres
  location: location
  tags: tags
  sku: {
    name: 'Standard_B1ms'
    tier: 'Burstable'
  }
  properties: {
    version: '16'
    administratorLogin: postgresAdminLogin
    administratorLoginPassword: postgresAdminPassword
    storage: { storageSizeGB: 32, autoGrow: 'Enabled' }
    backup: { backupRetentionDays: 7, geoRedundantBackup: 'Disabled' }
    highAvailability: { mode: 'Disabled' }
    network: { publicNetworkAccess: 'Enabled' }
    authConfig: { passwordAuth: 'Enabled', activeDirectoryAuth: 'Disabled' }
  }
}

resource database 'Microsoft.DBforPostgreSQL/flexibleServers/databases@2024-08-01' = {
  parent: postgres
  name: 'slingbag'
  properties: { charset: 'UTF8', collation: 'en_US.utf8' }
}

// Alleen verkeer vanuit Azure (zoals Container Apps). Een VNet met private toegang is de volgende stap.
resource postgresAzureOnly 'Microsoft.DBforPostgreSQL/flexibleServers/firewallRules@2024-08-01' = {
  parent: postgres
  name: 'AllowAllAzureServicesAndResourcesWithinAzureIps'
  properties: { startIpAddress: '0.0.0.0', endIpAddress: '0.0.0.0' }
}

// --- web-app ------------------------------------------------------------------------------------------

resource web 'Microsoft.Web/staticSites@2023-12-01' = {
  name: names.web
  location: staticWebAppLocation
  tags: tags
  sku: { name: 'Free', tier: 'Free' }
  properties: {
    // Uitrollen gebeurt met het deploymenttoken vanuit een workflow, niet via een gekoppelde repository.
    allowConfigFileUpdates: true
  }
}

// --- API in Container Apps ------------------------------------------------------------------------------

resource environment 'Microsoft.App/managedEnvironments@2024-03-01' = {
  name: names.environment
  location: location
  tags: tags
  properties: {
    appLogsConfiguration: {
      destination: 'log-analytics'
      logAnalyticsConfiguration: {
        customerId: logs.properties.customerId
        sharedKey: logs.listKeys().primarySharedKey
      }
    }
  }
}

var apiPublicUrl = 'https://${names.api}.${environment.properties.defaultDomain}'
var corsOrigins = join(concat(['https://${web.properties.defaultHostname}'], corsExtraOrigins), ',')

var kvSecrets = concat([
  { name: 'database-url', keyVaultUrl: secretDatabaseUrl.properties.secretUri, identity: apiIdentity.id }
  { name: 'migrate-database-url', keyVaultUrl: secretMigrateUrl.properties.secretUri, identity: apiIdentity.id }
  { name: 'cloud-signing-key', keyVaultUrl: secretSigningKey.properties.secretUri, identity: apiIdentity.id }
], empty(openRouterApiKey) ? [] : [
  { name: 'openrouter-api-key', keyVaultUrl: secretOpenRouter!.properties.secretUri, identity: apiIdentity.id }
])

var secretEnv = concat([
  { name: 'DATABASE_URL', secretRef: 'database-url' }
  { name: 'MIGRATE_DATABASE_URL', secretRef: 'migrate-database-url' }
  { name: 'CLOUD_SIGNING_KEY', secretRef: 'cloud-signing-key' }
], empty(openRouterApiKey) ? [] : [
  { name: 'OPENROUTER_API_KEY', secretRef: 'openrouter-api-key' }
])

resource api 'Microsoft.App/containerApps@2024-03-01' = if (deployApi && !empty(containerImage)) {
  name: names.api
  location: location
  tags: tags
  identity: {
    type: 'UserAssigned'
    userAssignedIdentities: { '${apiIdentity.id}': {} }
  }
  properties: {
    managedEnvironmentId: environment.id
    configuration: {
      activeRevisionsMode: 'Single'
      ingress: {
        external: true
        targetPort: 8080
        transport: 'auto' // HTTP/1.1 met WebSocket-upgrade voor /v1/device/ws en /v1/live/ws
        allowInsecure: false
      }
      registries: [
        { server: registry.properties.loginServer, identity: apiIdentity.id }
      ]
      secrets: kvSecrets
    }
    template: {
      containers: [
        {
          name: 'api'
          image: containerImage
          resources: { cpu: json('0.5'), memory: '1Gi' }
          env: concat([
            { name: 'API_ENV', value: 'prod' }
            { name: 'HTTP_ADDR', value: ':8080' }
            { name: 'LOG_FORMAT', value: 'json' }
            { name: 'TRUST_PROXY_HEADERS', value: '1' }
            { name: 'API_PUBLIC_URL', value: apiPublicUrl }
            { name: 'CORS_ORIGINS', value: corsOrigins }
            { name: 'OIDC_ISSUER', value: oidcIssuer }
            { name: 'OIDC_AUDIENCE', value: oidcAudience }
            { name: 'OIDC_TRUST_EMAIL_ISSUERS', value: oidcTrustEmailIssuers }
            { name: 'CLOUD_SIGNING_KEY_ID', value: signingKeyId }
            { name: 'REPORT_TIMEZONE', value: 'Europe/Amsterdam' }
          ], secretEnv)
          probes: [
            {
              type: 'Liveness'
              httpGet: { path: '/healthz', port: 8080 }
              periodSeconds: 15
            }
            {
              type: 'Readiness'
              httpGet: { path: '/readyz', port: 8080 }
              periodSeconds: 10
              failureThreshold: 3
            }
          ]
        }
      ]
      scale: {
        // Minstens één replica: slingbags houden een WebSocket open en de planner van de
        // weekoverzichten draait in de API. Meer replica's delen live-opdrachten via LISTEN/NOTIFY.
        minReplicas: 1
        maxReplicas: apiMaxReplicas
        rules: [
          { name: 'http', http: { metadata: { concurrentRequests: '50' } } }
        ]
      }
    }
  }
  dependsOn: [
    vaultReader
    registryPull
    database
    postgresAzureOnly
  ]
}

// --- uitvoer ----------------------------------------------------------------------------------------

@description('Adres van de API; gebruik dit als VITE_API_BASE bij het bouwen van de web-app.')
output apiUrl string = apiPublicUrl

@description('Adres van de web-app.')
output webUrl string = 'https://${web.properties.defaultHostname}'

output registryLoginServer string = registry.properties.loginServer
output keyVaultName string = vault.name
output postgresHost string = postgres.properties.fullyQualifiedDomainName
output staticWebAppName string = web.name
