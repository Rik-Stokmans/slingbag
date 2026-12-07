package db_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

// orgFixture bevat de id's van één volledig gevulde organisatie.
type orgFixture struct {
	Org, User, Client, Template, Version, Activity, Device string
}

func newUUID(t *testing.T, tx pgx.Tx) string {
	t.Helper()
	var id string
	if err := tx.QueryRow(context.Background(), `SELECT gen_random_uuid()::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// seedOrg vult via de app-rol (dus onder RLS) een rij in elke tabel van het schema.
func seedOrg(t *testing.T, d *testdb.DB, slug string) orgFixture {
	t.Helper()
	ctx := context.Background()
	var f orgFixture
	// Een nieuwe organisatie: kies het id vooraf en zet het als scope; RLS laat de INSERT dan toe.
	if err := d.App.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&f.Org); err != nil {
		t.Fatal(err)
	}
	pub := make([]byte, 32)
	_, _ = rand.Read(pub)
	codeHash := sha256.Sum256([]byte(slug + "CODE"))

	err := db.WithOrgTx(ctx, d.App, db.Scope{OrgID: f.Org, Role: "admin"}, func(tx pgx.Tx) error {
		f.User = newUUID(t, tx)
		steps := []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO organisations (id, name, slug) VALUES ($1, $2, $3)`, []any{f.Org, "Zorg " + slug, slug}},
			{`INSERT INTO users (id, oidc_issuer, oidc_subject, email, display_name) VALUES ($1, 'https://dev', $2, $3, 'Medewerker')`,
				[]any{f.User, "sub-" + slug, slug + "@example.org"}},
			{`INSERT INTO locations (org_id, name) VALUES ($1, 'Locatie 1')`, []any{f.Org}},
			{`INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, 'admin')`, []any{f.Org, f.User}},
		}
		for _, s := range steps {
			if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
				return err
			}
		}
		if err := tx.QueryRow(ctx, `INSERT INTO clients (org_id, code, display_name) VALUES ($1, 'C-0001', 'Cliënt A')
			RETURNING id`, f.Org).Scan(&f.Client); err != nil {
			return err
		}
		var profile string
		if err := tx.QueryRow(ctx, `INSERT INTO profiles (org_id, client_id, key, name) VALUES ($1, $2, 'standaard', 'Standaard')
			RETURNING id`, f.Org, f.Client).Scan(&profile); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE clients SET active_profile_id = $1 WHERE id = $2`, profile, f.Client); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO activity_templates (org_id, slug, title, latest_version, created_by)
			VALUES ($1, 'koffie', 'Koffiezetten', 2, $2) RETURNING id`, f.Org, f.User).Scan(&f.Template); err != nil {
			return err
		}
		content := `{"naam":"koffiezetten","uitnodiging":{"tekst":"Koffietijd?","opname":null},"stappen":[{"tekst":"Pak een kopje.","opname":null,"kort":"Kopje."}]}`
		if err := tx.QueryRow(ctx, `INSERT INTO template_versions (org_id, template_id, version, content)
			VALUES ($1, $2, 1, $3) RETURNING id`, f.Org, f.Template, content).Scan(&f.Version); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO template_versions (org_id, template_id, version, content)
			VALUES ($1, $2, 2, $3)`, f.Org, f.Template, content); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key)
			VALUES ($1, $2, $3, $4, 'koffie') RETURNING id`, f.Org, f.Client, f.Template, f.Version).Scan(&f.Activity); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO devices (org_id, client_id, public_key, key_fingerprint)
			VALUES ($1, $2, $3, '0123456789abcdef') RETURNING id`, f.Org, f.Client, pub).Scan(&f.Device); err != nil {
			return err
		}
		more := []struct {
			sql  string
			args []any
		}{
			{`INSERT INTO schedules (org_id, client_id, client_activity_id, key, time_of_day, days)
				VALUES ($1, $2, $3, 'p1', '10:30', '{1,2,3,4,5}')`, []any{f.Org, f.Client, f.Activity}},
			{`INSERT INTO pairing_codes (org_id, client_id, code_hash, expires_at)
				VALUES ($1, $2, $3, now() + interval '15 minutes')`, []any{f.Org, f.Client, codeHash[:]}},
			{`INSERT INTO settings_packages (org_id, device_id, version, issued_at, payload, package, key_id, signature)
				VALUES ($1, $2, 1, now(), '{"volume":70}', '{}', 'k1', 'sig')`, []any{f.Org, f.Device}},
			{`INSERT INTO device_events (org_id, device_id, client_id, seq, ts, type) VALUES ($1, $2, $3, 1, now(), 'uitnodiging')`,
				[]any{f.Org, f.Device, f.Client}},
			{`INSERT INTO conversation_summaries (org_id, device_id, client_id, seq, started_at, duration_s, category, outcome, turns)
				VALUES ($1, $2, $3, 2, now(), 60, 'orientatie', 'opgelost', 4)`, []any{f.Org, f.Device, f.Client}},
			{`INSERT INTO device_commands (id, org_id, device_id, command, issued_at, expires_at)
				VALUES (gen_random_uuid(), $1, $2, 'stop', now(), now() + interval '1 minute')`, []any{f.Org, f.Device}},
			{`INSERT INTO trend_digests (org_id, client_id, period_start, period_end) VALUES ($1, $2, '2026-11-23', '2026-11-29')`,
				[]any{f.Org, f.Client}},
			{`INSERT INTO trend_questions (org_id, user_id, question) VALUES ($1, $2, 'Hoe vaak werd de hulpknop gebruikt?')`,
				[]any{f.Org, f.User}},
			{`INSERT INTO org_ai_settings (org_id) VALUES ($1)`, []any{f.Org}},
			{`INSERT INTO ai_usage (org_id, device_id, purpose, model, cost_usd) VALUES ($1, $2, 'gesprek', 'anthropic/claude-sonnet-5.5', 0.0021)`,
				[]any{f.Org, f.Device}},
			{`INSERT INTO audit_log (org_id, actor_user_id, action, entity_type) VALUES ($1, $2, 'client.created', 'client')`,
				[]any{f.Org, f.User}},
			{`INSERT INTO help_requests (org_id, device_id, client_id, seq, requested_at, category, reason)
				VALUES ($1, $2, $3, 3, now(), 'praktisch', 'Zoekt waar de borden staan.')`, []any{f.Org, f.Device, f.Client}},
			{`INSERT INTO pattern_settings (org_id) VALUES ($1)`, []any{f.Org}},
			{`WITH p AS (INSERT INTO client_patterns (org_id, client_id, category, keywords, keyword_labels, occurrences,
					first_seen_at, last_seen_at, window_days, min_count)
				VALUES ($1, $2, 'praktisch', '{bord}', '{borden}', 3, now(), now(), 14, 3) RETURNING id)
				INSERT INTO pattern_suggestions (org_id, pattern_id, client_id, position, kind, text, source)
				SELECT $1, p.id, $2, 1, 'label_foto', 'Zet een label met een foto van borden op de kast.', 'regel' FROM p`,
				[]any{f.Org, f.Client}},
		}
		for _, s := range more {
			if _, err := tx.Exec(ctx, s.sql, s.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("organisatie %s vullen: %v", slug, err)
	}
	return f
}

var orgTables = []string{
	"organisations", "locations", "memberships", "clients", "profiles", "activity_templates", "template_versions",
	"client_activities", "schedules", "devices", "pairing_codes", "settings_packages", "device_events",
	"conversation_summaries", "device_commands", "trend_digests", "trend_questions", "org_ai_settings", "ai_usage",
	"audit_log", "client_activity_status", "users",
	"help_requests", "pattern_settings", "client_patterns", "pattern_suggestions",
}

func count(t *testing.T, tx pgx.Tx, table string) int {
	t.Helper()
	var n int
	if err := tx.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("tellen %s: %v", table, err)
	}
	return n
}

func TestRLSIsolatesOrganisations(t *testing.T) {
	d := testdb.New(t)
	ctx := context.Background()
	a := seedOrg(t, d, "zorg-a")
	b := seedOrg(t, d, "zorg-b")

	// De eigenaar ziet alles (twee van elk); de app-rol per organisatie alleen de eigen rijen.
	var total int
	if err := d.Admin.QueryRow(ctx, `SELECT count(*) FROM clients`).Scan(&total); err != nil || total != 2 {
		t.Fatalf("eigenaar ziet %d cliënten (%v)", total, err)
	}
	for _, f := range []orgFixture{a, b} {
		err := db.WithOrgTx(ctx, d.App, db.Scope{OrgID: f.Org, UserID: f.User, Role: "admin"}, func(tx pgx.Tx) error {
			for _, table := range orgTables {
				want := 1
				if table == "template_versions" {
					want = 2
				}
				if got := count(t, tx, table); got != want {
					t.Errorf("org %s ziet %d rijen in %s, verwacht %d", f.Org, got, table, want)
				}
			}
			var org string
			if err := tx.QueryRow(ctx, `SELECT org_id::text FROM clients`).Scan(&org); err != nil || org != f.Org {
				t.Errorf("cliënt van verkeerde organisatie: %s (%v)", org, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	// Zonder scope ziet de app-rol niets.
	var n int
	if err := d.App.QueryRow(ctx, `SELECT count(*) FROM clients`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("zonder scope: %d cliënten (%v)", n, err)
	}
	if err := db.WithOrgTx(ctx, d.App, db.Scope{}, func(pgx.Tx) error { return nil }); !errors.Is(err, db.ErrNoOrg) {
		t.Fatalf("lege scope moet worden geweigerd: %v", err)
	}

	scopeA := db.Scope{OrgID: a.Org, UserID: a.User, Role: "admin"}

	// Schrijven in een andere organisatie wordt geweigerd door RLS.
	err := db.WithOrgTx(ctx, d.App, scopeA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO clients (org_id, code, display_name) VALUES ($1, 'C-9', 'Indringer')`, b.Org)
		return err
	})
	if !db.IsRLSViolation(err) {
		t.Fatalf("insert in andere organisatie: %v", err)
	}

	// Bijwerken en verwijderen van rijen van B vanuit A raakt niets.
	err = db.WithOrgTx(ctx, d.App, scopeA, func(tx pgx.Tx) error {
		for _, q := range []string{
			`UPDATE clients SET display_name = 'gehackt' WHERE id = $1`,
			`DELETE FROM devices WHERE id = $1`,
		} {
			id := b.Client
			if q[0] == 'D' {
				id = b.Device
			}
			tag, err := tx.Exec(ctx, q, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 0 {
				t.Errorf("%q raakte %d rijen van een andere organisatie", q, tag.RowsAffected())
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Een eigen rij verplaatsen naar een andere organisatie mag ook niet.
	err = db.WithOrgTx(ctx, d.App, scopeA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE clients SET org_id = $1 WHERE id = $2`, b.Org, a.Client)
		return err
	})
	if !db.IsRLSViolation(err) {
		t.Errorf("org_id wijzigen naar andere organisatie: %v", err)
	}
	var name string
	if err := d.Admin.QueryRow(ctx, `SELECT display_name FROM clients WHERE id = $1`, b.Client).Scan(&name); err != nil || name != "Cliënt A" {
		t.Fatalf("cliënt van B is aangepast: %q %v", name, err)
	}

	// Verwijzen naar een sjabloon van B vanuit A mislukt (samengestelde foreign keys met org_id).
	err = db.WithOrgTx(ctx, d.App, scopeA, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key)
			VALUES ($1, $2, $3, $4, 'leen')`, a.Org, a.Client, b.Template, b.Version)
		return err
	})
	if !db.IsForeignKeyViolation(err) {
		t.Fatalf("verwijzing naar andere organisatie: %v", err)
	}
}

func TestSchemaRules(t *testing.T) {
	d := testdb.New(t)
	ctx := context.Background()
	a := seedOrg(t, d, "zorg-regels")
	scope := db.Scope{OrgID: a.Org, UserID: a.User, Role: "admin"}

	pgCode := func(err error) string {
		var pg *pgconn.PgError
		if errors.As(err, &pg) {
			return pg.Code
		}
		return ""
	}

	// Sjabloonversies zijn onveranderlijk, ook voor de eigenaar.
	_, err := d.Admin.Exec(ctx, `UPDATE template_versions SET change_note = 'x'`)
	if pgCode(err) != "42501" {
		t.Errorf("sjabloonversie wijzigen: %v", err)
	}
	// De app-rol mag het auditlog niet wijzigen (geen recht) en de eigenaar ook niet (trigger).
	err = db.WithOrgTx(ctx, d.App, scope, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE audit_log SET action = 'x.y.z'`)
		return err
	})
	if pgCode(err) != "42501" {
		t.Errorf("auditlog wijzigen als app: %v", err)
	}
	if _, err := d.Admin.Exec(ctx, `DELETE FROM audit_log`); pgCode(err) != "42501" {
		t.Errorf("auditlog leegmaken als eigenaar: %v", err)
	}

	// Gebeurtenissen zijn idempotent op (device_id, seq).
	err = db.WithDeviceTx(ctx, d.App, a.Org, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO device_events (org_id, device_id, seq, ts, type) VALUES ($1, $2, 1, now(), 'stap')`, a.Org, a.Device)
		return err
	})
	if !db.IsUniqueViolation(err) {
		t.Errorf("dubbele seq: %v", err)
	}
	err = db.WithDeviceTx(ctx, d.App, a.Org, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO device_events (org_id, device_id, seq, ts, type)
			VALUES ($1, $2, 1, now(), 'stap'), ($1, $2, 3, now(), 'stap')
			ON CONFLICT (device_id, seq) DO NOTHING`, a.Org, a.Device)
		if err == nil && tag.RowsAffected() != 1 {
			t.Errorf("ON CONFLICT voegde %d rijen toe, verwacht 1", tag.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	// Gesprekssamenvattingen: alleen vaste categorieën en een korte tekst.
	err = db.WithDeviceTx(ctx, d.App, a.Org, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO conversation_summaries (org_id, device_id, seq, started_at, duration_s, category, outcome, turns)
			VALUES ($1, $2, 9, now(), 10, 'transcript', 'opgelost', 1)`, a.Org, a.Device)
		return err
	})
	if !db.IsCheckViolation(err) {
		t.Errorf("onbekende categorie: %v", err)
	}

	// "Update beschikbaar": vastgepind op versie 1, sjabloon staat op 2.
	err = db.WithOrgTx(ctx, d.App, scope, func(tx pgx.Tx) error {
		var available bool
		if err := tx.QueryRow(ctx, `SELECT update_available FROM client_activity_status WHERE client_activity_id = $1`, a.Activity).Scan(&available); err != nil {
			return err
		}
		if !available {
			t.Error("update_available zou waar moeten zijn")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Opzoeken vóór de organisatie bekend is: alleen via SECURITY DEFINER-functies.
	var org string
	var revoked bool
	if err := d.App.QueryRow(ctx, `SELECT org_id::text, revoked FROM slingbag_device_lookup($1)`, a.Device).Scan(&org, &revoked); err != nil || org != a.Org || revoked {
		t.Errorf("apparaat opzoeken: %s %v %v", org, revoked, err)
	}
	codeHash := sha256.Sum256([]byte("zorg-regelsCODE"))
	if err := d.App.QueryRow(ctx, `SELECT org_id::text FROM slingbag_pairing_lookup($1)`, codeHash[:]).Scan(&org); err != nil || org != a.Org {
		t.Errorf("koppelcode opzoeken: %v", err)
	}
	if err := d.App.QueryRow(ctx, `SELECT org_id::text FROM slingbag_find_memberships('https://dev', 'sub-zorg-regels')`).Scan(&org); err != nil || org != a.Org {
		t.Errorf("lidmaatschap opzoeken: %v", err)
	}
	if err := d.App.QueryRow(ctx, `SELECT slingbag_org_id_by_slug('zorg-regels')::text`).Scan(&org); err != nil || org != a.Org {
		t.Errorf("organisatie op slug: %v", err)
	}

	// Een hele organisatie wissen werkt (cascade), ondanks de onveranderlijke tabellen.
	if _, err := d.Admin.Exec(ctx, `DELETE FROM organisations WHERE id = $1`, a.Org); err != nil {
		t.Errorf("organisatie wissen: %v", err)
	}
}

// TestEveryOrgTableHasRLS bewaakt ook toekomstige migraties: elke tabel met org_id heeft RLS
// en een beleid, en de app-rol omzeilt RLS niet.
func TestEveryOrgTableHasRLS(t *testing.T) {
	d := testdb.New(t)
	ctx := context.Background()
	rows, err := d.Admin.Query(ctx, `
		SELECT c.relname, c.relrowsecurity,
		       (SELECT count(*) FROM pg_policy p WHERE p.polrelid = c.oid)
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
		WHERE c.relkind = 'r'
		  AND (EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'org_id' AND NOT a.attisdropped)
		       OR c.relname IN ('organisations', 'users'))`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	seen := 0
	for rows.Next() {
		var name string
		var rls bool
		var policies int
		if err := rows.Scan(&name, &rls, &policies); err != nil {
			t.Fatal(err)
		}
		seen++
		if !rls || policies == 0 {
			t.Errorf("tabel %s: RLS=%v, beleidsregels=%d", name, rls, policies)
		}
	}
	if seen < 20 {
		t.Fatalf("slechts %d tabellen gevonden", seen)
	}
	var super, bypass bool
	if err := d.App.QueryRow(ctx, `SELECT rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`).Scan(&super, &bypass); err != nil {
		t.Fatal(err)
	}
	if super || bypass {
		t.Fatalf("app-rol mag RLS niet omzeilen (super=%v, bypassrls=%v)", super, bypass)
	}
}
