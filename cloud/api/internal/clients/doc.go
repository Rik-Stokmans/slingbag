// Package clients is de eigenaar van: cliënten, hun activiteiten, profielen en planning.
//
// Routes (tag "clients"); lezen mag iedere medewerker en komt in het auditlog, wijzigen alleen
// admin en begeleider:
//
//	GET/POST          /v1/clients                                nieuwe cliënt krijgt profiel "standaard"
//	GET/PATCH         /v1/clients/{clientId}                     code, naam, taal, volume, lampje, actief profiel, hulpknop
//	POST              /v1/clients/{clientId}/archive             daarna alleen nog lezen
//	GET/POST          /v1/clients/{clientId}/activities          activiteit uit een sjabloonversie
//	GET/PATCH/DELETE  /v1/clients/{clientId}/activities/{activityId}
//	POST              /v1/clients/{clientId}/activities/{activityId}/upgrade          naar een andere sjabloonversie
//	GET               /v1/clients/{clientId}/activities/{activityId}/upgrade-preview  resultaat zonder opslaan
//	GET/POST          /v1/clients/{clientId}/profiles
//	PATCH/DELETE      /v1/clients/{clientId}/profiles/{profileId}
//	GET/POST          /v1/clients/{clientId}/schedules
//	PATCH/DELETE      /v1/clients/{clientId}/schedules/{scheduleId}
//
// Tabellen: clients, profiles, client_activities (+ view client_activity_status), schedules.
//
// Werking:
//   - De weergavenaam (display_name) staat alleen in antwoorden aan medewerkers; nooit in logs of
//     het auditlog (daar staan id's, codes en welke velden zijn gewijzigd).
//   - Een activiteit is vastgepind op een sjabloonversie met aanpassingen (overrides): een
//     gedeeltelijke activiteit die per veld over de versie heen gaat (docs/protocol.md).
//     ResolveContent geeft de uiteindelijke inhoud; internal/sync gebruikt die voor het pakket.
//   - Bijwerken (upgrade) voegt de aanpassingen samen met de nieuwe versie: per veld, en voor
//     stappen per stap met een driewegsamenvoeging (diff3) met de vastgepinde versie als basis.
//     Alleen als de cliënt en het sjabloon hetzelfde onderdeel verschillend veranderden, is er een
//     conflict; on_conflict kiest dan weigeren (409 met details.conflicts), aanpassing of sjabloon.
//   - key van activiteiten, profielen en planningsmomenten wordt het id op de Pi; automatisch
//     gekozen sleutels zijn stabiel en geldig voor ^[a-z0-9][a-z0-9_-]{0,39}$.
//   - Elke wijziging die de Pi raakt, roept na de commit de functies van OnChange aan; internal/sync
//     registreert daar MarkDirty (zonder importcyclus).
package clients
