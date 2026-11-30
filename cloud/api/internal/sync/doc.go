// Package sync is de eigenaar van: instellingenpakketten en gebeurtenissen (HTTPS en relay via de telefoon).
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "sync"):
//
//	GET   /v1/device/settings                     nieuwste ondertekende pakket (apparaat; 204 als niet nieuwer)
//	POST  /v1/device/settings/ack                 apparaat meldt toegepast of geweigerd
//	POST  /v1/device/events                       gebeurtenissenbatch (apparaat)
//	GET   /v1/clients/{clientId}/settings-preview payload die nu gemaakt zou worden (medewerker)
//	GET   /v1/devices/{deviceId}/settings         uitgegeven versies (medewerker)
//	POST  /v1/devices/{deviceId}/settings         nieuw pakket publiceren
//	GET   /v1/devices/{deviceId}/settings/latest  nieuwste pakket, voor relay via bluetooth
//	GET   /v1/devices/{deviceId}/events           gebeurtenissen (medewerker)
//	GET   /v1/clients/{clientId}/conversations    gesprekssamenvattingen (medewerker)
//	POST  /v1/relay/devices/{deviceId}/events     door de telefoon doorgegeven, apparaat-ondertekende batch
//	POST  /v1/relay/devices/{deviceId}/settings-ack
//	POST  /v1/devices/{deviceId}/relay-token      relaytoken (scope log) om via bluetooth het logboek te lezen
//
// Tabellen: settings_packages, device_events, conversation_summaries, devices (versies en ack_seq).
//
// Te bouwen (docs/protocol.md, paragrafen Instellingenpakket en Gebeurtenissen):
//   - Payload opbouwen volgens de mappingtabel; valideer hem met dezelfde regels als
//     slingbag/config.py voordat je ondertekent. Versie is strikt oplopend per apparaat.
//   - Bewaar het ondertekende pakket als tekst (settings_packages.package) en lever precies die bytes.
//   - Gebeurtenissen: INSERT … ON CONFLICT (device_id, seq) DO NOTHING; antwoord met ack_seq =
//     hoogste aaneengesloten seq. gesprek_samenvatting-gebeurtenissen gaan ook naar
//     conversation_summaries; weiger velden die op een transcriptie lijken.
//   - Relay: verifieer de apparaathandtekening (signing.VerifyEventBatch) en zet via = 'relay'.
//   - Exporteer MarkDirty(ctx, clientID) voor internal/clients.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package sync
