package trends

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// generateSuggestions maakt de suggesties van één patroon. budget is true als het AI-budget op
// is (dan komen er geen suggesties en probeert een volgende analyse het opnieuw).
func (s *Service) generateSuggestions(ctx context.Context, scope db.Scope, patternID string) (int, bool, error) {
	now := s.Now()
	var clientID, category string
	var labels, examples []string
	var occurrences, windowDays int
	claimed := false
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		var raw []byte
		err := tx.QueryRow(ctx, `UPDATE client_patterns SET suggestion_state = 'bezig', suggestion_claimed_at = $2
			WHERE id = $1 AND status = 'actief'
			  AND (suggestion_state IN ('nieuw', 'budget_bereikt')
			       OR (suggestion_state = 'bezig' AND suggestion_claimed_at < $2::timestamptz - interval '15 minutes'))
			  AND NOT EXISTS (SELECT 1 FROM pattern_suggestions x WHERE x.pattern_id = $1)
			RETURNING client_id::text, category, keyword_labels, examples, occurrences, window_days`, patternID, now).
			Scan(&clientID, &category, &labels, &raw, &occurrences, &windowDays)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		claimed = true
		return json.Unmarshal(raw, &examples)
	})
	if err != nil || !claimed {
		return 0, false, err
	}
	setState := func(state string) error {
		return db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE client_patterns SET suggestion_state = $2 WHERE id = $1`, patternID, state)
			return err
		})
	}
	// Budget op: alleen het patroon, geen nieuwe suggesties.
	st, err := s.budgetStatus(ctx, scope)
	if err != nil {
		return 0, false, err
	}
	if st.Exceeded {
		return 0, true, setState("budget_bereikt")
	}
	drafts, source, model := s.suggestionDrafts(ctx, scope, clientID, category, labels, examples, occurrences, windowDays)
	err = db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		for i, d := range drafts {
			if _, err := tx.Exec(ctx, `INSERT INTO pattern_suggestions (org_id, pattern_id, client_id, position, kind, text, source, model, created_at)
				VALUES (app_current_org(), $1, $2, $3, $4, $5, $6, $7, $8)`,
				patternID, clientID, i+1, d.Kind, d.Text, source, nullable(model), now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE client_patterns SET suggestion_state = 'klaar' WHERE id = $1`, patternID)
		return err
	})
	if err != nil {
		return 0, false, err
	}
	return len(drafts), false, nil
}

// suggestionDrafts vraagt het model om suggesties en valt terug op de vaste regels. Medische
// onderwerpen gaan nooit naar het model.
func (s *Service) suggestionDrafts(ctx context.Context, scope db.Scope, clientID, category string, labels, examples []string,
	occurrences, windowDays int) ([]SuggestionDraft, string, string) {
	if IsMedicalTopic(category, labels) {
		return MedicalSuggestion(), SuggestionFromRules, ""
	}
	fallback := func(reason string, err error) ([]SuggestionDraft, string, string) {
		s.Log.Info("suggesties uit de vaste regels", "reden", reason, "fout", err, "org_id", scope.OrgID)
		return RuleSuggestions(category, labels), SuggestionFromRules, ""
	}
	settings, err := s.settings(ctx, scope)
	if err != nil {
		return fallback("instellingen", err)
	}
	input, err := suggestionInput(category, labels, examples, occurrences, windowDays)
	if err != nil {
		return fallback("invoer", err)
	}
	callCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rec := ai.UsageRecord{ClientID: clientID, Purpose: ai.PurposeTrendsSuggest, Model: settings.TrendsModel}
	start := time.Now()
	resp, err := s.LLM.Chat(callCtx, ai.ChatRequest{Model: settings.TrendsModel, MaxTokens: 600, JSON: true,
		Effort: settings.ReasoningEffort, AllowNonZDR: !settings.ZDROnly, Messages: []ai.Message{
			{Role: "system", Content: suggestionPrompt},
			{Role: "user", Content: string(input)},
		}})
	rec.Latency = time.Since(start)
	if err != nil {
		// Geen dienst (geen sleutel of geen verbinding): niets te boeken.
		if !errors.Is(err, ai.ErrUnavailable) {
			rec.Status = ai.StatusError
			s.recordUsage(ctx, scope, rec)
		}
		return fallback("model niet beschikbaar", err)
	}
	s.recordUsage(ctx, scope, rec.FromResponse(resp))
	drafts, _, err := ParseSuggestions(resp.Content)
	if err != nil || len(drafts) == 0 {
		return fallback("geen bruikbare suggesties", err)
	}
	return drafts, SuggestionFromAI, resp.Model
}
