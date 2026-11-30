// Package org is de eigenaar van: organisatie, locaties en medewerkers.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "org" in openapi.yaml):
//
//	GET/PATCH        /v1/org                      eigen organisatie (lezen: iedereen, wijzigen: admin)
//	GET/POST         /v1/locations                locaties
//	GET/PATCH/DELETE /v1/locations/{locationId}
//	GET/POST         /v1/staff                    medewerkers en hun rol (admin)
//	PATCH/DELETE     /v1/staff/{userId}
//	GET              /v1/audit-log                auditlog van de organisatie (admin)
//
// Tabellen: organisations, locations, users, memberships, audit_log.
//
// Te bouwen:
//   - Organisatie lezen en de naam wijzigen; de slug verandert niet.
//   - Locaties beheren; archiveren in plaats van verwijderen als er cliënten aan hangen.
//   - Medewerkers toevoegen op e-mailadres met een rol (admin, begeleider, alleen_lezen). Bij de
//     eerste OIDC-login wordt de rij in users gekoppeld via (issuer, subject); tot die tijd is het
//     lidmaatschap een uitnodiging. Leg de gekozen aanpak vast in de README van dit pakket.
//   - De laatste admin van een organisatie mag zijn rol niet verliezen.
//   - Een helper voor het auditlog die andere pakketten kunnen gebruiken:
//     Audit(ctx, tx, action, entityType, entityID, details) — schrijft org_id, actor en request_id.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package org
