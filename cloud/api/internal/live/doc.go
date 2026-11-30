// Package live is de eigenaar van: live-opdrachten en status via WebSocket.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "live"):
//
//	GET   /v1/device/ws                              WebSocket van het apparaat (apparaattoken)
//	POST  /v1/devices/{deviceId}/commands            opdracht geven: volume, hulp_begeleider, profiel, uitnodigen, stop
//	GET   /v1/devices/{deviceId}/commands            recente opdrachten met resultaat
//	GET   /v1/devices/{deviceId}/status              laatst bekende status
//	GET   /v1/live/ws                                WebSocket voor medewerkers (statusupdates van de organisatie)
//	POST  /v1/relay/devices/{deviceId}/status        status doorgegeven door de telefoon
//	POST  /v1/relay/devices/{deviceId}/command-acks  bevestiging doorgegeven door de telefoon
//
// Tabellen: device_commands, devices.last_status/last_seen_at.
//
// Te bouwen (docs/protocol.md, paragraaf Live-opdrachten):
//   - Opdrachttoken met signing.Signer.SignCommand, geldig Config.CommandTokenTTL; sla op in
//     device_commands. Lever via de WebSocket als het apparaat verbonden is; anders geeft het
//     antwoord delivery = "relay_nodig" zodat de telefoon het via bluetooth kan doorgeven.
//   - Meer API-instanties: NOTIFY slingbag_live met {org_id, device_id, cmd_id}; elke instantie
//     LISTENt en stuurt door naar de eigen verbonden WebSockets. Payload zonder inhoud (alleen id's).
//   - Kies een WebSocket-bibliotheek (bijv. github.com/coder/websocket) of de stdlib-hijack;
//     httpx.AccessLog ondersteunt http.ResponseController via Unwrap.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package live
