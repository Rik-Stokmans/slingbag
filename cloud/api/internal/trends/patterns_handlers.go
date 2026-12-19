package trends

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	orgaudit "github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Routes van patronen en suggesties (zie Routes in handlers.go). Lezen mag elke medewerker;
// analyseren en reageren op een suggestie alleen admin en begeleider; de drempels instellen alleen
// een admin. Bekijken en reageren komen in het auditlog.

// PatternList is het antwoord van de lijsten met patronen.
type PatternList struct {
	Items    []Pattern     `json:"items"`
	Settings PatternConfig `json:"settings"`
}

var patternStatuses = []string{PatternActive, PatternDecreased, "alle"}

func statusParam(r *http.Request, def string) (string, error) {
	st := r.URL.Query().Get("status")
	if st == "" {
		st = def
	}
	if !slices.Contains(patternStatuses, st) {
		return "", httpx.Validation(map[string]string{"status": "Kies actief, afgenomen of alle."})
	}
	if st == "alle" {
		return "", nil
	}
	return st, nil
}

// clientPatterns is GET /v1/trends/clients/{clientId}/patterns.
func (s *Service) clientPatterns(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	clientID := r.PathValue("clientId")
	status, err := statusParam(r, "alle")
	if err != nil {
		return err
	}
	out := PatternList{}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		if err := requireClient(ctx, tx, clientID); err != nil {
			return err
		}
		var err error
		if out.Settings, err = loadPatternConfig(ctx, tx); err != nil {
			return err
		}
		if out.Items, err = listPatterns(ctx, tx, clientID, status, false, s.Now()); err != nil {
			return err
		}
		return orgaudit.Audit(ctx, tx, "client.patterns_viewed", "client", clientID, map[string]any{"count": len(out.Items)})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// orgPatterns is GET /v1/trends/patterns: alle patronen van de organisatie.
func (s *Service) orgPatterns(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	status, err := statusParam(r, PatternActive)
	if err != nil {
		return err
	}
	out := PatternList{}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		if out.Settings, err = loadPatternConfig(ctx, tx); err != nil {
			return err
		}
		if out.Items, err = listPatterns(ctx, tx, "", status, true, s.Now()); err != nil {
			return err
		}
		return orgaudit.Audit(ctx, tx, "pattern.list_viewed", "organisation", auth.MustFromContext(ctx).OrgID,
			map[string]any{"count": len(out.Items), "status": r.URL.Query().Get("status")})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// analysePatterns is POST /v1/trends/patterns/analyse: nu meteen analyseren (de planner doet het
// ook elk uur). Suggesties voor hooguit 10 patronen per keer.
func (s *Service) analysePatterns(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if s.DB == nil {
		return errNoDB()
	}
	var in struct {
		ClientID string `json:"client_id"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	if in.ClientID != "" {
		if err := s.withScope(ctx, func(tx pgx.Tx) error { return requireClient(ctx, tx, in.ClientID) }); err != nil {
			return err
		}
	}
	id := auth.MustFromContext(ctx)
	res, err := s.AnalysePatterns(ctx, id.Scope(), in.ClientID, 10)
	if err != nil {
		return err
	}
	entityType, entityID := "organisation", id.OrgID
	if in.ClientID != "" {
		entityType, entityID = "client", in.ClientID
	}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		return orgaudit.Audit(ctx, tx, "pattern.analysed", entityType, entityID, map[string]any{
			"nieuw": res.New, "bijgewerkt": res.Updated, "afgenomen": res.Decreased, "suggesties": res.Suggestions})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

// suggestionFeedback is POST /v1/trends/suggestions/{suggestionId}/feedback: gedaan of niet nuttig,
// met een optionele notitie. Bij gedaan wordt de datum vastgelegd (voor de vergelijking ervoor en
// erna); nog eens gedaan houdt de eerste datum.
func (s *Service) suggestionFeedback(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	sid := r.PathValue("suggestionId")
	if !validUUID(sid) {
		return httpx.NotFound("Deze suggestie bestaat niet.")
	}
	var in struct {
		Status string  `json:"status"`
		Note   *string `json:"note"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if in.Status != SuggestionDone && in.Status != SuggestionNotUseful {
		fields["status"] = "Kies gedaan of niet_nuttig."
	}
	var note any
	if in.Note != nil {
		n := strings.TrimSpace(*in.Note)
		if utf8.RuneCountInString(n) > 500 {
			fields["note"] = "Hooguit 500 tekens."
		}
		if n != "" {
			note = n
		}
	}
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	id := auth.MustFromContext(ctx)
	now := s.Now()
	var out Suggestion
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = scanSuggestion(tx.QueryRow(ctx, `UPDATE pattern_suggestions s SET status = $2::text, note = $3,
				done_at = CASE WHEN $2::text = 'gedaan' THEN coalesce(CASE WHEN s.status = 'gedaan' THEN s.done_at END, $4) END,
				acted_by = $5, acted_at = $4
			WHERE s.id = $1
			RETURNING `+suggestionColumns, sid, in.Status, note, now, nullable(id.UserID)))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Deze suggestie bestaat niet.")
		}
		if err != nil {
			return err
		}
		var clientID string
		if err := tx.QueryRow(ctx, `SELECT client_id::text FROM pattern_suggestions WHERE id = $1`, sid).Scan(&clientID); err != nil {
			return err
		}
		if out.DoneAt != nil {
			p := Pattern{ID: out.PatternID, ClientID: clientID, Suggestions: []Suggestion{out}}
			if err := tx.QueryRow(ctx, `SELECT category, keywords, window_days FROM client_patterns WHERE id = $1`, out.PatternID).
				Scan(&p.Category, &p.stems, &p.WindowDays); err != nil {
				return err
			}
			if err := addEffects(ctx, tx, &p, now); err != nil {
				return err
			}
			out = p.Suggestions[0]
		}
		return orgaudit.Audit(ctx, tx, "pattern_suggestion.feedback", "pattern_suggestion", sid, map[string]any{
			"status": in.Status, "pattern_id": out.PatternID, "client_id": clientID, "notitie": note != nil})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// getPatternSettings is GET /v1/trends/patterns/settings.
func (s *Service) getPatternSettings(w http.ResponseWriter, r *http.Request) error {
	var cfg PatternConfig
	err := s.withScope(r.Context(), func(tx pgx.Tx) error {
		var err error
		cfg, err = loadPatternConfig(r.Context(), tx)
		return err
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
	return nil
}

// putPatternSettings is PUT /v1/trends/patterns/settings (admin).
func (s *Service) putPatternSettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in PatternConfig
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	fields := map[string]string{}
	if in.MinCount < MinPatternCount || in.MinCount > MaxPatternCount {
		fields["min_count"] = "Kies 2 tot en met 20 keer."
	}
	if in.WindowDays < MinPatternWindow || in.WindowDays > MaxPatternWindow {
		fields["window_days"] = "Kies 7 tot en met 90 dagen."
	}
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	id := auth.MustFromContext(ctx)
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO pattern_settings (org_id, min_count, window_days, updated_by)
			VALUES (app_current_org(), $1, $2, $3)
			ON CONFLICT (org_id) DO UPDATE SET min_count = EXCLUDED.min_count, window_days = EXCLUDED.window_days,
				updated_by = EXCLUDED.updated_by`, in.MinCount, in.WindowDays, nullable(id.UserID)); err != nil {
			return err
		}
		return orgaudit.Audit(ctx, tx, "pattern_settings.updated", "organisation", id.OrgID,
			map[string]any{"min_count": in.MinCount, "window_days": in.WindowDays})
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, in)
	return nil
}

// runPatternsInLoop is de stap van de planner voor patronen (vóór de weekoverzichten, zodat die
// de nieuwste patronen noemen).
func (s *Service) runPatternsInLoop(ctx context.Context) {
	bg, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	res, err := s.RunPatterns(bg)
	switch {
	case err != nil && ctx.Err() == nil:
		s.Log.Error("planner patronen", "fout", err)
	case res.New > 0 || res.Suggestions > 0:
		s.Log.Info("patronen bijgewerkt", "nieuw", res.New, "suggesties", res.Suggestions)
	}
}
