package sync_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

type vectorFile struct {
	Settings struct {
		Message           json.RawMessage `json:"message"`
		UnsignedCanonical string          `json:"unsigned_canonical"`
		Signature         string          `json:"signature"`
	} `json:"settings_package"`
	EventBatch struct {
		Message json.RawMessage `json:"message"`
	} `json:"event_batch"`
}

func loadVectors(t *testing.T) vectorFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "protocol-testvectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// insertVectorDevice zet het apparaat van de testvectoren rechtstreeks in de database.
func insertVectorDevice(t *testing.T, env *devicestest.Env, org devicestest.Org, settingsVersion int64) {
	t.Helper()
	pub := ed25519.NewKeyFromSeed(signing.TestDeviceSeed).Public().(ed25519.PublicKey)
	if _, err := env.DB.Admin.Exec(context.Background(), `INSERT INTO devices (id, org_id, client_id, public_key, key_fingerprint, settings_version)
		VALUES ($1, $2, $3, $4, $5, $6)`, signing.TestDeviceID, org.ID, org.Client, []byte(pub), signing.KeyFingerprint(pub), settingsVersion); err != nil {
		t.Fatal(err)
	}
}

// Het pakket dat de cloud uit de gegevens van de cliënt bouwt, is byte voor byte de testvector
// settings_package: zelfde payload, zelfde handtekening.
func TestSettingsPackageMatchesVector(t *testing.T) {
	vec := loadVectors(t)
	issued := time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC)
	clock := issued
	env := devicestest.New(t, devicestest.WithNow(func() time.Time { return clock }))
	org := devicestest.SeedOrgWithIDs(t, env.DB, "linde", signing.TestOrgID, signing.TestClientID)
	insertVectorDevice(t, env, org, 41)

	svc := sync.For(env.Deps)
	scope := db.Scope{OrgID: org.ID, Role: db.RoleSystem}
	ctx := context.Background()
	pkg, created, err := svc.Refresh(ctx, scope, signing.TestDeviceID, nil)
	if err != nil || !created {
		t.Fatalf("pakket maken: %v (nieuw=%v)", err, created)
	}
	want, err := signing.Canonicalize(vec.Settings.Message)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(pkg.Package, want) {
		t.Fatalf("pakket wijkt af van de testvector\nkreeg:    %s\nverwacht: %s", pkg.Package, want)
	}
	unsigned, _ := signing.UnsignedCanonical(pkg.Package)
	if string(unsigned) != vec.Settings.UnsignedCanonical {
		t.Fatal("ondertekende bytes wijken af")
	}
	p, err := signing.VerifySettings(env.Deps.Keys, pkg.Package, signing.TestDeviceID, 41)
	if err != nil || p.Signature != vec.Settings.Signature || p.Version != 42 {
		t.Fatalf("controle zoals de Pi: %v %+v", err, p)
	}

	// Niets veranderd: geen nieuwe versie, hetzelfde pakket.
	clock = clock.Add(time.Hour)
	again, created, err := svc.Refresh(ctx, scope, signing.TestDeviceID, nil)
	if err != nil || created || again.Version != 42 || !bytes.Equal(again.Package, want) {
		t.Fatalf("zonder wijziging hoort er geen nieuwe versie te komen: %v %v %d", err, created, again.Version)
	}

	// Wel veranderd: versie 43 met de nieuwe waarde.
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET volume = 55 WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	next, created, err := svc.Refresh(ctx, scope, signing.TestDeviceID, nil)
	if err != nil || !created || next.Version != 43 {
		t.Fatalf("na wijziging: %v %v %d", err, created, next.Version)
	}
	p, err = signing.VerifySettings(env.Deps.Keys, next.Package, signing.TestDeviceID, 42)
	if err != nil || !strings.Contains(string(p.Payload), `"volume":55`) || p.IssuedAt != "2026-11-30T10:15:00Z" {
		t.Fatalf("nieuw pakket: %v %s", err, p.Payload)
	}
	var version int64
	_ = env.DB.Admin.QueryRow(ctx, `SELECT settings_version FROM devices WHERE id = $1`, signing.TestDeviceID).Scan(&version)
	if version != 43 {
		t.Fatalf("devices.settings_version = %d", version)
	}
}

func TestDeviceFetchAndAck(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()

	r := env.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusOK)
	if r.Header.Get("ETag") != `"v1"` {
		t.Fatalf("ETag %q", r.Header.Get("ETag"))
	}
	p, err := signing.VerifySettings(env.Deps.Keys, r.Body, dev.ID, 0)
	if err != nil || p.Version != 1 {
		t.Fatalf("pakket: %v %+v", err, p)
	}
	// Precies de bewaarde bytes, ook bij een herhaald verzoek.
	again := env.Do(t, "GET", "/v1/device/settings?known_version=0", dev.Token, nil).Expect(t, http.StatusOK)
	if !bytes.Equal(again.Body, r.Body) {
		t.Fatal("herhaald verzoek gaf andere bytes")
	}
	env.Do(t, "GET", "/v1/device/settings?known_version=1", dev.Token, nil).Expect(t, http.StatusNoContent)
	env.Do(t, "GET", "/v1/device/settings", dev.Token, nil, "If-None-Match", `"v1"`).Expect(t, http.StatusNotModified)
	env.Do(t, "GET", "/v1/device/settings?known_version=-1", dev.Token, nil).Expect(t, http.StatusUnprocessableEntity)

	// Medewerker wijzigt iets: bij de volgende keer ophalen komt versie 2.
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET led_mode = 'uit' WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	r = env.Do(t, "GET", "/v1/device/settings?known_version=1", dev.Token, nil).Expect(t, http.StatusOK)
	if p, err = signing.VerifySettings(env.Deps.Keys, r.Body, dev.ID, 1); err != nil || p.Version != 2 {
		t.Fatalf("versie 2: %v", err)
	}
	var count int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM settings_packages WHERE device_id = $1`, dev.ID).Scan(&count)
	if count != 2 {
		t.Fatalf("%d pakketten, verwacht 2", count)
	}

	// Bevestigen: alleen als door het apparaat ondertekend rapport settings_result.
	ack := func(body map[string]any) []byte { return dev.Report(t, signing.ReportSettingsResult, body) }
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, map[string]any{"version": 2, "result": "toegepast"}).Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, dev.Report(t, signing.ReportStatus, map[string]any{"version": 2, "result": "toegepast"})).
		Expect(t, http.StatusBadRequest)
	otherKey := dev
	otherKey.Key = devicestest.NewDeviceKey(t)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, otherKey.Report(t, signing.ReportSettingsResult, map[string]any{"version": 2, "result": "toegepast"})).
		Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, ack(map[string]any{"version": 2, "result": "toegepast"})).Expect(t, http.StatusNoContent)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, ack(map[string]any{"version": 99, "result": "toegepast"})).Expect(t, http.StatusNotFound)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, ack(map[string]any{"version": 1, "result": "misschien"})).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "POST", "/v1/device/settings/ack", dev.Token, ack(map[string]any{"version": 1, "result": "geweigerd",
		"errors": []string{"Volume moet een geheel getal zijn."}})).Expect(t, http.StatusNoContent)
	var applied int64
	_ = env.DB.Admin.QueryRow(ctx, `SELECT applied_version FROM devices WHERE id = $1`, dev.ID).Scan(&applied)
	if applied != 2 {
		t.Fatalf("applied_version = %d", applied)
	}
	var list struct{ Items []sync.Summary }
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/settings", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 2 || list.Items[0].Version != 2 || list.Items[0].AcknowledgedAt == nil ||
		list.Items[1].RejectedReason == nil || *list.Items[1].RejectedReason != "Volume moet een geheel getal zijn." {
		t.Fatalf("lijst met pakketten: %+v", list.Items)
	}

	// Relay: de telefoon haalt het nieuwste pakket op en geeft de bevestiging door.
	latest := env.Do(t, "GET", "/v1/devices/"+dev.ID+"/settings/latest", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusOK)
	if !bytes.Equal(latest.Body, r.Body) {
		t.Fatal("settings/latest geeft niet het pakket van het apparaat")
	}
	relayAck := "/v1/relay/devices/" + dev.ID + "/settings-ack"
	env.Do(t, "POST", relayAck, env.Token(t, org, "begeleider"), map[string]any{"version": 2, "result": "toegepast"}).Expect(t, http.StatusBadRequest)
	tampered := bytes.Replace(ack(map[string]any{"version": 2, "result": "geweigerd"}), []byte(`"geweigerd"`), []byte(`"toegepast"`), 1)
	env.Do(t, "POST", relayAck, env.Token(t, org, "begeleider"), tampered).Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", relayAck, env.Token(t, org, "alleen_lezen"), ack(map[string]any{"version": 2, "result": "toegepast"})).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", relayAck, env.Token(t, org, "begeleider"), ack(map[string]any{"version": 2, "result": "toegepast"})).Expect(t, http.StatusNoContent)
	// Ook in een envelop, zoals de telefoon de bluetooth-notify doorstuurt.
	env.Do(t, "POST", relayAck, env.Token(t, org, "begeleider"), map[string]any{"t": "settings_result",
		"report": json.RawMessage(ack(map[string]any{"version": 2, "result": "toegepast"}))}).Expect(t, http.StatusNoContent)

	// Publiceren zonder wijziging: 200 met de bestaande versie; met wijziging 201.
	var sum sync.Summary
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/settings", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusOK).JSON(t, &sum)
	if sum.Version != 2 {
		t.Fatalf("publiceren zonder wijziging: %+v", sum)
	}
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/settings", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusForbidden)
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE profiles SET answer_wait_s = 90 WHERE client_id = $1 AND key = 'rustig'`, org.Client); err != nil {
		t.Fatal(err)
	}
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/settings", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusCreated).JSON(t, &sum)
	if sum.Version != 3 || sum.CreatedBy == nil || *sum.CreatedBy != org.Users["begeleider"] {
		t.Fatalf("publiceren met wijziging: %+v", sum)
	}

	// Ongeldige gegevens (geen enkele activiteit aan): geen nieuw pakket, het oude blijft gelden.
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE client_activities SET enabled = false WHERE client_id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	var verr struct {
		Error struct {
			Code    string
			Details struct{ Errors []string }
		}
	}
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/settings", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusUnprocessableEntity).JSON(t, &verr)
	if len(verr.Error.Details.Errors) != 1 || verr.Error.Details.Errors[0] != "Voeg minstens één activiteit toe." {
		t.Fatalf("validatiefouten: %+v", verr)
	}
	env.Do(t, "GET", "/v1/device/settings?known_version=3", dev.Token, nil).Expect(t, http.StatusNoContent)
	env.Do(t, "GET", "/v1/device/settings?known_version=2", dev.Token, nil).Expect(t, http.StatusOK)

	var preview struct {
		Payload sync.Payload
		Errors  []string
	}
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/settings-preview", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusOK).JSON(t, &preview)
	if len(preview.Errors) != 1 || len(preview.Payload.Activiteiten) != 0 || preview.Payload.Lampje != "uit" {
		t.Fatalf("voorbeeld: %+v", preview)
	}
	env.Do(t, "GET", "/v1/clients/11111111-2222-4333-8444-555555555555/settings-preview", env.Token(t, org, "admin"), nil).Expect(t, http.StatusNotFound)
}

func TestMarkDirty(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()
	staff := auth.WithIdentity(ctx, auth.Identity{Kind: auth.KindStaff, UserID: org.Users["begeleider"], OrgID: org.ID, Role: "begeleider"})

	if err := sync.MarkDirty(ctx, org.Client); err == nil {
		t.Fatal("zonder identiteit hoort MarkDirty te weigeren")
	}
	if err := sync.MarkDirty(staff, org.Client); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET display_name = 'Cliënt Anders' WHERE id = $1`, org.Client); err != nil {
		t.Fatal(err)
	}
	if err := sync.MarkDirty(staff, org.Client); err != nil {
		t.Fatal(err)
	}
	var version int64
	_ = env.DB.Admin.QueryRow(ctx, `SELECT settings_version FROM devices WHERE id = $1`, dev.ID).Scan(&version)
	if version != 2 {
		t.Fatalf("settings_version = %d, verwacht 2 (eerste pakket en de wijziging)", version)
	}
}

// De spreekpauze per profiel gaat mee naar de Pi (leeg = niet meesturen) en een lange
// weergavenaam wordt ingekort tot wat de Pi accepteert.
func TestPayloadProfilePauseAndLongName(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	ctx := context.Background()
	long := strings.Repeat("Wilhelmina ", 10) // 110 tekens
	if _, err := env.DB.Admin.Exec(ctx, `UPDATE clients SET display_name = $2 WHERE id = $1`, org.Client, long); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Admin.Exec(ctx, `INSERT INTO profiles (org_id, client_id, key, name, speech_pause_s)
		VALUES ($1, $2, 'traag', 'Traag', 2.5), ($1, $2, 'gewoon', 'Gewoon', NULL)`, org.ID, org.Client); err != nil {
		t.Fatal(err)
	}
	var p sync.Payload
	var errs []string
	err := db.WithOrgTx(ctx, env.DB.App, db.Scope{OrgID: org.ID, Role: db.RoleSystem}, func(tx pgx.Tx) error {
		var err error
		p, errs, err = sync.BuildPayload(ctx, tx, org.Client)
		return err
	})
	if err != nil || len(errs) != 0 {
		t.Fatalf("payload: %v %v", err, errs)
	}
	raw, _ := json.Marshal(p)
	if !strings.Contains(string(raw), `"id":"traag","naam":"Traag","spreeksnelheid":1,"antwoord_wachttijd_s":60,"knopuitleg":true,"korte_stappen":false,"spreekpauze_s":2.5}`) {
		t.Fatalf("spreekpauze ontbreekt: %s", raw)
	}
	if strings.Contains(string(raw), `"naam":"Gewoon","spreeksnelheid":1,"antwoord_wachttijd_s":60,"knopuitleg":true,"korte_stappen":false,"spreekpauze_s"`) {
		t.Fatalf("lege spreekpauze hoort niet mee te gaan: %s", raw)
	}
	name := p.Hulpknop["gebruiker"].(map[string]any)["naam"].(string)
	if len([]rune(name)) > sync.MaxUserNameChars || !strings.HasPrefix(name, "Wilhelmina") || strings.HasSuffix(name, " ") {
		t.Fatalf("naam niet goed ingekort: %q", name)
	}
	bad := p
	bad.Profielen = append([]sync.PayloadProfile(nil), p.Profielen...)
	tooLong := 7.0
	bad.Profielen[0].SpreekpauzeS = &tooLong
	if errs := sync.ValidatePayload(bad); len(errs) != 1 || !strings.Contains(errs[0], "spreekpauze") {
		t.Fatalf("validatie: %v", errs)
	}
}

func eventBatch(deviceID string, events ...map[string]any) map[string]any {
	return map[string]any{"device_id": deviceID, "events": events}
}

func ev(seq int, typ string) map[string]any {
	return map[string]any{"seq": seq, "ts": "2026-11-30T10:30:00+01:00", "type": typ, "session": "s-8f2a",
		"state": "keuze", "activity": "koffie", "step": nil, "detail": "beginnen"}
}

func summaryEvent(seq int) map[string]any {
	return map[string]any{"seq": seq, "ts": "2026-11-30T14:02:11+01:00", "type": "gesprek_samenvatting", "session": "",
		"state": "rust", "activity": "", "step": nil, "detail": "",
		"summary": map[string]any{"category": "orientatie", "outcome": "opgelost", "urgent": false, "turns": 4,
			"misunderstandings": 1, "duration_s": 95, "started_at": "2026-11-30T14:00:36+01:00",
			"text": "Vroeg welke dag het is en of er vandaag bezoek komt."}}
}

func TestEventsIdempotent(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()

	var res sync.BatchResult
	batch := eventBatch(dev.ID, ev(1, "uitnodiging"), ev(2, "keuze"), summaryEvent(3))
	env.Do(t, "POST", "/v1/device/events", dev.Token, batch).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 3, Duplicates: 0, AckSeq: 3}) {
		t.Fatalf("eerste batch: %+v", res)
	}
	// Dezelfde batch nog eens: niets dubbel.
	env.Do(t, "POST", "/v1/device/events", dev.Token, batch).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 0, Duplicates: 3, AckSeq: 3}) {
		t.Fatalf("herhaalde batch: %+v", res)
	}
	// Een gat: seq 5 komt binnen, ack_seq blijft 3 tot 4 er is.
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, ev(5, "stap"))).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res).AckSeq != 3 || res.Accepted != 1 {
		t.Fatalf("met gat: %+v", res)
	}
	// Een batch met twee keer dezelfde seq wordt helemaal geweigerd (422), zonder iets op te slaan.
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, ev(4, "stap"), ev(4, "pauze"))).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, ev(4, "stap"), ev(5, "stap"))).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 1, Duplicates: 1, AckSeq: 5}) {
		t.Fatalf("gat gevuld: %+v", res)
	}

	var n int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM device_events WHERE device_id = $1`, dev.ID).Scan(&n)
	if n != 5 {
		t.Fatalf("%d gebeurtenissen opgeslagen, verwacht 5", n)
	}
	var cat, text, client string
	if err := env.DB.Admin.QueryRow(ctx, `SELECT category, summary, client_id::text FROM conversation_summaries WHERE device_id = $1 AND seq = 3`, dev.ID).
		Scan(&cat, &text, &client); err != nil || cat != "orientatie" || client != org.Client {
		t.Fatalf("samenvatting niet opgeslagen: %v %s %s", err, cat, client)
	}

	// Weigeren: onbekend veld in summary (bijv. een transcriptie), summary bij een ander type,
	// samenvatting zonder summary, te lange tekst, batch van een ander apparaat.
	withTranscript := summaryEvent(6)
	withTranscript["summary"].(map[string]any)["transcript"] = "Gebruiker: welke dag is het?"
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, withTranscript)).Expect(t, http.StatusUnprocessableEntity)
	wrong := ev(6, "keuze")
	wrong["summary"] = summaryEvent(6)["summary"]
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, wrong)).Expect(t, http.StatusUnprocessableEntity)
	missing := summaryEvent(6)
	delete(missing, "summary")
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, missing)).Expect(t, http.StatusUnprocessableEntity)
	long := summaryEvent(6)
	long["summary"].(map[string]any)["text"] = strings.Repeat("é", 301)
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, long)).Expect(t, http.StatusUnprocessableEntity)
	extra := ev(6, "keuze")
	extra["audio"] = "..."
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, extra)).Expect(t, http.StatusUnprocessableEntity)
	badTS := ev(6, "keuze")
	badTS["ts"] = "2026-11-30 10:30"
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, badTS)).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch("11111111-2222-4333-8444-555555555555", ev(6, "keuze"))).
		Expect(t, http.StatusForbidden)
	many := make([]map[string]any, 501)
	for i := range many {
		many[i] = ev(10+i, "stap")
	}
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, many...)).Expect(t, http.StatusRequestEntityTooLarge)
	huge := ev(6, "stap")
	huge["detail"] = strings.Repeat("x", 300<<10)
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, huge)).Expect(t, http.StatusRequestEntityTooLarge)

	// Een batch met handtekening wordt ook rechtstreeks gecontroleerd.
	signed := signBatch(t, dev.Key, eventBatch(dev.ID, ev(6, "stap")))
	tampered := bytes.Replace(signed, []byte(`"stap"`), []byte(`"pauze"`), 1)
	env.Do(t, "POST", "/v1/device/events", dev.Token, tampered).Expect(t, http.StatusBadRequest)
	env.Do(t, "POST", "/v1/device/events", dev.Token, signed).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res).AckSeq != 6 {
		t.Fatalf("ondertekende batch: %+v", res)
	}

	// Medewerkers zien de gebeurtenissen (nieuwste eerst, met summary) en de samenvattingen.
	var events struct {
		Items      []sync.StoredEvent
		NextCursor *string `json:"next_cursor"`
	}
	lezer := env.Token(t, org, "alleen_lezen")
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/events?limit=4", lezer, nil).Expect(t, http.StatusOK).JSON(t, &events)
	if len(events.Items) != 4 || events.Items[0].Seq != 6 || events.NextCursor == nil || *events.NextCursor != "3" ||
		events.Items[3].Summary == nil || events.Items[3].Summary.Turns != 4 {
		t.Fatalf("gebeurtenissen: %+v", events)
	}
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/events?cursor=3", lezer, nil).Expect(t, http.StatusOK).JSON(t, &events)
	if len(events.Items) != 2 || events.Items[0].Seq != 2 || events.NextCursor != nil {
		t.Fatalf("tweede pagina: %+v", events)
	}
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/events?type=gesprek_samenvatting", lezer, nil).Expect(t, http.StatusOK).JSON(t, &events)
	if len(events.Items) != 1 || events.Items[0].Seq != 3 {
		t.Fatalf("filter op type: %+v", events)
	}
	var convs struct {
		Items      []sync.StoredSummary
		NextCursor *string `json:"next_cursor"`
	}
	env.Do(t, "GET", "/v1/clients/"+org.Client+"/conversations", lezer, nil).Expect(t, http.StatusOK).JSON(t, &convs)
	if len(convs.Items) != 1 || convs.Items[0].Seq != 3 || convs.Items[0].Text != "Vroeg welke dag het is en of er vandaag bezoek komt." ||
		convs.Items[0].DeviceID != dev.ID {
		t.Fatalf("gesprekken: %+v", convs)
	}
}

// ackless controleert de door de cloud ondertekende bevestiging in het antwoord (domein
// slingbag/event-ack/v1, zelfde ack_seq, voor dit apparaat) en geeft het antwoord zonder die
// bevestiging terug, zodat de tests de tellingen kunnen vergelijken.
func ackless(t *testing.T, env *devicestest.Env, deviceID string, res sync.BatchResult) sync.BatchResult {
	t.Helper()
	raw, _ := json.Marshal(res.Ack)
	ack, err := signing.VerifyEventAck(env.Deps.Keys, raw, deviceID)
	if err != nil {
		t.Fatalf("bevestiging zonder geldige cloudhandtekening: %+v: %v", res.Ack, err)
	}
	if ack.AckSeq != res.AckSeq {
		t.Fatalf("ondertekende ack_seq %d, in het antwoord %d", ack.AckSeq, res.AckSeq)
	}
	res.Ack = signing.EventAck{}
	return res
}

func signBatch(t *testing.T, key ed25519.PrivateKey, batch map[string]any) []byte {
	t.Helper()
	raw, _ := json.Marshal(batch)
	sig, err := signing.SignEventBatch(key, raw)
	if err != nil {
		t.Fatal(err)
	}
	batch["signature"] = sig
	out, _ := json.Marshal(batch)
	return out
}

func TestRelayEvents(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	phone := env.Token(t, org, "begeleider")
	ctx := context.Background()

	unsigned := eventBatch(dev.ID, ev(1, "uitnodiging"))
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", phone, unsigned).Expect(t, http.StatusBadRequest)

	signed := signBatch(t, dev.Key, eventBatch(dev.ID, ev(1, "uitnodiging"), summaryEvent(2)))
	// De telefoon kan niets aanpassen of verzinnen.
	tampered := bytes.Replace(signed, []byte(`"turns":4`), []byte(`"turns":9`), 1)
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", phone, tampered).Expect(t, http.StatusBadRequest)
	forged := signBatch(t, devicestest.NewDeviceKey(t), eventBatch(dev.ID, ev(1, "uitnodiging")))
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", phone, forged).Expect(t, http.StatusBadRequest)

	var res sync.BatchResult
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", phone, signed).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 2, AckSeq: 2}) {
		t.Fatalf("relay: %+v", res)
	}
	// De bevestiging via de telefoon is ondertekend door de cloud; een telefoon die een hogere
	// ack_seq invult (om de outbox van de Pi leeg te maken) breekt de handtekening.
	forgedAck := res.Ack
	forgedAck.AckSeq = 1000
	rawAck, _ := json.Marshal(forgedAck)
	if _, err := signing.VerifyEventAck(env.Deps.Keys, rawAck, dev.ID); err == nil {
		t.Fatal("aangepaste bevestiging geaccepteerd")
	}
	var via, seenVia string
	_ = env.DB.Admin.QueryRow(ctx, `SELECT e.via, d.last_seen_via FROM device_events e JOIN devices d ON d.id = e.device_id
		WHERE e.device_id = $1 AND e.seq = 1`, dev.ID).Scan(&via, &seenVia)
	if via != "relay" || seenVia != "relay" {
		t.Fatalf("via = %q, last_seen_via = %q", via, seenVia)
	}
	// Daarna rechtstreeks: dezelfde seq-reeks, dus dubbel.
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, ev(2, "keuze"), ev(3, "stap"))).Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 1, Duplicates: 1, AckSeq: 3}) {
		t.Fatalf("na relay rechtstreeks: %+v", res)
	}
	// De batch van de vector is van een ander apparaat.
	vec := loadVectors(t)
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", phone, []byte(vec.EventBatch.Message)).Expect(t, http.StatusBadRequest)

	// Relaytoken voor het logboek.
	var tok signing.RelayToken
	// Alleen admin en begeleider mogen via bluetooth doorgeven of het logboek uitlezen.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/relay-token", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", "/v1/relay/devices/"+dev.ID+"/events", env.Token(t, org, "alleen_lezen"), signed).Expect(t, http.StatusForbidden)
	r := env.Do(t, "POST", "/v1/devices/"+dev.ID+"/relay-token", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusCreated)
	r.JSON(t, &tok)
	if _, err := signing.VerifyRelayToken(env.Deps.Keys, r.Body, dev.ID, "log", time.Now()); err != nil {
		t.Fatalf("relaytoken: %v", err)
	}
	if exp, _ := signing.ParseTime(tok.ExpiresAt); time.Until(exp) > 5*time.Minute+time.Second {
		t.Fatalf("relaytoken te lang geldig: %s", tok.ExpiresAt)
	}
}

// De gebeurtenissenbatch uit de testvectoren wordt geaccepteerd (inclusief samenvatting).
func TestVectorEventBatchAccepted(t *testing.T) {
	vec := loadVectors(t)
	env := devicestest.New(t)
	org := devicestest.SeedOrgWithIDs(t, env.DB, "linde", signing.TestOrgID, signing.TestClientID)
	insertVectorDevice(t, env, org, 0)
	var res sync.BatchResult
	env.Do(t, "POST", "/v1/relay/devices/"+signing.TestDeviceID+"/events", env.Token(t, org, "begeleider"), []byte(vec.EventBatch.Message)).
		Expect(t, http.StatusOK).JSON(t, &res)
	// seq 101-104 zonder 1-100: allemaal opgeslagen, maar ack_seq blijft 0.
	if ackless(t, env, signing.TestDeviceID, res) != (sync.BatchResult{Accepted: 4, AckSeq: 0}) {
		t.Fatalf("vectorbatch: %+v", res)
	}
	// De hulpvraag (seq 104) staat ook in help_requests.
	var cat, reason string
	if err := env.DB.Admin.QueryRow(context.Background(), `SELECT category, reason FROM help_requests WHERE device_id = $1 AND seq = 104`,
		signing.TestDeviceID).Scan(&cat, &reason); err != nil || cat != "praktisch" || reason != "Zoekt waar de borden staan." {
		t.Fatalf("hulpvraag uit de vector: %v %s %s", err, cat, reason)
	}
}

func helpEvent(seq int) map[string]any {
	return map[string]any{"seq": seq, "ts": "2026-11-30T14:05:02+01:00", "type": "hulpvraag", "session": "",
		"state": "hulpgesprek", "activity": "", "step": nil, "detail": "",
		"help_request": map[string]any{"category": "praktisch", "reason": "Zoekt waar de borden staan.", "urgent": false,
			"outcome": "begeleider_gemeld", "requested_at": "2026-11-30T14:05:02+01:00"}}
}

// Hulpvragen (docs/protocol.md 6.5): streng gelezen, opgeslagen in help_requests en zichtbaar in
// de gebeurtenissen; nooit gesprekstekst.
func TestHelpRequestEvents(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	ctx := context.Background()

	unknownOutcome := helpEvent(3)
	delete(unknownOutcome["help_request"].(map[string]any), "outcome")
	var res sync.BatchResult
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, ev(1, "hulp_begeleider"), helpEvent(2), unknownOutcome)).
		Expect(t, http.StatusOK).JSON(t, &res)
	if ackless(t, env, dev.ID, res) != (sync.BatchResult{Accepted: 3, AckSeq: 3}) {
		t.Fatalf("batch: %+v", res)
	}
	var cat, reason, client string
	var urgent bool
	var outcome *string
	if err := env.DB.Admin.QueryRow(ctx, `SELECT category, reason, urgent, outcome, client_id::text FROM help_requests
		WHERE device_id = $1 AND seq = 2`, dev.ID).Scan(&cat, &reason, &urgent, &outcome, &client); err != nil ||
		cat != "praktisch" || reason != "Zoekt waar de borden staan." || urgent || outcome == nil || *outcome != "begeleider_gemeld" ||
		client != org.Client {
		t.Fatalf("hulpvraag: %v %s %s %v %v %s", err, cat, reason, urgent, outcome, client)
	}
	if err := env.DB.Admin.QueryRow(ctx, `SELECT outcome FROM help_requests WHERE device_id = $1 AND seq = 3`, dev.ID).
		Scan(&outcome); err != nil || outcome != nil {
		t.Fatalf("hulpvraag zonder uitkomst: %v %v", err, outcome)
	}
	// Nog eens: niets dubbel.
	env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, helpEvent(2))).Expect(t, http.StatusOK)
	var n int
	_ = env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM help_requests WHERE device_id = $1`, dev.ID).Scan(&n)
	if n != 2 {
		t.Fatalf("%d hulpvragen, verwacht 2", n)
	}

	// Weigeren: transcriptie of ander onbekend veld, help_request bij een ander type, hulpvraag
	// zonder help_request, lege of te lange reden, onbekende categorie of uitkomst, foute tijd.
	reject := func(name string, e map[string]any) {
		t.Helper()
		rec := env.Do(t, "POST", "/v1/device/events", dev.Token, eventBatch(dev.ID, e))
		if rec.Status != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", name, rec.Status, rec.Body)
		}
	}
	hr := func(e map[string]any) map[string]any { return e["help_request"].(map[string]any) }
	e := helpEvent(4)
	hr(e)["transcript"] = "Gebruiker: waar zijn de borden?"
	reject("transcriptie", e)
	e = ev(4, "keuze")
	e["help_request"] = hr(helpEvent(4))
	reject("ander type", e)
	e = helpEvent(4)
	delete(e, "help_request")
	reject("zonder help_request", e)
	e = helpEvent(4)
	hr(e)["reason"] = "  "
	reject("lege reden", e)
	e = helpEvent(4)
	hr(e)["reason"] = strings.Repeat("é", 201)
	reject("te lange reden", e)
	e = helpEvent(4)
	hr(e)["category"] = "keuken"
	reject("categorie", e)
	e = helpEvent(4)
	hr(e)["outcome"] = "opgelost"
	reject("uitkomst", e)
	e = helpEvent(4)
	hr(e)["requested_at"] = "2026-11-30 14:05"
	reject("tijd", e)

	// Medewerkers zien de hulpvraag bij de gebeurtenissen.
	var events struct {
		Items []sync.StoredEvent
	}
	env.Do(t, "GET", "/v1/devices/"+dev.ID+"/events?type=hulpvraag", env.Token(t, org, "alleen_lezen"), nil).
		Expect(t, http.StatusOK).JSON(t, &events)
	if len(events.Items) != 2 || events.Items[1].HelpRequest == nil || events.Items[1].HelpRequest.Reason != "Zoekt waar de borden staan." ||
		events.Items[1].Summary != nil {
		t.Fatalf("gebeurtenissen: %+v", events)
	}
}

func TestValidatePayload(t *testing.T) {
	good := func() sync.Payload {
		return sync.Payload{Taal: "nl", Volume: 70, Lampje: "normaal",
			Tijden:    map[string]any{"uitstel_min": json.Number("15"), "pauze_max_min": json.Number("30"), "sessie_max_min": json.Number("90")},
			Profiel:   "standaard",
			Profielen: []sync.PayloadProfile{{ID: "standaard", Naam: "Standaard", Spreeksnelheid: 1, AntwoordWachttijdS: 60, Knopuitleg: true}},
			Activiteiten: []map[string]any{sync.ResolveActivity("koffie", map[string]any{
				"naam": "koffie", "uitnodiging": map[string]any{"tekst": "Koffie?"},
				"stappen": []any{map[string]any{"tekst": "Pak een kopje.", "opname": "geheim"}}}, nil)},
			Planning: []sync.PayloadPlan{{ID: "p1", Activiteit: "koffie", Tijd: "10:30", Dagen: []int{1}, Actief: true}},
			Hulpknop: map[string]any{"gebruiker": map[string]any{"naam": "A", "aanspreekvorm": "je", "over": "", "noodplan": ""},
				"begeleider": map[string]any{"naam": "", "relatie": "", "bereikbaar": true, "tijden": []any{}}},
		}
	}
	if errs := sync.ValidatePayload(good()); len(errs) != 0 {
		t.Fatalf("geldige payload gaf fouten: %v", errs)
	}
	// opname gaat altijd als null mee.
	if s := good().Activiteiten[0]["stappen"].([]any)[0].(map[string]any); s["opname"] != nil {
		t.Fatal("opname hoort null te zijn")
	}
	cases := map[string]func(*sync.Payload){
		"Volume moet een geheel getal van 0 tot en met 100 zijn.": func(p *sync.Payload) { p.Volume = 101 },
		"Kies een bestaand gebruikersprofiel.":                    func(p *sync.Payload) { p.Profiel = "weg" },
		"Profiel 'Standaard': spreeksnelheid moet tussen 0.7 en 1.3 liggen.": func(p *sync.Payload) {
			p.Profielen[0].Spreeksnelheid = 1.5
		},
		"Planningsmoment 1: kies een bestaande activiteit.": func(p *sync.Payload) { p.Planning[0].Activiteit = "thee" },
		"Planningsmoment 1: kies minstens één dag.":         func(p *sync.Payload) { p.Planning[0].Dagen = []int{8} },
		"Tijd 'sessie_max_min' moet tussen 5 en 480 liggen.": func(p *sync.Payload) {
			p.Tijden["sessie_max_min"] = json.Number("4")
		},
		"Hulpknop: 'stilte_s' moet tussen 4 en 60 liggen.": func(p *sync.Payload) { p.Hulpknop["stilte_s"] = json.Number("2.5") },
		"Hulpknop: 'naam' moet tekst zijn van hooguit 60 tekens.": func(p *sync.Payload) {
			p.Hulpknop["gebruiker"].(map[string]any)["naam"] = strings.Repeat("a", 61)
		},
		"Begeleider, tijdvak 1: begin en einde zijn gelijk.": func(p *sync.Payload) {
			p.Hulpknop["begeleider"].(map[string]any)["tijden"] = []any{map[string]any{"van": "08:00", "tot": "08:00", "dagen": []any{1}}}
		},
		"koffie, stap 1: korte versie moet tekst zijn van hooguit 200 tekens.": func(p *sync.Payload) {
			p.Activiteiten[0]["stappen"].([]any)[0].(map[string]any)["kort"] = strings.Repeat("k", 201)
		},
		"koffie, uitnodiging: vul een tekst in of voeg een opname toe.": func(p *sync.Payload) {
			p.Activiteiten[0]["uitnodiging"] = map[string]any{"tekst": "  ", "opname": nil}
		},
	}
	for want, mutate := range cases {
		p := good()
		mutate(&p)
		errs := sync.ValidatePayload(p)
		if len(errs) != 1 || errs[0] != want {
			t.Errorf("verwacht %q, kreeg %v", want, errs)
		}
	}
}

func TestResolveActivityOverrides(t *testing.T) {
	content := map[string]any{"naam": "Koffie", "uitnodiging": map[string]any{"tekst": "Koffie?", "opname": "rec1"},
		"stappen": []any{map[string]any{"tekst": "Een", "kort": "1"}}, "afsluiting": nil, "en": map[string]any{"naam": "Coffee"}}
	got := sync.ResolveActivity("koffie", content, map[string]any{"stappen": []any{map[string]any{"tekst": "Twee", "kort": nil}}})
	raw, _ := signing.Marshal(got)
	want := `{"afsluiting":null,"en":{"naam":"Coffee"},"id":"koffie","naam":"Koffie","stappen":[{"opname":null,"tekst":"Twee"}],"uitnodiging":{"opname":null,"tekst":"Koffie?"}}`
	if string(raw) != want {
		t.Fatalf("\nkreeg    %s\nverwacht %s", raw, want)
	}
}
