package demodata_test

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/demodata"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/trends"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func orgID(t *testing.T, d *testdb.DB, slug string) string {
	t.Helper()
	var id string
	if err := d.Admin.QueryRow(context.Background(), `SELECT id::text FROM organisations WHERE slug = $1`, slug).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func count(t *testing.T, d *testdb.DB, org, q string, args ...any) int {
	t.Helper()
	var n int
	err := db.WithOrgTx(context.Background(), d.App, db.Scope{OrgID: org, Role: db.RoleSystem}, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSeedIsIdempotentAndScoped(t *testing.T) {
	d := testdb.New(t)
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	if _, err := demodata.Run(ctx, d.Admin, demodata.Options{Log: log}); err != demodata.ErrNoDemoOrg {
		t.Fatalf("zonder demo-organisatie: %v", err)
	}
	if err := auth.SeedDemo(ctx, d.App, log); err != nil {
		t.Fatal(err)
	}
	// Een andere organisatie met een eigen cliënt: die mag nooit veranderen.
	if _, err := auth.DevLogin(ctx, d.App, auth.DevLoginRequest{Email: "x@example.org", Name: "X", OrgSlug: "andere-org", OrgName: "Andere Org", Role: auth.RoleAdmin}, "test"); err != nil {
		t.Fatal(err)
	}
	other := orgID(t, d, "andere-org")
	if _, err := d.Admin.Exec(ctx, `INSERT INTO clients (org_id, code, display_name) VALUES ($1, 'X-1', 'Andere cliënt')`, other); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC) // een maandag
	res, err := demodata.Run(ctx, d.Admin, demodata.Options{Now: now, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%+v", res)
	if res.Skipped || res.Clients != 6 || res.Summaries < 150 || res.Digests != 42 || res.Questions < 5 || res.Patterns < 5 || res.Suggestions < 5 {
		t.Fatalf("onverwacht resultaat: %+v", res)
	}
	demo := orgID(t, d, "demo-zorg")
	weeks := count(t, d, demo, `SELECT count(DISTINCT date_trunc('week', started_at))::int FROM conversation_summaries`)
	if weeks < 7 {
		t.Errorf("historie van %d weken, wil minstens 7", weeks)
	}
	checkPatterns(t, d, demo)
	if n := count(t, d, demo, `SELECT count(*)::int FROM pattern_suggestions s JOIN clients c ON c.id = s.client_id
		WHERE c.code IN ('C-0003', 'C-0006') AND s.status = 'gedaan'`); n != 2 {
		t.Errorf("verwacht 2 uitgevoerde suggesties, kreeg %d", n)
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM trend_digests WHERE model <> 'demo-analyse' OR status <> 'klaar'`); n != 0 {
		t.Errorf("%d weekoverzichten zonder demo-analyse of niet klaar", n)
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM trend_digests WHERE jsonb_array_length(content -> 'signalen') > 0`); n < 20 {
		t.Errorf("slechts %d weekoverzichten met signalen", n)
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM trend_digests WHERE coalesce((content ->> 'verworpen_signalen')::int, 0) > 0`); n != 0 {
		t.Errorf("%d weekoverzichten met verworpen uitspraken", n)
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM ai_usage`); n != 0 {
		t.Errorf("demo-analyse hoort niets te kosten, %d regels in ai_usage", n)
	}

	// De vraagbox in demo-modus geeft een opgeslagen antwoord, en een uitleg bij een onbekende vraag.
	svc := trends.NewDemoService(d.Admin, func() time.Time { return now }, log)
	scope := db.Scope{OrgID: demo, Role: "admin"}
	ans, err := svc.Ask(ctx, scope, "Wanneer op de dag gebruiken cliënten de hulpknop het meest?", "")
	if err != nil || ans.Model != trends.DemoModel || !strings.Contains(ans.Text, "avond") || len(ans.ToolCalls) == 0 {
		t.Errorf("vraag over het dagdeel: %+v %v", ans, err)
	}
	ans, err = svc.Ask(ctx, scope, "Wat is de hoofdstad van Frankrijk?", "")
	if err != nil || ans.Model != trends.DemoModel || !strings.Contains(ans.Text, "demo-analyse") || !strings.Contains(ans.Text, "Probeer bijvoorbeeld") {
		t.Errorf("onbekende vraag: %+v %v", ans, err)
	}
	// Opnieuw draaien verandert niets.
	before := count(t, d, demo, `SELECT count(*)::int FROM device_events`)
	again, err := demodata.Run(ctx, d.Admin, demodata.Options{Now: now, Log: log})
	if err != nil || !again.Skipped {
		t.Fatalf("tweede run: %+v %v", again, err)
	}
	if count(t, d, demo, `SELECT count(*)::int FROM device_events`) != before {
		t.Error("tweede run heeft gegevens toegevoegd")
	}
	// Reset bouwt opnieuw op, met dezelfde aantallen, en laat de andere organisatie ongemoeid.
	res2, err := demodata.Run(ctx, d.Admin, demodata.Options{Reset: true, Now: now, Log: log})
	if err != nil || res2.Skipped || res2.Events != res.Events || res2.Summaries != res.Summaries {
		t.Fatalf("reset: %+v %v", res2, err)
	}
	if n := count(t, d, other, `SELECT count(*)::int FROM clients`); n != 1 {
		t.Errorf("andere organisatie heeft %d cliënten, verwacht 1", n)
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM clients`); n != 6 {
		t.Errorf("na reset %d cliënten", n)
	}
}

func checkPatterns(t *testing.T, d *testdb.DB, demo string) {
	t.Helper()
	for _, c := range []struct{ code, category string }{
		{"C-0001", "gezelschap"}, {"C-0001", "orientatie"}, {"C-0002", "praktisch"}, {"C-0005", "gezondheid"},
	} {
		n := count(t, d, demo, `SELECT count(*)::int FROM client_patterns p JOIN clients c ON c.id = p.client_id
			WHERE c.code = $1 AND p.category = $2 AND p.status = 'actief'`, c.code, c.category)
		if n == 0 {
			t.Errorf("geen actief patroon %s bij %s", c.category, c.code)
		}
	}
	// De verbeteringen zijn afgenomen patronen.
	for _, code := range []string{"C-0003", "C-0006"} {
		n := count(t, d, demo, `SELECT count(*)::int FROM client_patterns p JOIN clients c ON c.id = p.client_id
			WHERE c.code = $1 AND p.status = 'afgenomen'`, code)
		if n == 0 {
			t.Errorf("geen afgenomen patroon bij %s", code)
		}
	}
	if n := count(t, d, demo, `SELECT count(*)::int FROM client_patterns p JOIN clients c ON c.id = p.client_id WHERE c.code = 'C-0004'`); n != 0 {
		t.Errorf("rustige cliënt C-0004 heeft %d patronen", n)
	}
}

// Op elk moment van de week moeten de verhaallijnen zichtbaar zijn.
func TestPatternsOnAnyWeekday(t *testing.T) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
	for _, now := range []time.Time{
		time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC),  // dinsdag ochtend
		time.Date(2026, 12, 19, 22, 0, 0, 0, time.UTC),  // zaterdag avond
		time.Date(2026, 12, 20, 23, 30, 0, 0, time.UTC), // zondag nacht
	} {
		t.Run(now.Weekday().String(), func(t *testing.T) {
			d := testdb.New(t)
			if err := auth.SeedDemo(context.Background(), d.App, log); err != nil {
				t.Fatal(err)
			}
			if _, err := demodata.Run(context.Background(), d.Admin, demodata.Options{Now: now, Log: log}); err != nil {
				t.Fatal(err)
			}
			checkPatterns(t, d, orgID(t, d, "demo-zorg"))
		})
	}
}
