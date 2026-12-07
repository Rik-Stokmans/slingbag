package ai

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Maandbudget voor AI per organisatie (org_ai_settings.monthly_budget_eur).
//
// Is het budget van deze maand op, dan stoppen alleen de vraagbox van de trendomgeving en de
// weekoverzichten (402); beheerders zien een waarschuwing (GET /v1/ai/budget). De hulpknop
// (gesprek, transcriptie, spraak, geheugen) wordt nooit door het budget tegengehouden: die
// antwoorden krijgen alleen de header BudgetHeader als waarschuwing.
//
// De kosten staan in dollars in ai_usage.cost_usd (zoals OpenRouter ze meldt) en worden met
// USD_EUR_RATE (standaard 0,92) omgerekend. De maand loopt in de tijdzone van REPORT_TIMEZONE.

// ErrBudgetExceeded: het maandbudget van de organisatie is bereikt.
var ErrBudgetExceeded = errors.New("ai: maandbudget voor AI bereikt")

// BudgetHeader staat op antwoorden van de hulpknop-gateway als het budget overschreden is.
const BudgetHeader = "X-Slingbag-Budget"

// BudgetExceededValue is de waarde van BudgetHeader bij een overschreden budget.
const BudgetExceededValue = "overschreden"

// CodeBudget is de foutcode bij 402.
const CodeBudget = "budget_bereikt"

// BudgetStatus is het antwoord van GET /v1/ai/budget.
type BudgetStatus struct {
	Month      string   `json:"month"`                 // "2026-11"
	SpentEUR   *float64 `json:"spent_eur"`             // alleen voor beheerders
	SpentUSD   *float64 `json:"spent_usd"`             // alleen voor beheerders
	LimitEUR   *float64 `json:"limit_eur"`             // null = geen budget ingesteld
	Exceeded   bool     `json:"exceeded"`              // budget bereikt: vraagbox en weekoverzichten staan stil
	USDEURRate float64  `json:"usd_eur_rate"`          // gebruikte omrekenkoers
	Message    string   `json:"message,omitempty"`     // waarschuwing voor de web-app
	Paused     []string `json:"paused_features"`       // wat stilstaat (leeg als het budget niet bereikt is)
	HelpButton string   `json:"help_button,omitempty"` // de hulpknop blijft altijd werken
}

// Functies die stilstaan als het budget bereikt is.
var budgetPaused = []string{"trends_vraag", "trends_overzicht", "trends_suggestie"}

// MonthStart geeft het begin van de maand van now in tijdzone tz.
func MonthStart(now time.Time, tz string) time.Time {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	t := now.In(loc)
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
}

// MonthSpendUSD telt de AI-kosten van de organisatie in de scope van tx sinds het begin van de maand.
func MonthSpendUSD(ctx context.Context, tx pgx.Tx, now time.Time, tz string) (float64, error) {
	var usd float64
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(cost_usd), 0)::float8 FROM ai_usage
		WHERE org_id = app_current_org() AND created_at >= $1`, MonthStart(now, tz)).Scan(&usd)
	return usd, err
}

// CheckBudget berekent de stand van het budget van de organisatie in de scope van tx.
// rate 0 = config.DefaultUSDEURRate.
func CheckBudget(ctx context.Context, tx pgx.Tx, settings Settings, rate float64, now time.Time, tz string) (BudgetStatus, error) {
	if rate <= 0 {
		rate = config.DefaultUSDEURRate
	}
	st := BudgetStatus{Month: MonthStart(now, tz).Format("2006-01"), LimitEUR: settings.MonthlyBudgetEUR, USDEURRate: rate,
		Paused: []string{}}
	usd, err := MonthSpendUSD(ctx, tx, now, tz)
	if err != nil {
		return st, err
	}
	eur := math.Round(usd*rate*100) / 100
	usd = math.Round(usd*10000) / 10000
	st.SpentEUR, st.SpentUSD = &eur, &usd
	if settings.MonthlyBudgetEUR != nil && usd*rate >= *settings.MonthlyBudgetEUR {
		st.Exceeded = true
		st.Paused = append(st.Paused, budgetPaused...)
		st.Message = budgetMessage(*settings.MonthlyBudgetEUR)
	}
	return st, nil
}

func formatEUR(v float64) string {
	return "€ " + strings.Replace(fmt.Sprintf("%.2f", v), ".", ",", 1)
}

func budgetMessage(limit float64) string {
	return "Het AI-budget van deze maand (" + formatEUR(limit) + ") is bereikt. De vraagbox, de automatische " +
		"weekoverzichten en nieuwe suggesties bij patronen staan stil tot volgende maand of tot een beheerder het budget verhoogt. De hulpknop blijft gewoon werken."
}

// BudgetError is het antwoord (402) als het budget bereikt is.
func BudgetError(st BudgetStatus) *httpx.Error {
	msg := st.Message
	if msg == "" && st.LimitEUR != nil {
		msg = budgetMessage(*st.LimitEUR)
	}
	e := httpx.NewError(http.StatusPaymentRequired, CodeBudget, msg)
	e.Err = ErrBudgetExceeded
	return e
}

// budgetFor berekent het budget van de organisatie van de ingelogde identiteit.
func (s *Service) budgetFor(ctx context.Context, settings Settings) (BudgetStatus, error) {
	var st BudgetStatus
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		st, err = CheckBudget(ctx, tx, settings, s.USDEURRate, s.Now(), s.TimeZone)
		return err
	})
	return st, err
}

// budgetWarning zet BudgetHeader als het budget overschreden is. Het verzoek gaat altijd door:
// de hulpknop wordt nooit door het budget tegengehouden.
func (s *Service) budgetWarning(ctx context.Context, w http.ResponseWriter, settings Settings) {
	if settings.MonthlyBudgetEUR == nil {
		return
	}
	st, err := s.budgetFor(ctx, settings)
	if err != nil {
		httpx.Logger(ctx).Warn("AI-budget controleren mislukt", "fout", err)
		return
	}
	if st.Exceeded {
		w.Header().Set(BudgetHeader, BudgetExceededValue)
	}
}

// budget is GET /v1/ai/budget: de stand van het maandbudget, voor de waarschuwing in de web-app.
// Alleen beheerders zien de bedragen; andere medewerkers zien of het budget bereikt is.
func (s *Service) budget(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	settings, err := s.settingsFor(ctx)
	if err != nil {
		return err
	}
	st, err := s.budgetFor(ctx, settings)
	if err != nil {
		return err
	}
	st.HelpButton = "De hulpknop wordt nooit door het budget tegengehouden."
	if !auth.MustFromContext(ctx).IsAdmin() {
		st.SpentEUR, st.SpentUSD = nil, nil
	}
	httpx.WriteJSON(w, http.StatusOK, st)
	return nil
}
