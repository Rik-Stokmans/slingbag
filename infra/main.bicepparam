// Parameters voor de testomgeving. Geheimen komen uit omgevingsvariabelen en staan nooit in git.
using './main.bicep'

param location = 'westeurope'
param environmentName = 'test'

// Eerste uitrol: false (er is nog geen registry en geen image). Daarna true met het image.
param deployApi = bool(readEnvironmentVariable('SLINGBAG_DEPLOY_API', 'false'))
param containerImage = readEnvironmentVariable('SLINGBAG_API_IMAGE', '')

param oidcIssuer = readEnvironmentVariable('SLINGBAG_OIDC_ISSUER')
param oidcAudience = readEnvironmentVariable('SLINGBAG_OIDC_AUDIENCE')
param oidcTrustEmailIssuers = readEnvironmentVariable('SLINGBAG_OIDC_TRUST_EMAIL_ISSUERS', '')
param signingKeyId = 'cloud-1'

param cloudSigningKey = readEnvironmentVariable('SLINGBAG_CLOUD_SIGNING_KEY')
param openRouterApiKey = readEnvironmentVariable('SLINGBAG_OPENROUTER_API_KEY', '')
param postgresAdminPassword = readEnvironmentVariable('SLINGBAG_PG_ADMIN_PASSWORD')
param postgresAppPassword = readEnvironmentVariable('SLINGBAG_PG_APP_PASSWORD')
