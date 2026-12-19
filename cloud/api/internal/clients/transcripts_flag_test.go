package clients_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/orgtest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// transcripten_delen staat standaard uit en alleen een admin kan het wijzigen, met een auditregel.
func TestTranscriptFlagAdminOnly(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("carla@example.org", "de-linde", "alleen_lezen")
	c := e.Do("POST", "/v1/clients", coach, map[string]any{"code": "C-0042", "display_name": "Jan"}).Expect(t, 201).Map(t)
	id := c["id"].(string)
	if c["transcripten_delen"] != false {
		t.Fatalf("nieuwe cliënt: transcripten_delen = %v", c["transcripten_delen"])
	}

	e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"transcripten_delen": true}).Expect(t, 403)
	e.Do("PATCH", "/v1/clients/"+id, reader, map[string]any{"transcripten_delen": true}).Expect(t, 403)
	// Een begeleider mag de rest van de cliënt gewoon wijzigen.
	e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"volume": 50}).Expect(t, 200)

	before := changeCount(id)
	got := e.Do("PATCH", "/v1/clients/"+id, admin, map[string]any{"transcripten_delen": true}).Expect(t, 200).Map(t)
	if got["transcripten_delen"] != true {
		t.Fatalf("na aanzetten: %v", got)
	}
	if changeCount(id) != before+1 {
		t.Fatal("wijziging niet doorgegeven aan sync (nieuw instellingenpakket)")
	}
	// Nog eens aan: geen nieuwe auditregel. Uit: wel.
	e.Do("PATCH", "/v1/clients/"+id, admin, map[string]any{"transcripten_delen": true}).Expect(t, 200)
	e.Do("PATCH", "/v1/clients/"+id, admin, map[string]any{"transcripten_delen": false}).Expect(t, 200)
	var on, off int
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT
			count(*) FILTER (WHERE action = 'client.transcripten_delen_aan'),
			count(*) FILTER (WHERE action = 'client.transcripten_delen_uit')
		FROM audit_log WHERE entity_id = $1 AND actor_user_id = $2`, id, admin.Identity.UserID).Scan(&on, &off); err != nil {
		t.Fatal(err)
	}
	if on != 1 || off != 1 {
		t.Fatalf("auditregels: aan %d, uit %d", on, off)
	}
}

// De bewaartermijn voor transcripties: standaard 30 dagen, 1 tot 90, alleen door een admin.
func TestTranscriptRetentionSetting(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	if o := e.Do("GET", "/v1/org", coach, nil).Expect(t, 200).Map(t); o["transcript_bewaartermijn_dagen"] != float64(30) {
		t.Fatalf("standaard: %v", o)
	}
	e.Do("PATCH", "/v1/org", coach, map[string]any{"transcript_bewaartermijn_dagen": 14}).Expect(t, 403)
	for _, bad := range []int{0, 91, -5} {
		e.Do("PATCH", "/v1/org", admin, map[string]any{"transcript_bewaartermijn_dagen": bad}).Expect(t, 422)
	}
	if o := e.Do("PATCH", "/v1/org", admin, map[string]any{"transcript_bewaartermijn_dagen": 14}).Expect(t, 200).Map(t); o["transcript_bewaartermijn_dagen"] != float64(14) {
		t.Fatalf("na wijzigen: %v", o)
	}
	var details string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT details::text FROM audit_log WHERE action = 'org.updated' ORDER BY id DESC LIMIT 1`).
		Scan(&details); err != nil || details != `{"transcript_bewaartermijn_dagen": [30, 14]}` {
		t.Fatalf("auditregel: %s %v", details, err)
	}
}

// Zet een admin transcripten_delen uit, dan verdwijnen ook de transcripties die al in de cloud
// staan (alleen van die cliënt), met een auditregel met het aantal. Eerder bleven ze staan tot de
// bewaartermijn voorbij was.
func TestTranscriptFlagOffDeletesExisting(t *testing.T) {
	e := orgtest.New(t)
	ctx := context.Background()
	admin := e.Login("anna@example.org", "de-linde", "admin")
	orgID := admin.Identity.OrgID
	mk := func(code string) string {
		c := e.Do("POST", "/v1/clients", admin, map[string]any{"code": code, "display_name": "Cliënt " + code}).Expect(t, 201).Map(t)
		id := c["id"].(string)
		e.Do("PATCH", "/v1/clients/"+id, admin, map[string]any{"transcripten_delen": true}).Expect(t, 200)
		return id
	}
	jan, piet := mk("C-0001"), mk("C-0002")
	insert := func(client, device, conversation string) {
		t.Helper()
		if _, err := e.DB.Admin.Exec(ctx, `INSERT INTO devices (id, org_id, client_id, public_key, key_fingerprint)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`, device, orgID, client, []byte(device[:32]), strings.Repeat(device[:1], 16)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.DB.Admin.Exec(ctx, `INSERT INTO conversation_transcripts (org_id, device_id, client_id, conversation_id, started_at, turns)
			VALUES ($1, $2, $3, $4, now(), '[{"role":"gebruiker","text":"Welke dag is het?"}]')`, orgID, device, client, conversation); err != nil {
			t.Fatal(err)
		}
	}
	insert(jan, "11111111-1111-4111-8111-111111111111", "g1")
	insert(jan, "11111111-1111-4111-8111-111111111111", "g2")
	insert(piet, "22222222-2222-4222-8222-222222222222", "g1")
	count := func(client string) int {
		var n int
		if err := e.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts WHERE client_id = $1`, client).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Een begeleider kan de vlag niet uitzetten en dus ook niets verwijderen.
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	e.Do("PATCH", "/v1/clients/"+jan, coach, map[string]any{"transcripten_delen": false}).Expect(t, 403)
	if count(jan) != 2 {
		t.Fatal("transcripties verdwenen zonder admin")
	}
	e.Do("PATCH", "/v1/clients/"+jan, admin, map[string]any{"transcripten_delen": false}).Expect(t, 200)
	if count(jan) != 0 || count(piet) != 1 {
		t.Fatalf("na uitzetten: jan %d, piet %d", count(jan), count(piet))
	}
	var details string
	if err := e.DB.Admin.QueryRow(ctx, `SELECT details::text FROM audit_log WHERE action = 'client.transcripten_verwijderd'
		AND entity_id = $1 AND actor_user_id = $2`, jan, admin.Identity.UserID).Scan(&details); err != nil || details != `{"verwijderd": 2}` {
		t.Fatalf("auditregel: %s %v", details, err)
	}
	// De app-rol zelf kan nog steeds niet rechtstreeks verwijderen, en de functie alleen als admin.
	var n int
	err := db.WithOrgTx(ctx, e.DB.App, db.Scope{OrgID: orgID, UserID: coach.Identity.UserID, Role: "begeleider"}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT slingbag_delete_client_transcripts($1)`, piet).Scan(&n)
	})
	if err == nil || count(piet) != 1 {
		t.Fatalf("begeleider kon transcripties verwijderen: %v", err)
	}
}
