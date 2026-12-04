package sync_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
)

func transcriptBody(text string) map[string]any {
	return map[string]any{"started_at": "2026-11-30T14:00:36+01:00", "summary_seq": 3, "turns": []map[string]string{
		{"role": "gebruiker", "text": text},
		{"role": "assistent", "text": "Het is maandag. Er komt vanmiddag bezoek."},
	}}
}

func TestTranscriptsOptIn(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	other := devicestest.SeedOrg(t, env.DB, "eik")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()
	admin, begeleider, lezer := env.Token(t, org, "admin"), env.Token(t, org, "begeleider"), env.Token(t, org, "alleen_lezen")
	path := "/v1/device/conversations/gesprek-001/transcript"
	setFlag := func(on bool) {
		t.Helper()
		if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET transcripten_delen = $2 WHERE id = $1`, org.Client, on); err != nil {
			t.Fatal(err)
		}
	}

	// Standaard uit: de slingbag mag geen transcriptie sturen, en het pakket zegt dat ook.
	env.Do(t, "PUT", path, dev.Token, transcriptBody("Welke dag is het?")).Expect(t, http.StatusForbidden)
	var preview struct {
		Payload struct {
			Hulpknop map[string]any `json:"hulpknop"`
		} `json:"payload"`
	}
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/settings-preview", lezer, nil).Expect(t, http.StatusOK).JSON(t, &preview)
	if v, ok := preview.Payload.Hulpknop["transcripten_delen"]; !ok || v != false {
		t.Fatalf("pakket zonder vlag: %v", preview.Payload.Hulpknop)
	}

	setFlag(true)
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/settings-preview", lezer, nil).Expect(t, http.StatusOK).JSON(t, &preview)
	if preview.Payload.Hulpknop["transcripten_delen"] != true {
		t.Fatalf("pakket met vlag aan: %v", preview.Payload.Hulpknop)
	}
	// Vorm en grenzen.
	env.Do(t, "PUT", path, admin, transcriptBody("x")).Expect(t, http.StatusUnauthorized)
	env.Do(t, "PUT", "/v1/device/conversations/niet%20goed/transcript", dev.Token, transcriptBody("x")).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "PUT", path, dev.Token, map[string]any{"started_at": "gisteren", "turns": []any{}}).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "PUT", path, dev.Token, map[string]any{"started_at": "2026-11-30T14:00:36+01:00",
		"turns": []map[string]string{{"role": "systeem", "text": "x"}}}).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "PUT", path, dev.Token, `{"started_at":"2026-11-30T14:00:36+01:00","turns":[{"role":"gebruiker","text":"x"}],"extra":1}`).
		Expect(t, http.StatusBadRequest)
	env.Do(t, "PUT", path, dev.Token, map[string]any{"started_at": "2026-11-30T14:00:36+01:00",
		"turns": []map[string]string{{"role": "gebruiker", "text": strings.Repeat("a", 2001)}}}).Expect(t, http.StatusUnprocessableEntity)

	var created struct{ ID string }
	env.Do(t, "PUT", path, dev.Token, transcriptBody("Welke dag is het?")).Expect(t, http.StatusCreated).JSON(t, &created)
	// Nog eens (bijvoorbeeld na een time-out): hetzelfde id, niets dubbel.
	var again struct{ ID string }
	env.Do(t, "PUT", path, dev.Token, transcriptBody("Welke dag is het?")).Expect(t, http.StatusOK).JSON(t, &again)
	if created.ID == "" || again.ID != created.ID {
		t.Fatalf("idempotent: %q %q", created.ID, again.ID)
	}

	// Alleen admin en begeleider lezen; elke keer lezen komt in het auditlog.
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/transcripts", lezer, nil).Expect(t, http.StatusForbidden)
	env.Do(t, "GET", "/v1/transcripts/"+created.ID, lezer, nil).Expect(t, http.StatusForbidden)
	var list struct {
		Items []sync.TranscriptSummary
		On    bool `json:"transcripten_delen"`
	}
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/transcripts", begeleider, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 1 || list.Items[0].ID != created.ID || list.Items[0].Turns != 2 || !list.On ||
		list.Items[0].ExpiresAt.Sub(list.Items[0].ReceivedAt).Hours() != 30*24 {
		t.Fatalf("lijst: %+v", list)
	}
	var tr sync.Transcript
	for _, tok := range []string{begeleider, admin} {
		env.Do(t, "GET", "/v1/transcripts/"+created.ID, tok, nil).Expect(t, http.StatusOK).JSON(t, &tr)
	}
	if len(tr.Content) != 2 || tr.Content[0].Text != "Welke dag is het?" || tr.ClientID != org.Client || tr.DeviceID != dev.ID {
		t.Fatalf("transcriptie: %+v", tr)
	}
	audit := func(action string) int {
		t.Helper()
		var n int
		if err := env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE org_id = $1 AND action = $2`, org.ID, action).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if audit("transcript.viewed") != 2 || audit("transcript.listed") != 1 || audit("transcript.received") != 1 {
		t.Fatalf("auditregels: bekeken %d, lijst %d, ontvangen %d", audit("transcript.viewed"), audit("transcript.listed"), audit("transcript.received"))
	}
	// De inhoud staat niet in het auditlog.
	var leaked int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE details::text LIKE '%Welke dag%'`).Scan(&leaked)
	if leaked != 0 {
		t.Fatal("inhoud van de transcriptie staat in het auditlog")
	}

	// Een andere organisatie ziet niets.
	adminB := env.Token(t, other, "admin")
	env.Do(t, "GET", "/v1/transcripts/"+created.ID, adminB, nil).Expect(t, http.StatusNotFound)
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/transcripts", adminB, nil).Expect(t, http.StatusNotFound)

	// Zonder app.transcripts (zoals de trendomgeving of andere code) laat de database niets zien,
	// ook niet aan een admin van de eigen organisatie.
	var visible int
	err := db.WithOrgTx(ctx, env.DB.App, db.Scope{OrgID: org.ID, UserID: org.Users["admin"], Role: "admin"}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts`).Scan(&visible)
	})
	if err != nil || visible != 0 {
		t.Fatalf("zonder app.transcripts zichtbaar: %d %v", visible, err)
	}
	// Ook met app.transcripts niet voor alleen-lezen of het systeem.
	for _, role := range []string{"alleen_lezen", db.RoleSystem} {
		err = db.WithOrgTx(ctx, env.DB.App, db.Scope{OrgID: org.ID, Role: role}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT set_config('app.transcripts', '1', true)`); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts`).Scan(&visible)
		})
		if err != nil || visible != 0 {
			t.Fatalf("rol %s ziet transcripties: %d %v", role, visible, err)
		}
	}

	// De vlag telt bij ontvangst: weer uit, dan 403 voor een nieuw gesprek.
	setFlag(false)
	env.Do(t, "PUT", "/v1/device/conversations/gesprek-002/transcript", dev.Token, transcriptBody("Hoe laat is het?")).Expect(t, http.StatusForbidden)

	// Bewaartermijn: ouder dan de termijn is niet meer te lezen en de planner verwijdert het.
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE organisations SET transcript_bewaartermijn_dagen = 7 WHERE id = $1`, org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE conversation_transcripts SET received_at = now() - interval '8 days' WHERE id = $1`, created.ID); err != nil {
		t.Fatal(err)
	}
	env.Do(t, "GET", "/v1/transcripts/"+created.ID, admin, nil).Expect(t, http.StatusNotFound)
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/transcripts", admin, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 0 {
		t.Fatalf("verlopen transcriptie in de lijst: %+v", list.Items)
	}
	n, err := sync.PurgeTranscripts(ctx, env.DB.App)
	if err != nil || n != 1 {
		t.Fatalf("opruimen: %d %v", n, err)
	}
	var left int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts`).Scan(&left)
	if left != 0 {
		t.Fatalf("na opruimen nog %d transcripties", left)
	}
	// De bewaartermijn is begrensd op 1 tot 90 dagen.
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE organisations SET transcript_bewaartermijn_dagen = 91 WHERE id = $1`, org.ID); err == nil {
		t.Fatal("bewaartermijn van 91 dagen geaccepteerd")
	}

	// Een gearchiveerde cliënt krijgt geen transcripties meer, ook niet als de vlag nog aan staat.
	setFlag(true)
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET archived_at = now() WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	env.Do(t, "PUT", "/v1/device/conversations/gesprek-004/transcript", dev.Token, transcriptBody("x")).Expect(t, http.StatusForbidden)
	var archivedStored int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts WHERE conversation_id = 'gesprek-004'`).Scan(&archivedStored)
	if archivedStored != 0 {
		t.Fatal("transcriptie van een gearchiveerde cliënt bewaard")
	}
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET archived_at = NULL WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}

	// Een ontkoppeld apparaat kan niets meer sturen.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", admin, nil).Expect(t, http.StatusOK)
	env.Do(t, "PUT", "/v1/device/conversations/gesprek-003/transcript", dev.Token, transcriptBody("x")).Expect(t, http.StatusForbidden)
}

// Race: een admin zet transcripten_delen uit terwijl de slingbag net een transcriptie stuurt.
// Eerder las de upload de vlag zonder de cliëntrij te vergrendelen. Was het uitzetten (vlag uit en
// bestaande transcripties verwijderd) al bezig maar nog niet bevestigd, dan las de upload nog "aan",
// schreef zijn transcriptie en bleef die na het uitzetten gewoon staan. Nu wacht de upload op het
// uitzetten en ziet hij daarna de vlag uit.
func TestTranscriptUploadWaitsForFlagOff(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET transcripten_delen = true WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	// Het uitzetten zoals setTranscripts het doet, maar nog niet bevestigd.
	tx, err := env.DB.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE clients SET transcripten_delen = false WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM conversation_transcripts WHERE client_id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		done <- env.Do(t, "PUT", "/v1/device/conversations/race-001/transcript", dev.Token, transcriptBody("Welke dag is het?")).Status
	}()
	select {
	case status := <-done:
		t.Fatalf("de upload wachtte niet op het uitzetten (status %d)", status)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := <-done; status != http.StatusForbidden {
		t.Fatalf("upload na uitzetten: status %d, verwacht 403", status)
	}
	var n int
	if err := env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM conversation_transcripts WHERE client_id = $1`, org.Client).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d transcriptie(s) bleven staan na het uitzetten", n)
	}
}
