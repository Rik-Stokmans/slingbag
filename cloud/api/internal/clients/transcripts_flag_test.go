package clients_test

import (
	"context"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/orgtest"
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
