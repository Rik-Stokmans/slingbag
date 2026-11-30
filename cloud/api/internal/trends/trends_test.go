package trends

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// De vaste "nu" van deze tests: maandag 30 november 2026, 12:00 in Amsterdam. De laatste
// volledige week is 23–29 november, de week daarvoor 16–22 november.
var (
	amsterdam, _ = time.LoadLocation("Europe/Amsterdam")
	testNow      = time.Date(2026, 11, 30, 12, 0, 0, 0, amsterdam)
)

type org struct {
	id, user, location string
	clients            map[string]string // code → id
	devices            map[string]string // code → apparaat-id
}

type world struct {
	db      *testdb.DB
	svc     *Service
	fake    *ai.FakeLLM
	handler http.Handler
	dev     *auth.DevIssuer
	a, b    org
	seq     map[string]int
}

func seedOrg(t *testing.T, d *testdb.DB, slug string, codes ...string) org {
	t.Helper()
	ctx := context.Background()
	o := org{clients: map[string]string{}, devices: map[string]string{}}
	if err := d.Admin.QueryRow(ctx, `INSERT INTO organisations (name, slug) VALUES ($1, $1) RETURNING id::text`, slug).Scan(&o.id); err != nil {
		t.Fatal(err)
	}
	if err := d.Admin.QueryRow(ctx, `INSERT INTO users (oidc_issuer, oidc_subject) VALUES ('https://dev', $1) RETURNING id::text`, slug).Scan(&o.user); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Admin.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, 'admin')`, o.id, o.user); err != nil {
		t.Fatal(err)
	}
	if err := d.Admin.QueryRow(ctx, `INSERT INTO locations (org_id, name) VALUES ($1, 'Locatie') RETURNING id::text`, o.id).Scan(&o.location); err != nil {
		t.Fatal(err)
	}
	for i, code := range codes {
		var client, device string
		var loc any
		if i == 0 {
			loc = o.location // alleen de eerste cliënt woont op de locatie
		}
		if err := d.Admin.QueryRow(ctx, `INSERT INTO clients (org_id, code, display_name, location_id) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			o.id, code, "Mevrouw "+code, loc).Scan(&client); err != nil {
			t.Fatal(err)
		}
		pub := make([]byte, 32)
		_, _ = rand.Read(pub)
		if err := d.Admin.QueryRow(ctx, `INSERT INTO devices (org_id, client_id, public_key, key_fingerprint) VALUES ($1, $2, $3, '0123456789abcdef') RETURNING id::text`,
			o.id, client, pub).Scan(&device); err != nil {
			t.Fatal(err)
		}
		o.clients[code], o.devices[code] = client, device
	}
	return o
}

func newWorld(t *testing.T) *world {
	t.Helper()
	d := testdb.New(t)
	w := &world{db: d, fake: &ai.FakeLLM{}, dev: auth.NewDevIssuer("geheim-voor-tests"), seq: map[string]int{}}
	w.a = seedOrg(t, d, "zorg-a", "C-0001", "C-0002")
	w.b = seedOrg(t, d, "zorg-b", "C-0101")
	seed := make([]byte, 32)
	signer := signing.Signer{KeyID: "cloud-test", Key: ed25519.NewKeyFromSeed(seed)}
	cfg, err := config.Load(func(k string) string { return map[string]string{"API_ENV": "test"}[k] })
	if err != nil {
		t.Fatal(err)
	}
	deps := &app.Deps{Config: cfg, Log: slog.New(slog.DiscardHandler), DB: d.App, Auth: &auth.StaffAuthenticator{Dev: w.dev},
		Dev: w.dev, Signer: signer, Keys: signing.KeySet{signer.KeyID: signer.Public()}, Now: func() time.Time { return testNow }}
	w.svc = NewService(deps, func(string) string { return "" })
	w.svc.LLM = w.fake
	if w.svc.SchedulerEnabled {
		t.Fatal("de planner hoort uit te staan in API_ENV=test")
	}
	mux := http.NewServeMux()
	w.svc.Routes(mux, deps)
	w.handler = httpx.Chain(mux, httpx.RequestIDs(deps.Log), httpx.Recover)
	return w
}

func (w *world) token(t *testing.T, o org, role string) string {
	tok, _, err := w.dev.Issue(auth.Identity{Kind: auth.KindStaff, UserID: o.user, OrgID: o.id, Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (w *world) do(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	return rec
}

func (w *world) nextSeq(device string) int {
	w.seq[device]++
	return w.seq[device]
}

func (w *world) summary(t *testing.T, o org, code, at, cat, outcome string, urgent bool, mis, dur int, text string) {
	t.Helper()
	dev := o.devices[code]
	if _, err := w.db.Admin.Exec(context.Background(), `INSERT INTO conversation_summaries (org_id, device_id, client_id, seq,
		started_at, duration_s, category, outcome, urgent, turns, misunderstandings, summary)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 3, $10, $11)`,
		o.id, dev, o.clients[code], w.nextSeq(dev), at, dur, cat, outcome, urgent, mis, text); err != nil {
		t.Fatal(err)
	}
}

func (w *world) event(t *testing.T, o org, code, at, typ, session, state, activity string, step any, detail string) {
	t.Helper()
	dev := o.devices[code]
	if _, err := w.db.Admin.Exec(context.Background(), `INSERT INTO device_events (org_id, device_id, client_id, seq, ts, type,
		session, state, activity, step, detail) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		o.id, dev, o.clients[code], w.nextSeq(dev), at, typ, session, state, activity, step, detail); err != nil {
		t.Fatal(err)
	}
}

// seedWeek vult cliënt C-0001 van organisatie A met een week vol gebruik, plus wat in de week
// ervoor, en organisatie B met gegevens die nooit bij A mogen opduiken.
func (w *world) seedWeek(t *testing.T) {
	a := w.a
	w.summary(t, a, "C-0001", "2026-11-23T20:15:00+01:00", "orientatie", "opgelost", false, 1, 90, "Vroeg welke dag het is.")
	w.summary(t, a, "C-0001", "2026-11-24T21:00:00+01:00", "orientatie", "opgelost", false, 0, 60, "Vraagt welke dag het vandaag is.")
	w.summary(t, a, "C-0001", "2026-11-25T09:30:00+01:00", "activiteit", "activiteit_gestart", false, 0, 120, "Wilde koffie zetten en kreeg hulp bij de stappen.")
	w.summary(t, a, "C-0001", "2026-11-26T19:45:00+01:00", "onrust", "begeleider_ingeschakeld", true, 2, 200, "Voelde zich onrustig; de begeleider is gebeld.")
	w.summary(t, a, "C-0001", "2026-11-28T22:30:00+01:00", "orientatie", "niet_begrepen", false, 0, 30, "Vroeg welke dag het is.")
	// Vorige week.
	w.summary(t, a, "C-0001", "2026-11-16T10:00:00+01:00", "praktisch", "opgelost", false, 0, 50, "Zocht de afstandsbediening.")
	w.summary(t, a, "C-0001", "2026-11-18T14:00:00+01:00", "orientatie", "opgelost", false, 0, 40, "Vroeg hoe laat het is.")
	// Activiteiten in de week van 23 november.
	w.event(t, a, "C-0001", "2026-11-25T10:00:00+01:00", "uitnodiging", "s1", "uitnodiging", "koffie", nil, "bron: planning")
	w.event(t, a, "C-0001", "2026-11-25T10:00:20+01:00", "keuze", "s1", "keuze", "koffie", nil, "beginnen")
	w.event(t, a, "C-0001", "2026-11-25T10:01:00+01:00", "keuze", "s1", "keuze", "koffie", nil, "hulp")
	w.event(t, a, "C-0001", "2026-11-25T10:02:00+01:00", "stap", "s1", "begeleiding", "koffie", 1, "")
	w.event(t, a, "C-0001", "2026-11-25T10:04:00+01:00", "hulp_begeleider", "s1", "begeleiding", "koffie", 2, "voorgedaan: deed het voor of wees het aan")
	w.event(t, a, "C-0001", "2026-11-25T10:05:00+01:00", "hulp_begeleider", "s1", "begeleiding", "koffie", 2, "aanwijzing: zei wat er moest gebeuren")
	w.event(t, a, "C-0001", "2026-11-25T10:09:00+01:00", "afgerond", "s1", "afronden", "koffie", nil, "")
	w.event(t, a, "C-0001", "2026-11-26T19:46:00+01:00", "hulp_begeleider", "h1", "hulpgesprek", "", nil, "spoed; begeleider gebeld")
	w.event(t, a, "C-0001", "2026-11-27T10:00:00+01:00", "uitnodiging", "s2", "uitnodiging", "wandelen", nil, "bron: planning")
	w.event(t, a, "C-0001", "2026-11-27T10:00:30+01:00", "keuze", "s2", "keuze", "wandelen", nil, "beginnen met hulp")
	w.event(t, a, "C-0001", "2026-11-27T10:10:00+01:00", "gestopt", "s2", "begeleiding", "wandelen", nil, "rood")
	w.event(t, a, "C-0001", "2026-11-28T10:00:00+01:00", "uitnodiging", "s3", "uitnodiging", "koffie", nil, "bron: planning")
	w.event(t, a, "C-0001", "2026-11-28T10:00:10+01:00", "keuze", "s3", "keuze", "koffie", nil, "nee")
	// Organisatie B: veel gebruik, maar nooit zichtbaar voor A.
	for i := 0; i < 6; i++ {
		w.summary(t, w.b, "C-0101", fmt.Sprintf("2026-11-2%dT08:00:00+01:00", 3+i), "gezondheid", "doorverwezen_noodplan", true, 4, 300,
			"Geheime samenvatting van organisatie B.")
	}
	w.event(t, w.b, "C-0101", "2026-11-24T08:00:00+01:00", "afgerond", "x", "afronden", "koffie", nil, "")
}

func weekQuery(extra string) string {
	v := url.Values{}
	v.Set("from", "2026-11-23T00:00:00+01:00")
	v.Set("to", "2026-11-30T00:00:00+01:00")
	return "?" + v.Encode() + extra
}

func TestClientAggregates(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	tok := w.token(t, w.a, auth.RoleReadOnly)
	rec := w.do(t, "GET", "/v1/trends/clients/"+w.a.clients["C-0001"]+"/aggregates"+weekQuery(""), tok, nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var got ClientAggregates
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	tot := got.Totals
	if tot.HelpConversations != 5 || tot.Urgent != 1 || tot.Misunderstandings != 3 || *tot.AvgDurationS != 100 {
		t.Fatalf("gesprekken: %+v", tot)
	}
	if tot.ByCategory["orientatie"] != 3 || tot.ByCategory["onrust"] != 1 || tot.ByOutcome["niet_begrepen"] != 1 {
		t.Fatalf("categorieën/uitkomsten: %v %v", tot.ByCategory, tot.ByOutcome)
	}
	g := tot.ByOutcomeGroup
	if g["opgelost_door_ai"] != 2 || g["begeleider_nodig"] != 1 || g["activiteit_gestart"] != 1 || g["niet_opgelost"] != 1 {
		t.Fatalf("uitkomstgroepen: %v", g)
	}
	for h, want := range map[int]int{9: 1, 19: 1, 20: 1, 21: 1, 22: 1, 10: 0} {
		if tot.ByHour[h] != want {
			t.Fatalf("uur %d: %d (verwacht %d) — %v", h, tot.ByHour[h], want, tot.ByHour)
		}
	}
	if fmt.Sprint(tot.ByWeekday) != "[1 1 1 1 0 1 0]" {
		t.Fatalf("weekdagen: %v", tot.ByWeekday)
	}
	if tot.Invitations != 3 || tot.ActivitiesStarted != 2 || tot.ActivitiesCompleted != 1 || tot.ActivitiesStopped != 1 ||
		tot.CaretakerHelp != 2 || *tot.CompletionRate != 50 {
		t.Fatalf("activiteiten: %+v", tot)
	}
	if got.PreviousTotals.HelpConversations != 2 || *got.Comparison["help_conversations"].ChangePct != 150 ||
		got.Comparison["urgent"].ChangePct != nil {
		t.Fatalf("vergelijking: %+v", got.Comparison)
	}
	if len(got.Series) != 7 || got.Series[0].PeriodStart != "2026-11-23" || got.Series[0].HelpConversations != 1 ||
		got.Series[2].ActivitiesStarted != 1 || got.Series[6].PeriodStart != "2026-11-29" {
		t.Fatalf("reeks per dag: %+v", got.Series)
	}
	if len(got.CaretakerHelp) != 1 || got.CaretakerHelp[0].Activity != "koffie" || *got.CaretakerHelp[0].Step != 2 ||
		got.CaretakerHelp[0].ByKind["voorgedaan"] != 1 || got.CaretakerHelp[0].ByKind["aanwijzing"] != 1 {
		t.Fatalf("begeleiderhulp per stap: %+v", got.CaretakerHelp)
	}
	if len(got.RepeatedQuestions) != 1 || got.RepeatedQuestions[0].Count != 3 || got.RepeatedQuestions[0].Text != "Vroeg welke dag het is." {
		t.Fatalf("herhaalde vragen: %+v", got.RepeatedQuestions)
	}
	if strings.Contains(rec.Body.String(), "Geheime") {
		t.Fatal("gegevens van organisatie B gelekt")
	}

	rec = w.do(t, "GET", "/v1/trends/clients/"+w.a.clients["C-0001"]+"/aggregates"+weekQuery("&granularity=week"), tok, nil)
	var weekly ClientAggregates
	_ = json.Unmarshal(rec.Body.Bytes(), &weekly)
	if len(weekly.Series) != 1 || weekly.Series[0].HelpConversations != 5 || weekly.Series[0].PeriodStart != "2026-11-23" {
		t.Fatalf("per week: %+v", weekly.Series)
	}
	// Cliënt van een andere organisatie, ongeldig id, ongeldige granulariteit.
	for path, want := range map[string]int{
		"/v1/trends/clients/" + w.b.clients["C-0101"] + "/aggregates":                  404,
		"/v1/trends/clients/geen-uuid/aggregates":                                      404,
		"/v1/trends/clients/" + w.a.clients["C-0001"] + "/aggregates?granularity=jaar": 422,
		"/v1/trends/clients/" + w.a.clients["C-0001"] + "/aggregates?from=gisteren":    422,
	} {
		if rec := w.do(t, "GET", path, tok, nil); rec.Code != want {
			t.Fatalf("%s: %d, verwacht %d", path, rec.Code, want)
		}
	}
	if rec := w.do(t, "GET", "/v1/trends/overview", "", nil); rec.Code != 401 {
		t.Fatalf("zonder token: %d", rec.Code)
	}
}

// De reeksen hebben ook herhaalde vragen per categorie en begeleiderhulp per stap (TrendSeries),
// zodat de web-app ze per dag of week kan tonen.
func TestSeriesRepeatedAndStepHelp(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	// Tweede vraag over de dag op 24 november: telt als één herhaling.
	w.summary(t, w.a, "C-0001", "2026-11-24T11:00:00+01:00", "orientatie", "opgelost", false, 0, 40, "Vroeg welke dag het is.")
	tok := w.token(t, w.a, auth.RoleReadOnly)
	rec := w.do(t, "GET", "/v1/trends/clients/"+w.a.clients["C-0001"]+"/aggregates"+weekQuery(""), tok, nil)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var got ClientAggregates
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Series[1].RepeatedQuestions["orientatie"] != 1 || len(got.Series[0].RepeatedQuestions) != 0 ||
		got.Totals.RepeatedQuestions["orientatie"] != 1 {
		t.Fatalf("herhaalde vragen per reeks: %v / %v", got.Series[1].RepeatedQuestions, got.Totals.RepeatedQuestions)
	}
	day := got.Series[2].CaretakerHelpByStep
	if len(day) != 1 || day[0].Activity != "koffie" || day[0].Step == nil || *day[0].Step != 2 || day[0].Count != 2 ||
		day[0].ByKind["voorgedaan"] != 1 || day[0].ByKind["aanwijzing"] != 1 {
		t.Fatalf("begeleiderhulp per stap in de reeks: %+v", day)
	}
	if len(got.Series[3].CaretakerHelpByStep) != 0 || got.Series[3].CaretakerHelpByStep == nil {
		t.Fatalf("dag zonder hulp moet een lege lijst hebben: %+v", got.Series[3].CaretakerHelpByStep)
	}
	if len(got.Totals.CaretakerHelpByStep) != 1 || got.Totals.CaretakerHelpByStep[0].Count != 2 {
		t.Fatalf("totaal: %+v", got.Totals.CaretakerHelpByStep)
	}
}

func TestOverview(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	rec := w.do(t, "GET", "/v1/trends/overview"+weekQuery(""), w.token(t, w.a, auth.RoleReadOnly), nil)
	var got Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if got.Totals.HelpConversations != 5 || got.PreviousTotals.HelpConversations != 2 || got.Totals.Urgent != 1 {
		t.Fatalf("totalen (organisatie B mag niet meetellen): %+v", got.Totals)
	}
	if len(got.Clients) != 2 || got.Clients[0].Code != "C-0001" || got.Clients[0].HelpConversations != 5 ||
		got.Clients[0].Previous != 2 || *got.Clients[0].ChangePct != 150 || got.Clients[1].Code != "C-0002" ||
		got.Clients[1].ChangePct != nil || got.Clients[0].DisplayName != "Mevrouw C-0001" {
		t.Fatalf("cliënten: %+v", got.Clients)
	}
	if len(got.RepeatedQuestions) != 1 || len(got.CaretakerHelp) != 1 {
		t.Fatalf("herhaald/begeleiderhulp: %+v %+v", got.RepeatedQuestions, got.CaretakerHelp)
	}
	// Filter op locatie: alleen C-0001 woont op de locatie.
	rec = w.do(t, "GET", "/v1/trends/overview"+weekQuery("&location_id="+w.a.location), w.token(t, w.a, auth.RoleReadOnly), nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if len(got.Clients) != 1 || got.Totals.HelpConversations != 5 {
		t.Fatalf("locatiefilter: %+v", got.Clients)
	}
	// Organisatie B ziet alleen zichzelf.
	rec = w.do(t, "GET", "/v1/trends/overview"+weekQuery(""), w.token(t, w.b, auth.RoleAdmin), nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Totals.HelpConversations != 6 || len(got.Clients) != 1 || got.Clients[0].Code != "C-0101" {
		t.Fatalf("organisatie B: %+v", got)
	}
}

// goodDigest is een modelantwoord dat bij de cijfers van seedWeek past, met drie foute signalen.
const goodDigest = `{"samenvatting":{"tekst":"Deze week 5 hulpknopgesprekken, vorige week 2.","onderbouwing":["gesprekken","gesprekken_vorige_week"]},
"signalen":[
 {"soort":"meer","tekst":"Vaker hulp gevraagd in de avond: 4 gesprekken, vorige week 0.","onderbouwing":["dagdeel_avond","dagdeel_avond_vorige_week"]},
 {"soort":"aandacht","tekst":"Er waren 7 spoedmeldingen.","onderbouwing":["spoed"]},
 {"soort":"aandacht","tekst":"Dit wijst op achteruitgang.","onderbouwing":["gesprekken"]},
 {"soort":"nieuw","tekst":"Nieuw onderwerp.","onderbouwing":["bestaat_niet"]},
 {"soort":"aandacht","tekst":"Dezelfde vraag kwam 3 keer terug.","onderbouwing":["herhaalde_vraag_1"]}
]}`

func (w *world) digestCount(t *testing.T) int {
	var n int
	if err := w.db.Admin.QueryRow(context.Background(), `SELECT count(*) FROM trend_digests`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestDigestEndpoint(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	w.fake.Handler = func(req ai.ChatRequest) (ai.ChatResponse, error) {
		return ai.ChatResponse{Content: goodDigest, Provider: "Anthropic", GenerationID: "gen-digest",
			Usage: ai.Usage{InputTokens: 1800, OutputTokens: 220, CostUSD: 0.0087}}, nil
	}
	client := w.a.clients["C-0001"]
	path := "/v1/trends/clients/" + client + "/digests"
	if rec := w.do(t, "POST", path, w.token(t, w.a, auth.RoleReadOnly), map[string]string{"period_start": "2026-11-23"}); rec.Code != 403 {
		t.Fatalf("alleen_lezen mag geen overzicht laten maken: %d", rec.Code)
	}
	for body, want := range map[string]int{"2026-11-24": 422, "2026-12-07": 422, "23-11-2026": 422} {
		if rec := w.do(t, "POST", path, w.token(t, w.a, auth.RoleBegeleider), map[string]string{"period_start": body}); rec.Code != want {
			t.Fatalf("%s: %d", body, rec.Code)
		}
	}
	rec := w.do(t, "POST", path, w.token(t, w.a, auth.RoleBegeleider), map[string]string{"period_start": "2026-11-23"})
	if rec.Code != 202 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var d Digest
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	if d.Status != StatusBusy || d.PeriodStart != "2026-11-23" || d.PeriodEnd != "2026-11-29" {
		t.Fatalf("direct antwoord: %+v", d)
	}
	w.svc.Wait()

	rec = w.do(t, "GET", "/v1/trends/digests/"+d.ID, w.token(t, w.a, auth.RoleReadOnly), nil)
	var got Digest
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != StatusDone || got.Model == nil || *got.Model != ai.ModelSonnet || got.Summary == nil ||
		*got.Summary != "Deze week 5 hulpknopgesprekken, vorige week 2." {
		t.Fatalf("overzicht: %s", rec.Body.String())
	}
	if len(got.SummaryEvidence) != 2 || got.SummaryEvidence[0] != "Hulpknopgesprekken deze week: 5" {
		t.Fatalf("onderbouwing samenvatting: %v", got.SummaryEvidence)
	}
	if len(got.Signals) != 2 || got.Signals[0].Kind != "meer" || got.Signals[1].Evidence[0] != `Keren gevraagd: "Vroeg welke dag het is.": 3` {
		t.Fatalf("signalen (foute horen weg): %+v", got.Signals)
	}
	if got.Figures == nil || got.Figures.HelpConversations != 5 || got.PreviousFigures.HelpConversations != 2 {
		t.Fatalf("cijfers: %+v", got.Figures)
	}
	var rejected int
	_ = w.db.Admin.QueryRow(context.Background(), `SELECT (content->>'verworpen_signalen')::int FROM trend_digests WHERE id = $1`, d.ID).Scan(&rejected)
	if rejected != 3 {
		t.Fatalf("verworpen signalen: %d", rejected)
	}

	// Wat kreeg het model te zien? Alleen cijfers en samenvattingen: geen weergavenaam, niets van B.
	reqs := w.fake.Requests()
	if len(reqs) != 1 || reqs[0].Model != ai.ModelSonnet || !reqs[0].JSON || len(reqs[0].Tools) != 0 {
		t.Fatalf("modelverzoek: %+v", reqs)
	}
	input := reqs[0].Messages[1].Content
	if strings.Contains(input, "Mevrouw") || strings.Contains(input, "Geheime") || !strings.Contains(input, `"gesprekken":{"waarde":5`) ||
		!strings.Contains(input, "Vroeg welke dag het is.") || !strings.Contains(reqs[0].Messages[0].Content, "geen diagnoses") {
		t.Fatalf("modelinvoer: %s", input)
	}

	// Kosten.
	var purpose, user, cl string
	var cost float64
	if err := w.db.Admin.QueryRow(context.Background(), `SELECT purpose, user_id::text, client_id::text, cost_usd::float8 FROM ai_usage`).
		Scan(&purpose, &user, &cl, &cost); err != nil {
		t.Fatal(err)
	}
	if purpose != ai.PurposeTrendsDigest || user != w.a.user || cl != client || cost != 0.0087 {
		t.Fatalf("kosten: %s %s %s %v", purpose, user, cl, cost)
	}

	// Lijst, opnieuw maken (zelfde rij), andere organisatie.
	rec = w.do(t, "GET", path, w.token(t, w.a, auth.RoleReadOnly), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), d.ID) {
		t.Fatalf("lijst: %s", rec.Body.String())
	}
	if rec := w.do(t, "POST", path, w.token(t, w.a, auth.RoleAdmin), map[string]string{"period_start": "2026-11-23"}); rec.Code != 202 {
		t.Fatalf("opnieuw: %d", rec.Code)
	}
	w.svc.Wait()
	if w.digestCount(t) != 1 || len(w.fake.Requests()) != 2 {
		t.Fatalf("opnieuw maken hoort dezelfde rij te gebruiken: %d rijen", w.digestCount(t))
	}
	if rec := w.do(t, "GET", "/v1/trends/digests/"+d.ID, w.token(t, w.b, auth.RoleAdmin), nil); rec.Code != 404 {
		t.Fatalf("organisatie B ziet het overzicht van A: %d", rec.Code)
	}
}

func TestDigestFailureAndEmptyWeek(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	w.fake.PushError(ai.ErrUnavailable)
	rec := w.do(t, "POST", "/v1/trends/clients/"+w.a.clients["C-0001"]+"/digests", w.token(t, w.a, auth.RoleAdmin),
		map[string]string{"period_start": "2026-11-23"})
	var d Digest
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	w.svc.Wait()
	rec = w.do(t, "GET", "/v1/trends/digests/"+d.ID, w.token(t, w.a, auth.RoleAdmin), nil)
	var got Digest
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != StatusFailed || got.Error == nil || !strings.Contains(*got.Error, "niet beschikbaar") {
		t.Fatalf("mislukt: %s", rec.Body.String())
	}
	var status string
	_ = w.db.Admin.QueryRow(context.Background(), `SELECT status FROM ai_usage`).Scan(&status)
	if status != ai.StatusError {
		t.Fatalf("mislukte aanroep in ai_usage: %q", status)
	}

	// Lege week: geen modelaanroep, wel een overzicht.
	before := len(w.fake.Requests())
	rec = w.do(t, "POST", "/v1/trends/clients/"+w.a.clients["C-0002"]+"/digests", w.token(t, w.a, auth.RoleAdmin),
		map[string]string{"period_start": "2026-11-23"})
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	w.svc.Wait()
	rec = w.do(t, "GET", "/v1/trends/digests/"+d.ID, w.token(t, w.a, auth.RoleAdmin), nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got.Status != StatusDone || got.Model != nil || got.Summary == nil || !strings.Contains(*got.Summary, "niet gebruikt") ||
		len(w.fake.Requests()) != before {
		t.Fatalf("lege week: %s", rec.Body.String())
	}
}

func TestScheduler(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	w.fake.Handler = func(req ai.ChatRequest) (ai.ChatResponse, error) {
		return ai.ChatResponse{Content: `{"samenvatting":{"tekst":"Overzicht.","onderbouwing":["gesprekken"]},"signalen":[]}`}, nil
	}
	n, err := w.svc.RunScheduled(context.Background(), testNow)
	if err != nil || n != 2 {
		t.Fatalf("eerste ronde: %d %v (verwacht C-0001 en C-0101, niet de lege C-0002)", n, err)
	}
	rows, _ := w.db.Admin.Query(context.Background(), `SELECT c.code, d.status, d.period_start::text, d.org_id::text FROM trend_digests d
		JOIN clients c ON c.id = d.client_id ORDER BY c.code`)
	var got []string
	for rows.Next() {
		var code, status, start, orgID string
		_ = rows.Scan(&code, &status, &start, &orgID)
		got = append(got, code+"/"+status+"/"+start)
	}
	rows.Close()
	if strings.Join(got, ",") != "C-0001/klaar/2026-11-23,C-0101/klaar/2026-11-23" {
		t.Fatalf("overzichten: %v", got)
	}
	if n, err := w.svc.RunScheduled(context.Background(), testNow.Add(time.Hour)); err != nil || n != 0 {
		t.Fatalf("tweede ronde hoort niets te doen: %d %v", n, err)
	}
	var sys int
	_ = w.db.Admin.QueryRow(context.Background(), `SELECT count(*) FROM ai_usage WHERE purpose = 'trends_overzicht' AND user_id IS NULL`).Scan(&sys)
	if sys != 2 {
		t.Fatalf("kosten van de planner: %d", sys)
	}
}

func TestSchedulerLoop(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	w.fake.Handler = func(req ai.ChatRequest) (ai.ChatResponse, error) {
		return ai.ChatResponse{Content: `{"samenvatting":{"tekst":"Overzicht.","onderbouwing":["gesprekken"]},"signalen":[]}`}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	w.svc.StartScheduler(ctx, 10*time.Millisecond)
	deadline := time.Now().Add(10 * time.Second)
	for w.digestCount(t) < 2 {
		if time.Now().After(deadline) {
			t.Fatal("de planner maakte geen overzichten")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	w.svc.Wait() // stopt netjes
}

// scripted maakt een nep-model dat per stap een vast antwoord geeft.
func scripted(steps ...ai.ChatResponse) func(ai.ChatRequest) (ai.ChatResponse, error) {
	i := 0
	return func(req ai.ChatRequest) (ai.ChatResponse, error) {
		if i >= len(steps) {
			return steps[len(steps)-1], nil
		}
		i++
		return steps[i-1], nil
	}
}

func call(id, name, args string) ai.ToolCall {
	return ai.ToolCall{ID: id, Type: "function", Function: ai.FunctionCall{Name: name, Arguments: args}}
}

func TestQuestionBox(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	a1, b1 := w.a.clients["C-0001"], w.b.clients["C-0101"]
	w.fake.Handler = scripted(
		ai.ChatResponse{ToolCalls: []ai.ToolCall{call("c1", ToolListClients, `{"van":"2026-11-23","tot_en_met":"2026-11-29"}`)},
			Usage: ai.Usage{CostUSD: 0.001}},
		ai.ChatResponse{ToolCalls: []ai.ToolCall{
			call("c2", ToolClientTrend, `{"client_id":"`+a1+`","van":"2026-11-23","tot_en_met":"2026-11-29"}`),
			call("c3", ToolRepeated, `{"client_id":"`+b1+`"}`),
			call("c4", ToolTopCategories, `{"sql":"SELECT * FROM clients"}`),
			call("c5", "vrije_sql", `{"query":"DROP TABLE clients"}`),
		}, Usage: ai.Usage{CostUSD: 0.002}},
		ai.ChatResponse{Content: "C-0001 had in de week van 23 november 5 gesprekken, vooral in de avond.", Usage: ai.Usage{CostUSD: 0.003}},
	)
	rec := w.do(t, "POST", "/v1/trends/questions", w.token(t, w.a, auth.RoleReadOnly),
		map[string]string{"question": "Wie gebruikte de hulpknop vorige week het meest?"})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	var q Question
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if q.Answer == nil || !strings.HasSuffix(*q.Answer, Disclaimer) || !strings.HasPrefix(*q.Answer, "C-0001 had") {
		t.Fatalf("antwoord: %v", q.Answer)
	}
	if len(q.ToolCalls) != 5 {
		t.Fatalf("tool-aanroepen: %+v", q.ToolCalls)
	}
	wantOK := []bool{true, true, false, false, false}
	for i, c := range q.ToolCalls {
		if c.OK != wantOK[i] {
			t.Fatalf("aanroep %d (%s): ok=%v fout=%q", i, c.Tool, c.OK, c.Error)
		}
	}
	if q.ToolCalls[2].Error != "Onbekende cliënt." || !strings.Contains(q.ToolCalls[3].Error, "Ongeldige argumenten") ||
		!strings.Contains(q.ToolCalls[4].Error, "Onbekende tool") {
		t.Fatalf("foutmeldingen: %+v", q.ToolCalls)
	}

	reqs := w.fake.Requests()
	if len(reqs) != 3 || len(reqs[0].Tools) != 5 || reqs[0].Model != ai.ModelSonnet {
		t.Fatalf("modelverzoeken: %d", len(reqs))
	}
	// De toolresultaten die het model zag: codes en cijfers, geen namen en niets van organisatie B.
	var seen strings.Builder
	for _, m := range reqs[2].Messages {
		if m.Role == "tool" {
			seen.WriteString(m.Content + "\n")
		}
	}
	out := seen.String()
	if !strings.Contains(out, `"code":"C-0001"`) || !strings.Contains(out, `"gesprekken":5`) || strings.Contains(out, "Mevrouw") ||
		strings.Contains(out, "Geheime") || strings.Contains(out, "C-0101") || !strings.Contains(out, `"fout":"Onbekende cliënt."`) {
		t.Fatalf("toolresultaten: %s", out)
	}
	if !strings.Contains(reqs[0].Messages[0].Content, "2026-11-30") {
		t.Fatal("de datum van vandaag hoort in de systeemprompt")
	}

	var n int
	var cost float64
	_ = w.db.Admin.QueryRow(context.Background(), `SELECT count(*), sum(cost_usd)::float8 FROM ai_usage WHERE purpose = 'trends_vraag'`).Scan(&n, &cost)
	if n != 3 || cost < 0.00599 || cost > 0.00601 {
		t.Fatalf("kosten: %d %v", n, cost)
	}
	rec = w.do(t, "GET", "/v1/trends/questions", w.token(t, w.a, auth.RoleAdmin), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), q.ID) || !strings.Contains(rec.Body.String(), ToolClientTrend) {
		t.Fatalf("lijst: %s", rec.Body.String())
	}
	if rec := w.do(t, "GET", "/v1/trends/questions", w.token(t, w.b, auth.RoleAdmin), nil); strings.Contains(rec.Body.String(), q.ID) {
		t.Fatal("organisatie B ziet de vragen van A")
	}
}

func TestQuestionStepLimitAndScope(t *testing.T) {
	w := newWorld(t)
	w.seedWeek(t)
	w.svc.MaxToolSteps = 3
	a1, a2 := w.a.clients["C-0001"], w.a.clients["C-0002"]
	// Een model dat steeds weer tools wil aanroepen, ook met een andere cliënt dan gevraagd.
	w.fake.Handler = func(req ai.ChatRequest) (ai.ChatResponse, error) {
		if len(req.Tools) == 0 {
			return ai.ChatResponse{Content: "Ik heb niet genoeg gevonden."}, nil
		}
		return ai.ChatResponse{ToolCalls: []ai.ToolCall{call("x", ToolClientTrend, `{"client_id":"`+a2+`"}`)}}, nil
	}
	rec := w.do(t, "POST", "/v1/trends/questions", w.token(t, w.a, auth.RoleBegeleider),
		map[string]string{"question": "Hoe gaat het met deze cliënt?", "client_id": a1})
	var q Question
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	reqs := w.fake.Requests()
	if rec.Code != 200 || len(reqs) != 3 || len(reqs[2].Tools) != 0 || len(reqs[1].Tools) != 5 {
		t.Fatalf("stapgrens: %d verzoeken, %s", len(reqs), rec.Body.String())
	}
	if len(q.ToolCalls) != 2 || q.ToolCalls[0].OK || !strings.Contains(q.ToolCalls[0].Error, "alleen over cliënt") {
		t.Fatalf("beperking tot één cliënt: %+v", q.ToolCalls)
	}
	if q.ClientID == nil || *q.ClientID != a1 || !strings.HasSuffix(*q.Answer, Disclaimer) {
		t.Fatalf("vraag: %+v", q)
	}
	if !strings.Contains(reqs[0].Messages[0].Content, "C-0001") {
		t.Fatal("de systeemprompt noemt de cliënt bij code")
	}
	// Cliënt van een andere organisatie: 404, geen modelaanroep.
	if rec := w.do(t, "POST", "/v1/trends/questions", w.token(t, w.a, auth.RoleAdmin),
		map[string]string{"question": "x", "client_id": w.b.clients["C-0101"]}); rec.Code != 404 {
		t.Fatalf("andere organisatie: %d", rec.Code)
	}
	if rec := w.do(t, "POST", "/v1/trends/questions", w.token(t, w.a, auth.RoleAdmin), map[string]string{"question": "  "}); rec.Code != 422 {
		t.Fatalf("lege vraag: %d", rec.Code)
	}
	if len(w.fake.Requests()) != 3 {
		t.Fatal("ongeldige vragen mogen het model niet aanroepen")
	}
}

func TestQuestionRateLimitAndUnavailable(t *testing.T) {
	w := newWorld(t)
	w.svc.QuestionLimiter = ai.NewLimiterPerHour(1, 1, func() time.Time { return testNow })
	w.fake.Handler = func(req ai.ChatRequest) (ai.ChatResponse, error) {
		return ai.ChatResponse{Content: "Er zijn geen cijfers. Dit zijn signalen, geen diagnose."}, nil
	}
	tok := w.token(t, w.a, auth.RoleAdmin)
	rec := w.do(t, "POST", "/v1/trends/questions", tok, map[string]string{"question": "Hoe vaak?"})
	var q Question
	_ = json.Unmarshal(rec.Body.Bytes(), &q)
	if rec.Code != 200 || strings.Count(*q.Answer, "geen diagnose") != 1 {
		t.Fatalf("geen dubbele disclaimer: %s", rec.Body.String())
	}
	rec = w.do(t, "POST", "/v1/trends/questions", tok, map[string]string{"question": "Nog een?"})
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("limiet: %d", rec.Code)
	}
	w.svc.QuestionLimiter = nil
	w.svc.LLM = ai.Unavailable{}
	if rec := w.do(t, "POST", "/v1/trends/questions", tok, map[string]string{"question": "En nu?"}); rec.Code != 503 {
		t.Fatalf("zonder AI: %d", rec.Code)
	}
}
