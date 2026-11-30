package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

func (w *world) addUsage(t *testing.T, org string, cost float64, at time.Time) {
	t.Helper()
	if _, err := w.db.Admin.Exec(context.Background(), `INSERT INTO ai_usage (org_id, purpose, model, cost_usd, created_at)
		VALUES ($1, 'trends_vraag', $2, $3, $4)`, org, ModelSonnet, cost, at); err != nil {
		t.Fatal(err)
	}
}

func (w *world) budgetStatus(t *testing.T, role string) BudgetStatus {
	t.Helper()
	rec := w.do(t, "GET", "/v1/ai/budget", w.staffToken(t, role), nil)
	if rec.Code != 200 {
		t.Fatalf("budget: %d %s", rec.Code, rec.Body.String())
	}
	var st BudgetStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

// Het maandbudget: telt alleen deze maand en deze organisatie, rekent om met USD_EUR_RATE en
// houdt de hulpknop nooit tegen (alleen een waarschuwing in de header).
func TestBudgetStatusAndHelpButtonNeverBlocked(t *testing.T) {
	w := newWorld(t)
	org2, _, _, _ := seed(t, w.db, "zorg-b")
	fixture, _ := os.ReadFile("testdata/memory.json")
	pcm := bytes.Repeat([]byte{1, 2}, 100)
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		switch r.URL.Path {
		case "/audio/speech":
			rw.Header().Set("Content-Type", "audio/pcm")
			_, _ = rw.Write(pcm)
		case "/audio/transcriptions":
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"text":"Hallo","usage":{"cost":0.0001}}`))
		default:
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write(fixture)
		}
	})
	admin := w.staffToken(t, auth.RoleAdmin)

	// Zonder budget: niets overschreden.
	if st := w.budgetStatus(t, auth.RoleAdmin); st.Exceeded || st.LimitEUR != nil || st.USDEURRate != 0.92 || len(st.Paused) != 0 {
		t.Fatalf("zonder budget: %+v", st)
	}
	if rec := w.do(t, "PUT", "/v1/ai/settings", admin, map[string]any{"monthly_budget_eur": 1}); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	now := time.Now()
	w.addUsage(t, w.org, 0.5, now)                                             // 0,46 euro
	w.addUsage(t, w.org, 100, MonthStart(now, w.svc.TimeZone).Add(-time.Hour)) // vorige maand: telt niet
	w.addUsage(t, org2, 100, now)                                              // andere organisatie: telt niet
	st := w.budgetStatus(t, auth.RoleAdmin)
	if st.Exceeded || st.SpentEUR == nil || *st.SpentEUR != 0.46 || *st.LimitEUR != 1 || st.Month != now.In(mustLoc(t)).Format("2006-01") {
		t.Fatalf("onder het budget: %+v", st)
	}
	chat := map[string]any{"messages": []map[string]any{{"role": "user", "content": "Hallo"}}, "stream": false}
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, chat); rec.Code != 200 || rec.Header().Get(BudgetHeader) != "" {
		t.Fatalf("onder het budget: %d, header %q", rec.Code, rec.Header().Get(BudgetHeader))
	}

	// Over het budget heen (0,46 + 0,6 * 0,92 > 1 euro).
	w.addUsage(t, w.org, 0.6, now)
	st = w.budgetStatus(t, auth.RoleAdmin)
	// 0,5 + 0,6 dollar plus het gesprek hierboven (0,0068 dollar), maal 0,92.
	if !st.Exceeded || *st.SpentEUR != 1.02 || len(st.Paused) != 2 || st.Message == "" || st.HelpButton == "" {
		t.Fatalf("over het budget: %+v", st)
	}
	// Andere medewerkers zien dat het budget bereikt is, maar niet de bedragen.
	if st := w.budgetStatus(t, auth.RoleBegeleider); !st.Exceeded || st.SpentEUR != nil || st.SpentUSD != nil {
		t.Fatalf("begeleider: %+v", st)
	}
	// De hulpknop werkt gewoon door, met een waarschuwing in de header.
	before := w.up.count()
	for _, c := range []struct {
		path string
		body any
	}{
		{"/v1/device/ai/chat", chat},
		{"/v1/device/ai/memory", map[string]any{"messages": []map[string]any{{"role": "user", "content": "Werk bij."}}}},
		{"/v1/device/ai/speech", map[string]any{"input": "Even nadenken."}},
		{"/v1/device/ai/transcribe", map[string]any{"input_audio": map[string]any{"data": base64.StdEncoding.EncodeToString(makeWAV(1)), "format": "wav"}}},
	} {
		rec := w.do(t, "POST", c.path, w.devToken, c.body)
		if rec.Code != 200 || rec.Header().Get(BudgetHeader) != BudgetExceededValue {
			t.Fatalf("%s over het budget: %d, header %q: %s", c.path, rec.Code, rec.Header().Get(BudgetHeader), rec.Body.String())
		}
	}
	if w.up.count() != before+4 {
		t.Fatal("de hulpknop moet ook over het budget naar de AI-dienst gaan")
	}

	// De omrekenkoers telt mee: met 0,5 is 1,10 dollar 0,55 euro, dus onder het budget.
	err := db.WithOrgTx(context.Background(), w.db.App, db.Scope{OrgID: w.org, Role: auth.RoleAdmin}, func(tx pgx.Tx) error {
		s, err := LoadSettings(context.Background(), tx, w.svc.Defaults)
		if err != nil {
			return err
		}
		st, err := CheckBudget(context.Background(), tx, s, 0.5, now, w.svc.TimeZone)
		if err != nil {
			return err
		}
		// Ruim 1,10 dollar (met de hulpknopaanroepen hierboven) maal 0,5.
		if st.Exceeded || *st.SpentEUR < 0.55 || *st.SpentEUR > 0.57 || st.USDEURRate != 0.5 {
			t.Errorf("met koers 0,5: %+v", st)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if e := BudgetError(st); e.Status != http.StatusPaymentRequired || e.Code != CodeBudget {
		t.Fatalf("budgetfout: %+v", e)
	}
}

// zdr_only bepaalt de aanbiedersregel; standaard aan, alleen een admin zet het uit, met audit.
func TestZDROnlySetting(t *testing.T) {
	w := newWorld(t)
	fixture, _ := os.ReadFile("testdata/memory.json")
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(fixture)
	})
	chat := map[string]any{"messages": []map[string]any{{"role": "user", "content": "Hallo"}}, "stream": false}
	provider := func() map[string]any {
		t.Helper()
		prov, _ := w.up.last(t).Body["provider"].(map[string]any)
		return prov
	}
	w.do(t, "POST", "/v1/device/ai/chat", w.devToken, chat)
	if p := provider(); p["zdr"] != true || p["data_collection"] != "deny" {
		t.Fatalf("standaard: %v", p)
	}
	if rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleBegeleider), map[string]any{"zdr_only": false}); rec.Code != 403 {
		t.Fatalf("begeleider zet zdr_only uit: %d", rec.Code)
	}
	rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"zdr_only": false})
	var s Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil || rec.Code != 200 || s.ZDROnly {
		t.Fatalf("uitzetten: %d %s", rec.Code, rec.Body.String())
	}
	w.do(t, "POST", "/v1/device/ai/chat", w.devToken, chat)
	if p := provider(); p["zdr"] != nil || p["data_collection"] != "deny" || len(p) != 1 {
		t.Fatalf("zdr_only uit (gesprek): %v", p)
	}
	w.do(t, "POST", "/v1/device/ai/memory", w.devToken, map[string]any{"messages": []map[string]any{{"role": "user", "content": "x"}}})
	if p := provider(); p["zdr"] != nil || p["data_collection"] != "deny" {
		t.Fatalf("zdr_only uit (geheugen): %v", p)
	}
	// Een andere wijziging laat zdr_only staan.
	w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"chat_model": ModelHaiku})
	w.do(t, "POST", "/v1/device/ai/chat", w.devToken, chat)
	if p := provider(); p["zdr"] != nil {
		t.Fatalf("na andere wijziging: %v", p)
	}
	w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"zdr_only": true})
	w.do(t, "POST", "/v1/device/ai/chat", w.devToken, chat)
	if p := provider(); p["zdr"] != true {
		t.Fatalf("weer aan: %v", p)
	}
	var off, on int
	if err := w.db.Admin.QueryRow(context.Background(), `SELECT count(*) FILTER (WHERE action = 'ai.zdr_only.uit'),
		count(*) FILTER (WHERE action = 'ai.zdr_only.aan') FROM audit_log WHERE actor_user_id = $1`, w.user).Scan(&off, &on); err != nil {
		t.Fatal(err)
	}
	if off != 1 || on != 1 {
		t.Fatalf("auditregels zdr_only: uit %d, aan %d", off, on)
	}
	// De aanbiedersregel zelf.
	if p := ProviderPolicy(true); p["zdr"] != true || p["data_collection"] != "deny" {
		t.Fatalf("ProviderPolicy(true): %v", p)
	}
	if p := ProviderPolicy(false); len(p) != 1 || p["data_collection"] != "deny" {
		t.Fatalf("ProviderPolicy(false): %v", p)
	}
}
