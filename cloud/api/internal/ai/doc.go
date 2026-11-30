// Package ai is de eigenaar van: AI-gateway voor de hulpknop en de AI-instellingen per organisatie.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "ai"):
//
//	POST  /v1/device/ai/chat           gesprek (Server-Sent Events, stream van OpenRouter)
//	POST  /v1/device/ai/transcribe     spraak naar tekst
//	POST  /v1/device/ai/speech         tekst naar spraak (audio terug)
//	POST  /v1/device/ai/memory         herinneringen bijwerken (eigen model, standaard Sonnet)
//	GET   /v1/device/ai/fillers        vulzinnen met versie, om vooraf als audio te maken
//	GET/PUT /v1/ai/settings            modellen per organisatie (admin)
//	GET   /v1/ai/models                toegestane modellen
//	GET   /v1/ai/usage                 kosten per dag, doel en model
//
// Tabellen: org_ai_settings, ai_usage.
//
// Te bouwen:
//   - Proxy naar OpenRouter met de sleutel uit Config.OpenRouterKey; elk verzoek krijgt
//     provider {"zdr": true, "data_collection": "deny"}. De Pi krijgt de sleutel nooit.
//   - Modellen uit org_ai_settings (standaard anthropic/claude-sonnet-5.5 voor gesprek én
//     geheugen; anthropic/claude-haiku-5.5 kiesbaar). Andere modellen alleen uit een vaste lijst.
//   - Inhoud (audio, tekst, herinneringen) gaat alleen door het geheugen: niet loggen, niet opslaan.
//     Wel per aanroep een rij in ai_usage met model, tokens, duur en kosten (uit de usage van OpenRouter).
//   - Een interface voor de OpenRouter-client zodat tests met opgenomen fixtures werken;
//     nooit echte aanroepen in tests.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package ai
