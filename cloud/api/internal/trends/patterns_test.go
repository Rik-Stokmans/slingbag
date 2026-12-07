package trends

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Databasetests voor patronen en suggesties. testNow is maandag 30 november 2026, 12:00.

func (w *world) helpRequest(t *testing.T, o org, code, at, cat, reason string) {
	t.Helper()
	dev := o.devices[code]
	if _, err := w.db.Admin.Exec(context.Background(), `INSERT INTO help_requests (org_id, device_id, client_id, seq, requested_at,
		category, reason, urgent, outcome) VALUES ($1, $2, $3, $4, $5, $6, $7, false, 'begeleider_gemeld')`,
		o.id, dev, o.clients[code], w.nextSeq(dev), at, cat, reason); err != nil {
		t.Fatal(err)
	}
}

// seedPlates: drie keer "waar staan de borden" bij C-0001 van A, plus ruis en gegevens van B.
func (w *world) seedPlates(t *testing.T) {
	a := w.a
	w.helpRequest(t, a, "C-0001", "2026-11-19T18:00:00+01:00", "praktisch", "Mevrouw C-0001 vraagt waar de borden staan.")
	w.helpRequest(t, a, "C-0001", "2026-11-25T17:40:00+01:00", "praktisch", "Zoekt de borden in de keuken, bel 06-12345678.")
	w.helpRequest(t, a, "C-0001", "2026-11-29T17:55:00+01:00", "praktisch", "Waar staan de borden?")
	w.helpRequest(t, a, "C-0001", "2026-11-28T10:00:00+01:00", "praktisch", "Zoekt de bril.")
	w.helpRequest(t, a, "C-0002", "2026-11-28T10:00:00+01:00", "praktisch", "Waar staan de borden?")
	w.helpRequest(t, w.b, "C-0101", "2026-11-20T09:00:00+01:00", "praktisch", "Geheime hulpvraag B over de borden.")
	w.helpRequest(t, w.b, "C-0101", "2026-11-24T09:00:00+01:00", "praktisch", "Geheime hulpvraag B over de borden.")
	w.helpRequest(t, w.b, "C-0101", "2026-11-28T09:00:00+01:00", "praktisch", "Geheime hulpvraag B over de borden.")
}

const goodSuggestions = `{"suggesties":[
	{"soort":"label_foto","tekst":"Plak een foto van de borden op de kastdeur waar ze staan."},
	{"soort":"vaste_plek","tekst":"Zet de borden altijd op dezelfde plank op ooghoogte."}]}`

func suggestionHandler(content string) func(ai.ChatRequest) (ai.ChatResponse, error) {
	return func(req ai.ChatRequest) (ai.ChatResponse, error) {
		return ai.ChatResponse{Content: content, Usage: ai.Usage{InputTokens: 300, OutputTokens: 80, CostUSD: 0.002}}, nil
	}
}

func (w *world) clientPatterns(t *testing.T, o org, code, role string) PatternList {
	t.Helper()
	rec := w.do(t, "GET", "/v1/trends/clients/"+o.clients[code]+"/patterns", w.token(t, o, role), nil)
	if rec.Code != 200 {
		t.Fatalf("patronen %s: %d %s", code, rec.Code, rec.Body.String())
	}
	var out PatternList
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *world) analyse(t *testing.T, o org, role string, body map[string]string) (AnalysisResult, int) {
	t.Helper()
	if body == nil {
		body = map[string]string{}
	}
	rec := w.do(t, "POST", "/v1/trends/patterns/analyse", w.token(t, o, role), body)
	var res AnalysisResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return res, rec.Code
}

func (w *world) auditCount(t *testing.T, action string) int {
	t.Helper()
	var n int
	if err := w.db.Admin.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = $1`, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPatternsDetectSuggestAndFeedback(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	ctx := context.Background()
	w.fake.Handler = suggestionHandler(goodSuggestions)

	// Alleen-lezen mag niet analyseren.
	if _, code := w.analyse(t, w.a, auth.RoleReadOnly, nil); code != http.StatusForbidden {
		t.Fatalf("alleen_lezen analyseert: %d", code)
	}
	res, code := w.analyse(t, w.a, auth.RoleBegeleider, nil)
	if code != 200 || res.New != 1 || res.Suggestions != 2 || res.BudgetExceeded {
		t.Fatalf("analyse: %d %+v", code, res)
	}
	reqs := w.fake.Requests()
	if len(reqs) != 1 {
		t.Fatalf("modelaanroepen: %d", len(reqs))
	}
	// Vaste systeemprompt; tekst van het apparaat alleen afgebakend, zonder namen of nummers.
	sys, user := reqs[0].Messages[0].Content, reqs[0].Messages[1].Content
	if sys != suggestionPrompt || !strings.Contains(user, deviceTextOpen+"borden"+deviceTextClose) ||
		strings.Contains(user, "Mevrouw") || strings.Contains(user, "12345678") || strings.Contains(user, "Geheime") {
		t.Fatalf("prompt: %s", user)
	}

	list := w.clientPatterns(t, w.a, "C-0001", auth.RoleReadOnly)
	if len(list.Items) != 1 || list.Settings != DefaultPatternConfig {
		t.Fatalf("patronen: %+v", list)
	}
	p := list.Items[0]
	if p.Label != "Praktisch: borden" || p.Occurrences != 3 || p.Status != PatternActive || !p.IsNew || p.Trend != TrendRising ||
		p.RecentCount != 2 || p.PreviousCount != 1 || p.Sources[SourceHelpRequest] != 3 || p.ClientCode != "C-0001" || p.ClientName != nil {
		t.Fatalf("patroon: %+v", p)
	}
	for _, e := range p.Examples {
		if strings.Contains(e, "Mevrouw") || strings.Contains(e, "12345678") {
			t.Fatalf("voorbeeld niet opgeschoond: %q", e)
		}
	}
	if len(p.Suggestions) != 2 || p.Suggestions[0].Source != SuggestionFromAI || p.Suggestions[0].Kind != SuggestLabel ||
		p.Suggestions[0].Status != SuggestionOpen || p.SuggestionState != "klaar" {
		t.Fatalf("suggesties: %+v", p.Suggestions)
	}
	var usage int
	_ = w.db.Admin.QueryRow(ctx, `SELECT count(*) FROM ai_usage WHERE purpose = 'trends_suggestie' AND org_id = $1 AND client_id = $2`,
		w.a.id, w.a.clients["C-0001"]).Scan(&usage)
	if usage != 1 {
		t.Fatalf("kosten vastgelegd: %d", usage)
	}

	// Nog eens analyseren: niets nieuws, geen nieuwe modelaanroep.
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, nil); res.New != 0 || res.Suggestions != 0 || len(w.fake.Requests()) != 1 {
		t.Fatalf("tweede analyse: %+v", res)
	}

	// Reageren: alleen_lezen niet, begeleider wel.
	sid := p.Suggestions[0].ID
	feedback := func(role string, body map[string]any) (*Suggestion, int) {
		rec := w.do(t, "POST", "/v1/trends/suggestions/"+sid+"/feedback", w.token(t, w.a, role), body)
		var s Suggestion
		_ = json.Unmarshal(rec.Body.Bytes(), &s)
		return &s, rec.Code
	}
	if _, code := feedback(auth.RoleReadOnly, map[string]any{"status": "gedaan"}); code != http.StatusForbidden {
		t.Fatalf("alleen_lezen reageert: %d", code)
	}
	if _, code := feedback(auth.RoleBegeleider, map[string]any{"status": "misschien"}); code != http.StatusUnprocessableEntity {
		t.Fatalf("ongeldige status: %d", code)
	}
	if _, code := feedback(auth.RoleBegeleider, map[string]any{"status": "gedaan", "note": strings.Repeat("x", 501)}); code != http.StatusUnprocessableEntity {
		t.Fatalf("te lange notitie: %d", code)
	}
	s, code := feedback(auth.RoleBegeleider, map[string]any{"status": "gedaan", "note": "Foto op de kast geplakt."})
	if code != 200 || s.Status != SuggestionDone || s.DoneAt == nil || !s.DoneAt.Equal(testNow) || s.Note == nil ||
		*s.Note != "Foto op de kast geplakt." || s.ActedBy == nil || *s.ActedBy != w.a.user {
		t.Fatalf("gedaan: %d %+v", code, s)
	}
	if s.Effect == nil || s.Effect.Before != 3 || s.Effect.After != 0 || s.Effect.Change != "te_vroeg" || s.Effect.PeriodDays != 14 {
		t.Fatalf("effect: %+v", s.Effect)
	}
	// Nog eens gedaan (een dag later) houdt de eerste datum.
	w.svc.Now = func() time.Time { return testNow.Add(24 * time.Hour) }
	if s, _ := feedback(auth.RoleAdmin, map[string]any{"status": "gedaan"}); s.DoneAt == nil || !s.DoneAt.Equal(testNow) || s.Note != nil {
		t.Fatalf("tweede keer gedaan: %+v", s)
	}
	w.svc.Now = func() time.Time { return testNow }
	other := p.Suggestions[1].ID
	rec := w.do(t, "POST", "/v1/trends/suggestions/"+other+"/feedback", w.token(t, w.a, auth.RoleBegeleider), map[string]any{"status": "niet_nuttig"})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"status":"niet_nuttig"`) || !strings.Contains(rec.Body.String(), `"done_at":null`) {
		t.Fatalf("niet nuttig: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.do(t, "POST", "/v1/trends/suggestions/00000000-0000-4000-8000-000000000001/feedback", w.token(t, w.a, auth.RoleBegeleider),
		map[string]any{"status": "gedaan"}); rec.Code != 404 {
		t.Fatalf("onbekende suggestie: %d", rec.Code)
	}

	// Na drie weken: de vergelijking ervoor en erna.
	w.helpRequest(t, w.a, "C-0001", "2026-12-04T17:50:00+01:00", "praktisch", "Waar staan de borden?")
	w.svc.Now = func() time.Time { return testNow.AddDate(0, 0, 21) }
	list = w.clientPatterns(t, w.a, "C-0001", auth.RoleBegeleider)
	e := list.Items[0].Suggestions[0].Effect
	if e == nil || e.Before != 3 || e.After != 1 || e.AfterDays != 14 || e.Change != "minder" {
		t.Fatalf("effect na drie weken: %+v", e)
	}
	if list.Items[0].IsNew {
		t.Fatal("na drie weken is het patroon niet meer nieuw")
	}

	// Auditregels voor bekijken, analyseren en reageren.
	if w.auditCount(t, "client.patterns_viewed") != 2 || w.auditCount(t, "pattern.analysed") != 2 ||
		w.auditCount(t, "pattern_suggestion.feedback") != 3 {
		t.Fatalf("audit: %d %d %d", w.auditCount(t, "client.patterns_viewed"), w.auditCount(t, "pattern.analysed"),
			w.auditCount(t, "pattern_suggestion.feedback"))
	}
}

// Organisaties zien elkaars patronen en suggesties nooit, ook niet via de database.
func TestPatternsRLSIsolation(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	ctx := context.Background()
	w.fake.Handler = suggestionHandler(goodSuggestions)
	if _, code := w.analyse(t, w.a, auth.RoleAdmin, nil); code != 200 {
		t.Fatal(code)
	}
	aReqs := w.fake.Requests()
	if res, code := w.analyse(t, w.b, auth.RoleAdmin, nil); code != 200 || res.New != 1 {
		t.Fatalf("analyse B: %d %+v", code, res)
	}
	rec := w.do(t, "GET", "/v1/trends/patterns", w.token(t, w.b, auth.RoleAdmin), nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "C-0001") || !strings.Contains(rec.Body.String(), "C-0101") {
		t.Fatalf("overzicht B: %s", rec.Body.String())
	}
	var overview PatternList
	rec = w.do(t, "GET", "/v1/trends/patterns", w.token(t, w.a, auth.RoleReadOnly), nil)
	_ = json.Unmarshal(rec.Body.Bytes(), &overview)
	if len(overview.Items) != 1 || overview.Items[0].ClientName == nil || *overview.Items[0].ClientName != "Mevrouw C-0001" ||
		strings.Contains(rec.Body.String(), "Geheime") {
		t.Fatalf("overzicht A: %s", rec.Body.String())
	}
	if w.auditCount(t, "pattern.list_viewed") != 2 {
		t.Fatal("audit overzicht")
	}
	// Cliënt en suggestie van A bestaan niet voor B.
	if rec := w.do(t, "GET", "/v1/trends/clients/"+w.a.clients["C-0001"]+"/patterns", w.token(t, w.b, auth.RoleAdmin), nil); rec.Code != 404 {
		t.Fatalf("cliënt van A voor B: %d", rec.Code)
	}
	sid := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin).Items[0].Suggestions[0].ID
	if rec := w.do(t, "POST", "/v1/trends/suggestions/"+sid+"/feedback", w.token(t, w.b, auth.RoleAdmin), map[string]any{"status": "gedaan"}); rec.Code != 404 {
		t.Fatalf("suggestie van A voor B: %d", rec.Code)
	}
	// Onder RLS ziet de app-rol van B alleen de eigen rijen, ook in help_requests.
	err := db.WithOrgTx(ctx, w.svc.DB, systemScope(w.b.id), func(tx pgx.Tx) error {
		for table, want := range map[string]int{"client_patterns": 1, "pattern_suggestions": 2, "help_requests": 3} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil {
				return err
			}
			if n != want {
				t.Errorf("B ziet %d rijen in %s, verwacht %d", n, table, want)
			}
		}
		// Een patroon in A schrijven lukt niet.
		_, err := tx.Exec(ctx, `UPDATE pattern_suggestions SET status = 'gedaan', done_at = now() WHERE id = $1`, sid)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var status string
	_ = w.db.Admin.QueryRow(ctx, `SELECT status FROM pattern_suggestions WHERE id = $1`, sid).Scan(&status)
	if status != "open" {
		t.Fatal("B wijzigde een suggestie van A")
	}
	// Een prompt van A bevat nooit tekst van B.
	if len(aReqs) != 1 {
		t.Fatalf("modelverzoeken van A: %d", len(aReqs))
	}
	for _, r := range aReqs {
		for _, m := range r.Messages {
			if strings.Contains(m.Content, "Geheime") {
				t.Fatal("tekst van B in een modelverzoek")
			}
		}
	}
}

// Over het budget: wel het patroon, geen nieuwe suggesties en geen modelaanroep. Met budget weer
// beschikbaar komen de suggesties bij de volgende analyse.
func TestPatternsBudgetGate(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	ctx := context.Background()
	w.fake.Handler = suggestionHandler(goodSuggestions)
	if _, err := w.db.Admin.Exec(ctx, `INSERT INTO org_ai_settings (org_id, monthly_budget_eur) VALUES ($1, 1)`, w.a.id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Admin.Exec(ctx, `INSERT INTO ai_usage (org_id, purpose, model, cost_usd, created_at) VALUES ($1, 'trends_vraag', 'x/y', 2, $2)`,
		w.a.id, testNow); err != nil {
		t.Fatal(err)
	}
	res, code := w.analyse(t, w.a, auth.RoleAdmin, nil)
	if code != 200 || res.New != 1 || res.Suggestions != 0 || !res.BudgetExceeded || res.Pending != 1 {
		t.Fatalf("analyse over het budget: %d %+v", code, res)
	}
	if len(w.fake.Requests()) != 0 {
		t.Fatal("over het budget mag er geen modelaanroep zijn")
	}
	p := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin).Items[0]
	if len(p.Suggestions) != 0 || p.SuggestionState != "budget_bereikt" {
		t.Fatalf("patroon over het budget: %+v", p)
	}
	if _, err := w.db.Admin.Exec(ctx, `UPDATE org_ai_settings SET monthly_budget_eur = 10 WHERE org_id = $1`, w.a.id); err != nil {
		t.Fatal(err)
	}
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, nil); res.New != 0 || res.Suggestions != 2 || res.BudgetExceeded {
		t.Fatalf("analyse met budget: %+v", res)
	}
	if p := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin).Items[0]; len(p.Suggestions) != 2 || p.SuggestionState != "klaar" {
		t.Fatalf("na verhogen: %+v", p)
	}
}

// Zonder AI-dienst of met een onbruikbaar antwoord: de vaste suggesties per categorie. Medische
// onderwerpen gaan nooit naar het model.
func TestPatternsFallbackAndMedical(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	ctx := context.Background()
	w.svc.LLM = ai.Unavailable{}
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, map[string]string{"client_id": w.a.clients["C-0001"]}); res.New != 1 || res.Suggestions != 2 {
		t.Fatalf("zonder AI: %+v", res)
	}
	p := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin).Items[0]
	if p.Suggestions[0].Source != SuggestionFromRules ||
		p.Suggestions[0].Text != "Zet een label met een foto van borden op de kast of plek waar ze horen." {
		t.Fatalf("vaste suggesties: %+v", p.Suggestions)
	}
	var usage int
	_ = w.db.Admin.QueryRow(ctx, `SELECT count(*) FROM ai_usage WHERE purpose = 'trends_suggestie'`).Scan(&usage)
	if usage != 0 {
		t.Fatal("zonder AI-dienst zijn er geen kosten")
	}

	// Het model geeft alleen ongeldige suggesties (diagnose, medicijnen): vaste suggesties.
	w.svc.LLM = w.fake
	w.fake.Handler = suggestionHandler(`{"suggesties":[{"soort":"zorgteam","tekst":"Dit is een teken van dementie."},
		{"soort":"overig","tekst":"Geef haar een extra tablet voor de onrust."}]}`)
	w.helpRequest(t, w.a, "C-0002", "2026-11-20T10:00:00+01:00", "orientatie", "Vraagt welke dag het is.")
	w.helpRequest(t, w.a, "C-0002", "2026-11-24T10:00:00+01:00", "orientatie", "Vraagt welke dag het is.")
	w.helpRequest(t, w.a, "C-0002", "2026-11-27T10:00:00+01:00", "orientatie", "Vraagt welke dag het is.")
	// En een medisch onderwerp: pijn in de knie.
	for _, at := range []string{"2026-11-21T08:00:00+01:00", "2026-11-25T08:00:00+01:00", "2026-11-29T08:00:00+01:00"} {
		w.helpRequest(t, w.a, "C-0002", at, "gezondheid", "Heeft pijn in de knie.")
	}
	before := len(w.fake.Requests())
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, map[string]string{"client_id": w.a.clients["C-0002"]}); res.New != 2 {
		t.Fatalf("analyse C-0002: %+v", res)
	}
	if n := len(w.fake.Requests()) - before; n != 1 {
		t.Fatalf("modelaanroepen: %d (het medische patroon hoort er niet bij)", n)
	}
	for _, r := range w.fake.Requests()[before:] {
		if strings.Contains(r.Messages[1].Content, "knie") {
			t.Fatal("medisch onderwerp naar het model")
		}
	}
	got := map[string]Pattern{}
	for _, p := range w.clientPatterns(t, w.a, "C-0002", auth.RoleAdmin).Items {
		got[p.Category] = p
	}
	if o := got["orientatie"]; len(o.Suggestions) != 2 || o.Suggestions[0].Source != SuggestionFromRules || o.Suggestions[0].Kind != SuggestReminder {
		t.Fatalf("terugval bij ongeldige suggesties: %+v", o.Suggestions)
	}
	if g := got["gezondheid"]; len(g.Suggestions) != 1 || g.Suggestions[0].Text != MedicalSuggestionText || g.Suggestions[0].Kind != SuggestCareTeam {
		t.Fatalf("medisch: %+v", g.Suggestions)
	}
	// Het onbereikbare model geeft een fout: ook dan de vaste suggesties.
	w.fake.Handler = func(ai.ChatRequest) (ai.ChatResponse, error) { return ai.ChatResponse{}, errors.New("aanbieder kapot") }
	drafts, source, _ := w.svc.suggestionDrafts(ctx, systemScope(w.a.id), w.a.clients["C-0001"], "activiteit", []string{"koffie"}, nil, 3, 14)
	if source != SuggestionFromRules || len(drafts) != 2 || drafts[0].Kind != SuggestActivity {
		t.Fatalf("fout van het model: %s %+v", source, drafts)
	}
}

// Drempels per organisatie: alleen een admin stelt ze in; een strengere drempel maakt een patroon
// "afgenomen".
func TestPatternSettings(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	w.svc.LLM = ai.Unavailable{}
	if rec := w.do(t, "PUT", "/v1/trends/patterns/settings", w.token(t, w.a, auth.RoleBegeleider), map[string]int{"min_count": 4, "window_days": 14}); rec.Code != 403 {
		t.Fatalf("begeleider stelt drempels in: %d", rec.Code)
	}
	for _, bad := range []map[string]int{{"min_count": 1, "window_days": 14}, {"min_count": 3, "window_days": 91}} {
		if rec := w.do(t, "PUT", "/v1/trends/patterns/settings", w.token(t, w.a, auth.RoleAdmin), bad); rec.Code != 422 {
			t.Fatalf("ongeldige drempels %v: %d", bad, rec.Code)
		}
	}
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, nil); res.New != 1 {
		t.Fatalf("met standaard drempels: %+v", res)
	}
	if rec := w.do(t, "PUT", "/v1/trends/patterns/settings", w.token(t, w.a, auth.RoleAdmin), map[string]int{"min_count": 4, "window_days": 14}); rec.Code != 200 {
		t.Fatalf("drempels instellen: %d %s", rec.Code, rec.Body.String())
	}
	rec := w.do(t, "GET", "/v1/trends/patterns/settings", w.token(t, w.a, auth.RoleReadOnly), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"min_count":4`) {
		t.Fatalf("drempels lezen: %s", rec.Body.String())
	}
	// B houdt de standaard.
	if rec := w.do(t, "GET", "/v1/trends/patterns/settings", w.token(t, w.b, auth.RoleReadOnly), nil); !strings.Contains(rec.Body.String(), `"min_count":3`) {
		t.Fatalf("drempels van B: %s", rec.Body.String())
	}
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, nil); res.New != 0 || res.Decreased != 1 {
		t.Fatalf("met drempel 4: %+v", res)
	}
	list := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin)
	if list.Settings.MinCount != 4 || list.Items[0].Status != PatternDecreased || list.Items[0].Occurrences != 3 || list.Items[0].MinCount != 4 {
		t.Fatalf("na strengere drempel: %+v", list)
	}
	rec = w.do(t, "GET", "/v1/trends/patterns", w.token(t, w.a, auth.RoleAdmin), nil)
	if strings.Contains(rec.Body.String(), "borden") {
		t.Fatal("het overzicht toont standaard alleen actieve patronen")
	}
	rec = w.do(t, "GET", "/v1/trends/patterns?status=alle", w.token(t, w.a, auth.RoleAdmin), nil)
	if !strings.Contains(rec.Body.String(), "borden") {
		t.Fatal("status=alle toont ook afgenomen patronen")
	}
	if rec := w.do(t, "GET", "/v1/trends/patterns?status=raar", w.token(t, w.a, auth.RoleAdmin), nil); rec.Code != 422 {
		t.Fatalf("ongeldige status: %d", rec.Code)
	}
	if w.auditCount(t, "pattern_settings.updated") != 1 {
		t.Fatal("audit drempels")
	}
	// Zonder nieuwe hulpvragen zakt het patroon na het venster naar 0.
	w.svc.Now = func() time.Time { return testNow.AddDate(0, 0, 30) }
	if res, _ := w.analyse(t, w.a, auth.RoleAdmin, nil); res.New != 0 {
		t.Fatalf("na een maand: %+v", res)
	}
	p := w.clientPatterns(t, w.a, "C-0001", auth.RoleAdmin).Items[0]
	if p.Occurrences != 0 || p.Status != PatternDecreased || p.Trend != TrendFalling || !p.LastSeenAt.Equal(time.Date(2026, 11, 29, 16, 55, 0, 0, time.UTC)) {
		t.Fatalf("na een maand: %+v", p)
	}
}

// De planner analyseert alle organisaties; het weekoverzicht noemt nieuwe patronen en open
// suggesties (vaste gegevens, niet van het model).
func TestPatternsSchedulerAndDigest(t *testing.T) {
	w := newWorld(t)
	w.seedPlates(t)
	ctx := context.Background()
	w.fake.Handler = suggestionHandler(goodSuggestions)
	res, err := w.svc.RunPatterns(ctx)
	if err != nil || res.New != 2 || res.Suggestions != 4 {
		t.Fatalf("planner: %+v %v", res, err)
	}
	var sys int
	_ = w.db.Admin.QueryRow(ctx, `SELECT count(*) FROM ai_usage WHERE purpose = 'trends_suggestie' AND user_id IS NULL`).Scan(&sys)
	if sys != 2 {
		t.Fatalf("kosten van de planner: %d", sys)
	}
	// Weekoverzicht van deze week (het patroon is vandaag ontdekt).
	monday := mondayOf(dateOf(testNow, w.svc.Agg.Loc))
	content, _, err := w.svc.buildDigest(ctx, systemScope(w.a.id), w.a.clients["C-0001"], monday)
	if err != nil {
		t.Fatal(err)
	}
	if len(content.NieuwePatronen) != 1 || content.NieuwePatronen[0].Label != "Praktisch: borden" || content.NieuwePatronen[0].Occurrences != 3 ||
		len(content.OpenSuggesties) != 2 || content.OpenSuggesties[0].PatternLabel != "Praktisch: borden" {
		t.Fatalf("weekoverzicht: %+v %+v", content.NieuwePatronen, content.OpenSuggesties)
	}
	var d Digest
	content.toDigest(&d)
	if len(d.NewPatterns) != 1 || len(d.OpenSuggestions) != 2 {
		t.Fatalf("digest: %+v", d)
	}
	// Een suggestie gedaan: niet meer open in het overzicht.
	sid := content.OpenSuggesties[0].SuggestionID
	if rec := w.do(t, "POST", "/v1/trends/suggestions/"+sid+"/feedback", w.token(t, w.a, auth.RoleBegeleider), map[string]any{"status": "gedaan"}); rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	content, _, _ = w.svc.buildDigest(ctx, systemScope(w.a.id), w.a.clients["C-0001"], monday)
	if len(content.OpenSuggesties) != 1 {
		t.Fatalf("open suggesties na gedaan: %+v", content.OpenSuggesties)
	}
	// Vorige week: het patroon was toen nog niet ontdekt.
	content, _, _ = w.svc.buildDigest(ctx, systemScope(w.a.id), w.a.clients["C-0001"], monday.AddDate(0, 0, -7))
	if len(content.NieuwePatronen) != 0 {
		t.Fatalf("vorige week: %+v", content.NieuwePatronen)
	}
	// Een lege digest (status bezig) geeft lege lijsten, geen null.
	var empty Digest
	digestContent{}.toDigest(&empty)
	raw, _ := json.Marshal(empty)
	if !strings.Contains(string(raw), `"new_patterns":[]`) || !strings.Contains(string(raw), `"open_suggestions":[]`) {
		t.Fatalf("lege lijsten: %s", raw)
	}
}
