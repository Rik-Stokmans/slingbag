package trends

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// budgetStatus berekent de stand van het AI-maandbudget van de organisatie in scope.
func (s *Service) budgetStatus(ctx context.Context, scope db.Scope) (ai.BudgetStatus, error) {
	var st ai.BudgetStatus
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		settings, err := ai.LoadSettings(ctx, tx, s.AIDefaults)
		if err != nil {
			return err
		}
		st, err = ai.CheckBudget(ctx, tx, settings, s.USDEURRate, s.Now(), s.Agg.TZ)
		return err
	})
	return st, err
}

// requireBudget geeft een fout (402, met ai.ErrBudgetExceeded erin) als het maandbudget van de
// organisatie bereikt is. Aanroepen vóór elke modelaanroep van de vraagbox en de weekoverzichten;
// de hulpknop gebruikt dit nooit.
func (s *Service) requireBudget(ctx context.Context, scope db.Scope) error {
	st, err := s.budgetStatus(ctx, scope)
	if err != nil {
		return err
	}
	if st.Exceeded {
		return ai.BudgetError(st)
	}
	return nil
}
