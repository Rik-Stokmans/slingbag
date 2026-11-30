// Package templates is de eigenaar van: sjablonen voor activiteiten en hun onveranderlijke versies.
//
// Routes (tag "templates"); lezen mag iedere medewerker, wijzigen alleen admin en begeleider:
//
//	GET/POST          /v1/templates                          nieuw sjabloon = versie 1
//	GET/PATCH         /v1/templates/{templateId}             titel, beschrijving, categorie (geen nieuwe versie)
//	POST              /v1/templates/{templateId}/archive
//	GET/POST          /v1/templates/{templateId}/versions    nieuwe versie direct publiceren
//	GET               /v1/templates/{templateId}/versions/{version}
//	GET/PUT/DELETE    /v1/templates/{templateId}/draft       concept van de volgende versie
//	POST              /v1/templates/{templateId}/draft/publish
//
// Tabellen: activity_templates (met het concept in draft_*-kolommen, migratie 0020) en
// template_versions (onveranderlijk door een trigger).
//
// Werking:
//   - Een versie bevat één activiteit in het formaat van config.json zonder id (Content):
//     naam, uitnodiging, stappen (tekst, opname=null, optioneel kort), afsluiting, optioneel en.
//     Validate gebruikt dezelfde regels als slingbag/config.py plus de grenzen uit het contract.
//   - Concept → publiceren: het concept onthoudt op welke versie het is gebaseerd. Is er intussen
//     een nieuwere versie, dan weigert publiceren met 409 en moet het concept opnieuw worden
//     opgeslagen. Publiceren maakt een nieuwe rij en verhoogt latest_version in één transactie
//     (met de sjabloonrij vergrendeld, dus geen dubbele versienummers).
//   - Cliënten blijven op hun vastgepinde versie tot iemand ze bijwerkt (internal/clients).
package templates
