// Package devices is de eigenaar van: apparaten: koppelen, apparaat-authenticatie en beheer.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "devices"):
//
//	POST       /v1/clients/{clientId}/pairing-codes   koppelcode maken (medewerker, admin/begeleider)
//	POST       /v1/pairing/claim                      apparaat claimt de code met zijn publieke sleutel
//	POST       /v1/device/auth/challenge              uitdaging ophalen (apparaat, zonder token)
//	POST       /v1/device/auth/token                  ondertekende uitdaging inwisselen voor een apparaattoken
//	GET        /v1/devices                            apparaten van de organisatie
//	GET/PATCH  /v1/devices/{deviceId}                 naam, cliënt
//	POST       /v1/devices/{deviceId}/revoke          ontkoppelen
//
// Tabellen: devices, pairing_codes. Opzoeken vóór de organisatie bekend is via
// slingbag_pairing_lookup en slingbag_device_lookup.
//
// Te bouwen (precies volgens docs/protocol.md, paragraaf Koppelen en Apparaat-authenticatie):
//   - Koppelcode: 8 tekens uit signing.PairingAlphabet, getoond als XXXX-XXXX, standaard 15 minuten
//     geldig (Config.PairingCodeTTL), eenmalig. Bewaar alleen SHA-256(NormalizePairingCode(code)).
//   - Claim: signing.VerifyPairingClaim, code als gebruikt markeren, apparaat aanmaken met
//     public_key en key_fingerprint, antwoord met device_id en de publieke cloudsleutels.
//     Rate limiting per IP tegen raden van codes.
//   - Uitdaging en token: signing.Signer.SignChallenge, signing.VerifyChallengeResponse,
//     signing.Signer.IssueDeviceToken (Config.DeviceTokenTTL).
//   - Ingetrokken apparaten krijgen geen token meer (RequireDevice controleert dat ook per verzoek).
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package devices
