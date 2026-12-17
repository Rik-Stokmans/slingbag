package trends

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Service is de trendomgeving: aggregaten, weekoverzichten en de vraagbox.
type Service struct {
	DB         db.Beginner // nil = geen database (alleen in dev zonder DATABASE_URL)
	LLM        ai.LLM      // OpenRouter of, in tests, ai.FakeLLM; DemoLLM in een demo zonder sleutel
	Demo       bool        // demo-analyse: geen live AI, opgeslagen antwoorden in de vraagbox (zie demo.go)
	AIDefaults ai.Settings // modellen als de organisatie geen eigen instellingen heeft
	USDEURRate float64     // omrekenkoers voor het maandbudget (USD_EUR_RATE)
	Agg        Aggregator
	Now        func() time.Time
	Log        *slog.Logger

	MaxToolSteps      int         // harde grens op het aantal modelaanroepen per vraag
	MaxCallsPerStep   int         // tool-aanroepen per modelantwoord
	QuestionLimiter   *ai.Limiter // per medewerker
	SchedulerInterval time.Duration
	SchedulerEnabled  bool

	wg sync.WaitGroup // achtergrondtaken (weekoverzichten), zodat tests kunnen wachten
}

// NewService bouwt de service uit de gedeelde afhankelijkheden en de omgeving:
//
//	REPORT_TIMEZONE             tijdzone voor dagen, uren en weken (standaard Europe/Amsterdam)
//	TRENDS_MAX_TOOL_STEPS       modelaanroepen per vraag in de vraagbox (standaard 6, hooguit 10)
//	TRENDS_QUESTIONS_PER_HOUR   vragen per medewerker per uur (standaard 30)
//	TRENDS_SCHEDULER            "uit" zet de planner van de weekoverzichten uit
//	TRENDS_SCHEDULER_INTERVAL   hoe vaak de planner kijkt (standaard 1h)
func NewService(d *app.Deps, getenv func(string) string) *Service {
	if getenv == nil {
		getenv = os.Getenv
	}
	tz := ai.TimeZoneFromEnv(getenv)
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
		tz = "UTC"
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	steps := config.Int(getenv, "TRENDS_MAX_TOOL_STEPS", 6)
	steps = max(1, min(steps, 10))
	interval := time.Hour
	if v, err := time.ParseDuration(strings.TrimSpace(getenv("TRENDS_SCHEDULER_INTERVAL"))); err == nil && v >= time.Minute {
		interval = v
	}
	// Demo-omgeving zonder OpenRouter-sleutel: vaste, opgeslagen analyses (label "demo-analyse").
	// Met een sleutel gebruikt de demo gewoon de echte AI.
	demo := d.Config.DemoPassword != "" && strings.TrimSpace(d.Config.OpenRouterKey) == ""
	llm := ai.NewLLM(d.Config.OpenRouterBaseURL, d.Config.OpenRouterKey)
	if demo {
		llm = DemoLLM{}
	}
	s := &Service{
		LLM:               llm,
		Demo:              demo,
		AIDefaults:        ai.DefaultSettings(d.Config),
		USDEURRate:        d.Config.USDEURRate,
		Agg:               Aggregator{TZ: tz, Loc: loc},
		Now:               now,
		Log:               d.Log,
		MaxToolSteps:      steps,
		MaxCallsPerStep:   5,
		QuestionLimiter:   ai.NewLimiterPerHour(config.Int(getenv, "TRENDS_QUESTIONS_PER_HOUR", 30), 5, now),
		SchedulerInterval: interval,
		SchedulerEnabled:  d.Config.Env != config.EnvTest && strings.TrimSpace(getenv("TRENDS_SCHEDULER")) != "uit",
	}
	if d.DB != nil {
		s.DB = d.DB
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
	return s
}

// Wait wacht tot alle lopende weekoverzichten klaar zijn (voor tests en netjes afsluiten).
func (s *Service) Wait() { s.wg.Wait() }

// systemScope is de scope voor taken zonder ingelogde medewerker (planner).
func systemScope(orgID string) db.Scope { return db.Scope{OrgID: orgID, Role: db.RoleSystem} }

// settings leest de AI-instellingen van de organisatie in scope.
func (s *Service) settings(ctx context.Context, scope db.Scope) (ai.Settings, error) {
	var out ai.Settings
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		var err error
		out, err = ai.LoadSettings(ctx, tx, s.AIDefaults)
		return err
	})
	return out, err
}

// recordUsage legt de kosten van een AI-aanroep vast (los van het verzoek, ook als dat stopt).
func (s *Service) recordUsage(ctx context.Context, scope db.Scope, r ai.UsageRecord) {
	if r.Model == DemoModel {
		return // demo-analyse kost niets en hoort niet in het gebruiksoverzicht
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	r.UserID = scope.UserID
	if err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error { return ai.RecordUsage(ctx, tx, r) }); err != nil {
		s.Log.Error("AI-kosten vastleggen mislukt", "fout", err, "doel", r.Purpose)
	}
}
