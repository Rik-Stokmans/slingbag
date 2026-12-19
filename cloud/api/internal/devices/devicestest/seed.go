package devicestest

import (
	"context"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

// Org is een gevulde organisatie: medewerkers per rol en één cliënt met profielen, een
// activiteit uit een sjabloon (met aanpassingen) en planning. De gegevens leveren precies de
// payload van de testvector settings_package op.
type Org struct {
	ID       string
	Slug     string
	Users    map[string]string // rol → user_id
	Client   string
	Template string
	Version  string
	Activity string
}

// ActivityContent is de sjablooninhoud (versie 1). De cliënt past naam en stappen aan.
const ActivityContent = `{
  "naam": "Koffie zetten",
  "uitnodiging": {"tekst": "Het is koffietijd ☕. Wil je koffiezetten?", "opname": null},
  "stappen": [
    {"tekst": "Pak je favoriete kopje.", "opname": null, "kort": "Kopje pakken."},
    {"tekst": "Zet het kopje onder het koffiezetapparaat.", "opname": null},
    {"tekst": "Druk op de knop van het apparaat.", "opname": null, "kort": "Knop indrukken."},
    {"tekst": "Neem het kopje mee naar de tafel.", "opname": null}
  ],
  "afsluiting": {"tekst": "Goed gedaan. Geniet van je koffie!", "opname": null},
  "en": {"naam": "making coffee", "stappen": []}
}`

// ActivityOverrides zijn de aanpassingen voor de cliënt.
const ActivityOverrides = `{
  "naam": "koffiezetten",
  "stappen": [
    {"tekst": "Pak je favoriete kopje.", "opname": null, "kort": "Kopje pakken."},
    {"tekst": "Zet het kopje onder het koffiezetapparaat.", "opname": null, "kort": null},
    {"tekst": "Druk op de knop van het apparaat.", "opname": null, "kort": "Knop indrukken."}
  ]
}`

// SeedOrg vult een organisatie met willekeurige id's.
func SeedOrg(t *testing.T, d *testdb.DB, slug string) Org {
	return SeedOrgWithIDs(t, d, slug, "", "")
}

// SeedOrgWithIDs vult een organisatie; lege id's worden willekeurig gekozen.
// De opbouw gaat via de eigenaar (zonder RLS): dit is testopbouw, geen domeincode.
func SeedOrgWithIDs(t *testing.T, d *testdb.DB, slug, orgID, clientID string) Org {
	t.Helper()
	ctx := context.Background()
	q := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := d.Admin.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("testopbouw: %v\n%s", err, sql)
		}
		return id
	}
	o := Org{Slug: slug, Users: map[string]string{}}
	o.ID = q(`INSERT INTO organisations (id, name, slug) VALUES (coalesce(nullif($1, '')::uuid, gen_random_uuid()), $2, $3) RETURNING id::text`,
		orgID, "Zorg "+slug, slug)
	for _, role := range []string{"admin", "begeleider", "alleen_lezen"} {
		u := q(`INSERT INTO users (oidc_issuer, oidc_subject, email, display_name) VALUES ('slingbag-dev', $1, $2, $3) RETURNING id::text`,
			slug+"-"+role, slug+"-"+role+"@example.org", "Medewerker "+role)
		q(`INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, $3) RETURNING user_id::text`, o.ID, u, role)
		o.Users[role] = u
	}
	o.Client = q(`INSERT INTO clients (id, org_id, code, display_name, language, volume, led_mode, help_profile, caretaker, help_settings)
		VALUES (coalesce(nullif($1, '')::uuid, gen_random_uuid()), $2, 'C-0001', 'Cliënt A', 'nl', 70, 'discreet', $3, $4, $5) RETURNING id::text`,
		clientID, o.ID,
		`{"aanspreekvorm": "u", "over": "Houdt van \"oude\" liedjes\nen de tuin.", "noodplan": "Bel 112 bij direct gevaar."}`,
		`{"naam": "Team De Linde", "relatie": "zorgteam", "bereikbaar": true, "tijden": [{"van": "08:00", "tot": "17:00", "dagen": [1, 2, 3, 4, 5]}]}`,
		`{"actief": true, "geheugen_bijwerken": true, "gesprekken_bewaren": false, "bewaartermijn_dagen": 7, "spreekpauze_s": 1.6, "stilte_s": 10, "gesprek_max_min": 20}`)
	standaard := q(`INSERT INTO profiles (org_id, client_id, key, name, speech_rate, answer_wait_s, button_explanation, short_steps, created_at)
		VALUES ($1, $2, 'standaard', 'Standaard', 1.0, 60, true, false, now() - interval '1 hour') RETURNING id::text`, o.ID, o.Client)
	q(`INSERT INTO profiles (org_id, client_id, key, name, speech_rate, answer_wait_s, button_explanation, short_steps)
		VALUES ($1, $2, 'rustig', 'Rustig', 0.85, 120, true, true) RETURNING id::text`, o.ID, o.Client)
	q(`UPDATE clients SET active_profile_id = $2 WHERE id = $1 RETURNING id::text`, o.Client, standaard)

	o.Template = q(`INSERT INTO activity_templates (org_id, slug, title, latest_version) VALUES ($1, 'koffie', 'Koffie zetten', 1) RETURNING id::text`, o.ID)
	o.Version = q(`INSERT INTO template_versions (org_id, template_id, version, content) VALUES ($1, $2, 1, $3) RETURNING id::text`,
		o.ID, o.Template, ActivityContent)
	o.Activity = q(`INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key, overrides, created_at)
		VALUES ($1, $2, $3, $4, 'koffie', $5, now() - interval '1 hour') RETURNING id::text`, o.ID, o.Client, o.Template, o.Version, ActivityOverrides)
	q(`INSERT INTO schedules (org_id, client_id, client_activity_id, key, time_of_day, days, active)
		VALUES ($1, $2, $3, 'p-koffie-1', '10:30', '{1,2,3,4,5}', true) RETURNING id::text`, o.ID, o.Client, o.Activity)

	// Een uitgeschakelde activiteit met planning: die mag niet in de payload komen.
	walk := q(`INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key, overrides, enabled)
		VALUES ($1, $2, $3, $4, 'wandelen', '{"naam": "wandelen"}', false) RETURNING id::text`, o.ID, o.Client, o.Template, o.Version)
	q(`INSERT INTO schedules (org_id, client_id, client_activity_id, key, time_of_day, days, active)
		VALUES ($1, $2, $3, 'p-wandelen', '15:00', '{6,7}', true) RETURNING id::text`, o.ID, o.Client, walk)
	return o
}
