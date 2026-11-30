// Package clients is de eigenaar van: cliënten, hun activiteiten, profielen en planning.
//
// Status: alleen een lege Register-functie. De eigenaar van dit pakket bouwt de logica hier,
// zonder gedeelde bestanden aan te passen (cmd/api/main.go roept Register al aan).
//
// Routes (tag "clients"):
//
//	GET/POST          /v1/clients
//	GET/PATCH         /v1/clients/{clientId}                     code, naam, taal, volume, lampje, actief profiel, hulpknop
//	POST              /v1/clients/{clientId}/archive
//	GET/POST          /v1/clients/{clientId}/activities          activiteit uit een sjabloonversie
//	GET/PATCH/DELETE  /v1/clients/{clientId}/activities/{activityId}
//	POST              /v1/clients/{clientId}/activities/{activityId}/upgrade   naar nieuwste sjabloonversie
//	GET/POST          /v1/clients/{clientId}/profiles
//	PATCH/DELETE      /v1/clients/{clientId}/profiles/{profileId}
//	GET/POST          /v1/clients/{clientId}/schedules
//	PATCH/DELETE      /v1/clients/{clientId}/schedules/{scheduleId}
//
// Tabellen: clients, profiles, client_activities (+ view client_activity_status), schedules.
//
// Te bouwen:
//   - Cliënten hebben een pseudoniem code en een weergavenaam; nooit meer persoonsgegevens dan nodig.
//   - Een activiteit is vastgepind op een sjabloonversie met optionele overrides (gedeeltelijke
//     activiteit die over de versie heen gaat). update_available komt uit client_activity_status.
//   - key van activiteiten, profielen en planningsmomenten wordt het id op de Pi; houd het stabiel
//     en geldig voor de regex van slingbag/config.py (^[a-z0-9][a-z0-9_-]{0,39}$).
//   - Elke wijziging die de Pi raakt, roept na de commit sync.MarkDirty(clientID) aan (komt uit
//     internal/sync) zodat er een nieuw instellingenpakket wordt gemaakt.
//
// Algemene regels: alle databasetoegang via db.WithOrgTx met auth.Identity.Scope(); fouten via
// httpx; routes met Go 1.22-patronen ("GET /v1/…/{id}"); contract eerst in openapi.yaml; tests
// met testdb (echte PostgreSQL onder RLS).
package clients
