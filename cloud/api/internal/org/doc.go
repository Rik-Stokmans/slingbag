// Package org is de eigenaar van: organisatie, locaties, medewerkers en het auditlog.
//
// Routes (tag "org" in openapi.yaml):
//
//	GET/PATCH        /v1/org                      eigen organisatie (lezen: iedereen, wijzigen: admin)
//	GET/POST         /v1/locations                locaties (toevoegen: admin)
//	GET/PATCH/DELETE /v1/locations/{locationId}   DELETE archiveert (admin)
//	GET/POST         /v1/staff                    medewerkers (lijst: iedereen, uitnodigen: admin)
//	PATCH/DELETE     /v1/staff/{userId}           rol, locatie, verwijderen (admin)
//	GET              /v1/audit-log                auditlog (admin), nieuwste eerst, met cursor
//
// Tabellen: organisations, locations, users, memberships, audit_log.
//
// Keuzes (zie ook README.md in deze map):
//   - Uitnodigen gaat op e-mailadres: er komt een rij in users met oidc_issuer 'uitnodiging' en
//     een gewoon lidmaatschap. Bij de eerste login met dat (geverifieerde) e-mailadres koppelt
//     slingbag_claim_invitations (migratie 0020) de uitnodiging aan de echte identiteit.
//   - De laatste admin die al heeft ingelogd, kan zijn rol niet verliezen en niet worden verwijderd.
//   - Een locatie wordt gearchiveerd, nooit verwijderd; cliënten en medewerkers houden hun verwijzing.
//   - Audit(ctx, tx, action, entityType, entityID, details) is de helper voor alle pakketten:
//     schrijft org_id, actor (medewerker of apparaat) en request_id, binnen dezelfde transactie.
//
// Subpakketten: req (hulpmiddelen voor handlers van org, templates en clients) en orgtest
// (complete test-API op een wegwerp-PostgreSQL).
package org
