// Package trends is de eigenaar van: trendomgeving voor professionals: aggregaten, weekoverzicht en vraagbox.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "trends"):
//
//	GET   /v1/trends/overview                          aggregaten voor de organisatie
//	GET   /v1/trends/clients/{clientId}/aggregates     aggregaten per cliënt (per dag of week)
//	GET   /v1/trends/clients/{clientId}/digests        AI-weekoverzichten
//	POST  /v1/trends/clients/{clientId}/digests        weekoverzicht (opnieuw) laten maken
//	GET   /v1/trends/digests/{digestId}
//	POST  /v1/trends/questions                         vraag in gewone taal
//	GET   /v1/trends/questions                         eerdere vragen
//
// Tabellen: device_events, conversation_summaries (alleen lezen), trend_digests, trend_questions.
//
// Te bouwen:
//   - Vaste, org-gebonden aggregaatfuncties (bijv. hulpknop per dag, categorieën, uitkomsten,
//     misverstanden, activiteiten afgerond/afgebroken, tijdstip van de dag). Alles via WithOrgTx.
//   - Vraagbox: het model mag alleen deze vaste functies als tools aanroepen, met gevalideerde
//     parameters; nooit vrije SQL. Bewaar de toolaanroepen in trend_questions.tool_calls.
//   - Teksten zijn signalen, geen diagnoses ("vaker hulp gevraagd in de avond", niet "gaat achteruit").
//   - AI-aanroepen via internal/ai (kosten in ai_usage, purpose trends_overzicht of trends_vraag);
//     in tests met een nep-client, nooit echte aanroepen.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package trends
