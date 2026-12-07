package trends

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Routes zet de routes van de trendomgeving op mux.
func (s *Service) Routes(mux *http.ServeMux, d *app.Deps) {
	mux.Handle("GET /v1/trends/overview", d.Staff(s.overview))
	mux.Handle("GET /v1/trends/clients/{clientId}/aggregates", d.Staff(s.clientAggregates))
	mux.Handle("GET /v1/trends/clients/{clientId}/digests", d.Staff(s.listDigests))
	mux.Handle("POST /v1/trends/clients/{clientId}/digests", d.Writer(s.createDigest))
	mux.Handle("GET /v1/trends/digests/{digestId}", d.Staff(s.getDigest))
	mux.Handle("POST /v1/trends/questions", d.Staff(s.ask))
	mux.Handle("GET /v1/trends/questions", d.Staff(s.listQuestions))
	mux.Handle("GET /v1/trends/patterns", d.Staff(s.orgPatterns))
	mux.Handle("POST /v1/trends/patterns/analyse", d.Writer(s.analysePatterns))
	mux.Handle("GET /v1/trends/patterns/settings", d.Staff(s.getPatternSettings))
	mux.Handle("PUT /v1/trends/patterns/settings", d.Admin(s.putPatternSettings))
	mux.Handle("GET /v1/trends/clients/{clientId}/patterns", d.Staff(s.clientPatterns))
	mux.Handle("POST /v1/trends/suggestions/{suggestionId}/feedback", d.Writer(s.suggestionFeedback))
}

func errNoDB() *httpx.Error {
	return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
}

func (s *Service) withScope(ctx context.Context, fn func(pgx.Tx) error) error {
	if s.DB == nil {
		return errNoDB()
	}
	return db.WithOrgTx(ctx, s.DB, auth.MustFromContext(ctx).Scope(), fn)
}

var errClientNotFound = httpx.NotFound("Deze cliënt bestaat niet.")

// requireClient controleert dat de cliënt bij de organisatie hoort (onder RLS).
func requireClient(ctx context.Context, tx pgx.Tx, id string) error {
	if !validUUID(id) {
		return errClientNotFound
	}
	if _, err := clientCode(ctx, tx, id); errors.Is(err, pgx.ErrNoRows) {
		return errClientNotFound
	} else if err != nil {
		return err
	}
	return nil
}

// Overview is het antwoord van GET /v1/trends/overview.
type Overview struct {
	From              time.Time         `json:"from"`
	To                time.Time         `json:"to"`
	Totals            Series            `json:"totals"`
	PreviousTotals    Series            `json:"previous_totals"`
	Comparison        map[string]Change `json:"comparison"`
	Clients           []ClientCount     `json:"clients"`
	RepeatedQuestions []RepeatedGroup   `json:"repeated_questions"`
	CaretakerHelp     []StepHelp        `json:"caretaker_help_by_step"`
}

func (s *Service) overview(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	from, to, err := ai.ParseRange(r, s.Now(), 28*24*time.Hour, MaxRange)
	if err != nil {
		return err
	}
	f := Filter{LocationID: r.URL.Query().Get("location_id")}
	if f.LocationID != "" && !validUUID(f.LocationID) {
		return httpx.Validation(map[string]string{"location_id": "Ongeldige locatie."})
	}
	prevFrom := from.Add(-to.Sub(from))
	out := Overview{From: from, To: to}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		if out.Totals, err = s.Agg.Totals(ctx, tx, f, from, to); err != nil {
			return err
		}
		if out.PreviousTotals, err = s.Agg.Totals(ctx, tx, f, prevFrom, from); err != nil {
			return err
		}
		if out.Clients, err = s.Agg.ClientCounts(ctx, tx, f, from, to, 0); err != nil {
			return err
		}
		if out.RepeatedQuestions, err = s.Agg.RepeatedQuestions(ctx, tx, f, from, to); err != nil {
			return err
		}
		out.CaretakerHelp, err = s.Agg.CaretakerHelpBySteps(ctx, tx, f, from, to)
		return err
	})
	if err != nil {
		return err
	}
	out.Comparison = Compare(out.Totals, out.PreviousTotals)
	if len(out.RepeatedQuestions) > 20 {
		out.RepeatedQuestions = out.RepeatedQuestions[:20]
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// ClientAggregates is het antwoord van GET /v1/trends/clients/{clientId}/aggregates.
type ClientAggregates struct {
	ClientID          string            `json:"client_id"`
	Granularity       string            `json:"granularity"`
	From              time.Time         `json:"from"`
	To                time.Time         `json:"to"`
	Series            []Series          `json:"series"`
	Totals            Series            `json:"totals"`
	PreviousTotals    Series            `json:"previous_totals"`
	Comparison        map[string]Change `json:"comparison"`
	CaretakerHelp     []StepHelp        `json:"caretaker_help_by_step"`
	RepeatedQuestions []RepeatedGroup   `json:"repeated_questions"`
}

func (s *Service) clientAggregates(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	clientID := r.PathValue("clientId")
	gran := r.URL.Query().Get("granularity")
	if gran == "" {
		gran = PerDay
	}
	if gran != PerDay && gran != PerWeek {
		return httpx.Validation(map[string]string{"granularity": "Kies dag of week."})
	}
	from, to, err := ai.ParseRange(r, s.Now(), 28*24*time.Hour, MaxRange)
	if err != nil {
		return err
	}
	out := ClientAggregates{ClientID: clientID, Granularity: gran, From: from, To: to}
	f := Filter{ClientID: clientID}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		if err := requireClient(ctx, tx, clientID); err != nil {
			return err
		}
		var err error
		if out.Series, err = s.Agg.SeriesBy(ctx, tx, f, from, to, gran); err != nil {
			return err
		}
		if out.Totals, err = s.Agg.Totals(ctx, tx, f, from, to); err != nil {
			return err
		}
		if out.PreviousTotals, err = s.Agg.Totals(ctx, tx, f, from.Add(-to.Sub(from)), from); err != nil {
			return err
		}
		if out.CaretakerHelp, err = s.Agg.CaretakerHelpBySteps(ctx, tx, f, from, to); err != nil {
			return err
		}
		out.RepeatedQuestions, err = s.Agg.RepeatedQuestions(ctx, tx, f, from, to)
		return err
	})
	if err != nil {
		return err
	}
	out.Comparison = Compare(out.Totals, out.PreviousTotals)
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// --- weekoverzichten ------------------------------------------------------------------------------

const digestColumns = `id::text, client_id::text, period_start, period_end, status, model, content, created_at`

func scanDigest(row pgx.Row) (Digest, error) {
	var d Digest
	var start, end time.Time
	var content []byte
	if err := row.Scan(&d.ID, &d.ClientID, &start, &end, &d.Status, &d.Model, &content, &d.CreatedAt); err != nil {
		return d, err
	}
	d.PeriodStart, d.PeriodEnd = start.Format(DateFormat), end.Format(DateFormat)
	var c digestContent
	if len(content) > 0 {
		if err := json.Unmarshal(content, &c); err != nil {
			return d, err
		}
	}
	c.toDigest(&d)
	return d, nil
}

func (s *Service) listDigests(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	clientID := r.PathValue("clientId")
	items := []Digest{}
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		if err := requireClient(ctx, tx, clientID); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+digestColumns+` FROM trend_digests WHERE client_id = $1
			ORDER BY period_start DESC LIMIT 52`, clientID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDigest(rows)
			if err != nil {
				return err
			}
			items = append(items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (s *Service) getDigest(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := r.PathValue("digestId")
	if !validUUID(id) {
		return httpx.NotFound("Dit weekoverzicht bestaat niet.")
	}
	var d Digest
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		d, err = scanDigest(tx.QueryRow(ctx, `SELECT `+digestColumns+` FROM trend_digests WHERE id = $1`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Dit weekoverzicht bestaat niet.")
		}
		return err
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

// createDigest is POST /v1/trends/clients/{clientId}/digests: maakt het overzicht op de
// achtergrond en geeft meteen 202 met status "bezig".
func (s *Service) createDigest(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	clientID := r.PathValue("clientId")
	var in struct {
		PeriodStart string `json:"period_start"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	monday, err := parseDate(in.PeriodStart)
	switch {
	case err != nil:
		return httpx.Validation(map[string]string{"period_start": "Gebruik een datum als 2026-11-23."})
	case monday.Weekday() != time.Monday:
		return httpx.Validation(map[string]string{"period_start": "Een week begint op maandag."})
	case monday.After(mondayOf(dateOf(s.Now(), s.Agg.Loc))):
		return httpx.Validation(map[string]string{"period_start": "Deze week is nog niet begonnen."})
	}
	id := auth.MustFromContext(ctx)
	// Is het maandbudget op, dan meteen 402 (in plaats van een mislukt overzicht).
	if err := s.requireBudget(ctx, id.Scope()); err != nil {
		return err
	}
	var digestID string
	var claimed bool
	var d Digest
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		if err := requireClient(ctx, tx, clientID); err != nil {
			return err
		}
		var err error
		if digestID, claimed, err = claimDigest(ctx, tx, clientID, monday, true); err != nil {
			return err
		}
		d, err = scanDigest(tx.QueryRow(ctx, `SELECT `+digestColumns+` FROM trend_digests WHERE id = $1`, digestID))
		return err
	})
	if err != nil {
		return err
	}
	if claimed {
		scope := id.Scope()
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
			defer cancel()
			if err := s.generateDigest(bg, scope, digestID, clientID, monday); err != nil {
				s.Log.Warn("weekoverzicht mislukt", "org_id", scope.OrgID, "client_id", clientID, "fout", err)
			}
		}()
	}
	httpx.WriteJSON(w, http.StatusAccepted, d)
	return nil
}

// --- vraagbox ---------------------------------------------------------------------------------------

// Question is een vraag met antwoord zoals de API die teruggeeft.
type Question struct {
	ID        string        `json:"id"`
	Question  string        `json:"question"`
	Answer    *string       `json:"answer"`
	ClientID  *string       `json:"client_id"`
	ToolCalls []ToolCallLog `json:"tool_calls"`
	Model     *string       `json:"model"`
	CreatedAt time.Time     `json:"created_at"`
}

func (s *Service) ask(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if s.DB == nil {
		return errNoDB()
	}
	var in struct {
		Question string `json:"question"`
		ClientID string `json:"client_id"`
	}
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	in.Question = strings.TrimSpace(in.Question)
	if n := utf8.RuneCountInString(in.Question); n < 1 || n > 1000 {
		return httpx.Validation(map[string]string{"question": "Stel een vraag van 1 tot 1000 tekens."})
	}
	id := auth.MustFromContext(ctx)
	if in.ClientID != "" {
		if err := s.withScope(ctx, func(tx pgx.Tx) error { return requireClient(ctx, tx, in.ClientID) }); err != nil {
			return err
		}
	}
	if s.QuestionLimiter != nil {
		if ok, wait := s.QuestionLimiter.Allow("medewerker:" + id.OrgID + ":" + id.UserID); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait/time.Second)+1))
			return httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited,
				"Je hebt veel vragen achter elkaar gesteld. Probeer het over een paar minuten opnieuw.")
		}
	}
	ans, err := s.Ask(ctx, id.Scope(), in.Question, in.ClientID)
	if err != nil {
		if errors.Is(err, ai.ErrBudgetExceeded) {
			return err // 402 met uitleg (ai.BudgetError)
		}
		if errors.Is(err, ai.ErrUnavailable) {
			e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "De AI-dienst is nu niet beschikbaar.")
			e.Err = err
			return e
		}
		return err
	}
	calls, _ := json.Marshal(ans.ToolCalls)
	q := Question{Question: in.Question, Answer: &ans.Text, ToolCalls: ans.ToolCalls, Model: &ans.Model}
	if in.ClientID != "" {
		q.ClientID = &in.ClientID
	}
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO trend_questions (org_id, user_id, client_id, question, answer, tool_calls, model)
			VALUES (app_current_org(), $1, $2, $3, $4, $5, $6) RETURNING id::text, created_at`,
			nullable(id.UserID), nullable(in.ClientID), in.Question, ans.Text, calls, ans.Model).Scan(&q.ID, &q.CreatedAt)
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, q)
	return nil
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *Service) listQuestions(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return httpx.Validation(map[string]string{"limit": "Kies 1 tot 200."})
		}
		limit = n
	}
	items := []Question{}
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text, question, answer, client_id::text, tool_calls, model, created_at
			FROM trend_questions ORDER BY created_at DESC, id LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var q Question
			var calls []byte
			if err := rows.Scan(&q.ID, &q.Question, &q.Answer, &q.ClientID, &calls, &q.Model, &q.CreatedAt); err != nil {
				return err
			}
			q.ToolCalls = []ToolCallLog{}
			_ = json.Unmarshal(calls, &q.ToolCalls)
			items = append(items, q)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
