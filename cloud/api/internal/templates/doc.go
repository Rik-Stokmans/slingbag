// Package templates is de eigenaar van: sjablonen voor activiteiten en hun onveranderlijke versies.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "templates"):
//
//	GET/POST          /v1/templates
//	GET/PATCH         /v1/templates/{templateId}            titel, beschrijving, categorie
//	POST              /v1/templates/{templateId}/archive
//	GET/POST          /v1/templates/{templateId}/versions   nieuwe versie = nieuwe rij
//	GET               /v1/templates/{templateId}/versions/{version}
//
// Tabellen: activity_templates, template_versions (onveranderlijk door een trigger).
//
// Te bouwen:
//   - Een versie bevat de inhoud van één activiteit in het formaat van config.json zonder id:
//     naam, uitnodiging, stappen (tekst, opname=null, optioneel kort), afsluiting, optioneel en.
//     Valideer met dezelfde regels als slingbag/config.py (kort hooguit 200 tekens, minstens één stap).
//   - Een nieuwe versie verhoogt activity_templates.latest_version in dezelfde transactie.
//   - Wijzigen kan alleen door een nieuwe versie te maken; cliënten blijven op hun vastgepinde
//     versie tot iemand ze bijwerkt (zie internal/clients).
//   - Alleen admin en begeleider mogen schrijven; alleen_lezen mag lezen.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package templates
