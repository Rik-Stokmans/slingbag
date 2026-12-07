package trends

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Opslag en analyse van patronen (de regels zelf staan in patterns_detect.go, de suggesties in
// patterns_suggest.go). Alles draait in een transactie met organisatiescope (RLS).
//
// Een analyse (AnalysePatterns) loopt zo:
//  1. In één transactie, met een advisory lock per organisatie (veilig met meer API-instanties):
//     samenvattingen en hulpvragen van het venster laden, namen eruit halen, per cliënt groeperen
//     en vergelijken met de opgeslagen patronen. Een groep die op een bestaand patroon lijkt werkt
//     dat patroon bij (aantallen, trend, voorbeelden); een nieuwe groep boven de drempel wordt een
//     nieuw patroon. Een patroon zonder groep telt 0 keer en heet "afgenomen".
//  2. Daarna, buiten die transactie, de suggesties voor nieuwe patronen (en voor patronen die nog
//     wachtten op budget). Een patroon wordt eerst geclaimd, zodat er nooit twee keer suggesties
//     komen.

// NewPatternDays: zo lang na het ontdekken heet een patroon "nieuw".
const NewPatternDays = 7

// EffectMinDays: zo veel dagen na "gedaan" is een vergelijking zinvol.
const EffectMinDays = 3

// Pattern is een patroon zoals de API het teruggeeft.
type Pattern struct {
	ID              string         `json:"id"`
	ClientID        string         `json:"client_id"`
	ClientCode      string         `json:"client_code"`
	ClientName      *string        `json:"client_name,omitempty"`
	Category        string         `json:"category"`
	Label           string         `json:"label"`
	Keywords        []string       `json:"keywords"`
	Occurrences     int            `json:"occurrences"`
	RecentCount     int            `json:"recent_count"`
	PreviousCount   int            `json:"previous_count"`
	Trend           string         `json:"trend"`
	Status          string         `json:"status"`
	IsNew           bool           `json:"is_new"`
	FirstSeenAt     time.Time      `json:"first_seen_at"`
	LastSeenAt      time.Time      `json:"last_seen_at"`
	DetectedAt      time.Time      `json:"detected_at"`
	AnalysedAt      time.Time      `json:"analysed_at"`
	Examples        []string       `json:"examples"`
	Sources         map[string]int `json:"sources"`
	WindowDays      int            `json:"window_days"`
	MinCount        int            `json:"min_count"`
	SuggestionState string         `json:"suggestion_state"`
	Suggestions     []Suggestion   `json:"suggestions"`

	stems []string
}

// Suggestion is een suggestie bij een patroon.
type Suggestion struct {
	ID        string            `json:"id"`
	PatternID string            `json:"pattern_id"`
	Kind      string            `json:"kind"`
	Text      string            `json:"text"`
	Source    string            `json:"source"`
	Status    string            `json:"status"`
	Note      *string           `json:"note"`
	DoneAt    *time.Time        `json:"done_at"`
	ActedBy   *string           `json:"acted_by"`
	ActedAt   *time.Time        `json:"acted_at"`
	CreatedAt time.Time         `json:"created_at"`
	Effect    *SuggestionEffect `json:"effect,omitempty"`
}

// SuggestionEffect vergelijkt hoe vaak het patroon voorkwam vóór en na "gedaan".
type SuggestionEffect struct {
	DoneAt     time.Time `json:"done_at"`
	PeriodDays int       `json:"period_days"` // lengte van de periode ervoor (het venster)
	Before     int       `json:"before"`      // keren in de periode vóór gedaan
	AfterDays  int       `json:"after_days"`  // dagen sinds gedaan (hooguit PeriodDays)
	After      int       `json:"after"`       // keren sinds gedaan
	Change     string    `json:"change"`      // minder, meer, gelijk of te_vroeg
}

// AnalysisResult is het resultaat van een analyse.
type AnalysisResult struct {
	Clients        int  `json:"analysed_clients"`
	New            int  `json:"new_patterns"`
	Updated        int  `json:"updated_patterns"`
	Decreased      int  `json:"decreased_patterns"`
	Suggestions    int  `json:"suggestions_created"`
	Pending        int  `json:"pending_suggestions"`
	BudgetExceeded bool `json:"budget_exceeded"`
}

// --- instellingen -------------------------------------------------------------------------------

// loadPatternConfig leest de drempels van de organisatie in scope (standaard als er niets is).
func loadPatternConfig(ctx context.Context, tx pgx.Tx) (PatternConfig, error) {
	cfg := DefaultPatternConfig
	err := tx.QueryRow(ctx, `SELECT min_count, window_days FROM pattern_settings WHERE org_id = app_current_org()`).
		Scan(&cfg.MinCount, &cfg.WindowDays)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPatternConfig, nil
	}
	return cfg, err
}

// --- gegevens laden ------------------------------------------------------------------------------

// loadPatternItems geeft per cliënt de samenvattingen en hulpvragen in [from, to), met bekende
// namen eruit. clientID leeg = alle actieve cliënten van de organisatie.
func loadPatternItems(ctx context.Context, tx pgx.Tx, clientID string, from, to time.Time) (map[string][]PatternItem, error) {
	names := map[string][]string{}
	rows, err := tx.Query(ctx, `SELECT id::text, display_name, coalesce(caretaker->>'naam', '') FROM clients
		WHERE archived_at IS NULL AND ($1::uuid IS NULL OR id = $1)`, nullable(clientID))
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, name, caretaker string
		if err := rows.Scan(&id, &name, &caretaker); err != nil {
			rows.Close()
			return nil, err
		}
		names[id] = []string{name, caretaker}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.Query(ctx, `
		SELECT s.client_id::text, s.started_at, s.category, s.summary, 'gesprek'
		FROM conversation_summaries s
		WHERE s.client_id IS NOT NULL AND s.summary <> '' AND s.started_at >= $1 AND s.started_at < $2
		  AND ($3::uuid IS NULL OR s.client_id = $3)
		UNION ALL
		SELECT h.client_id::text, h.requested_at, h.category, h.reason, 'hulpvraag'
		FROM help_requests h
		WHERE h.client_id IS NOT NULL AND h.requested_at >= $1 AND h.requested_at < $2
		  AND ($3::uuid IS NULL OR h.client_id = $3)
		ORDER BY 1, 2, 5, 4
		LIMIT 20000`, from, to, nullable(clientID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]PatternItem{}
	for rows.Next() {
		var client string
		var it PatternItem
		if err := rows.Scan(&client, &it.At, &it.Category, &it.Text, &it.Source); err != nil {
			return nil, err
		}
		n, ok := names[client]
		if !ok {
			continue // gearchiveerde cliënt
		}
		it.Text = ScrubNames(it.Text, n)
		out[client] = append(out[client], it)
	}
	return out, rows.Err()
}

type storedPattern struct {
	id, client, category, status, state string
	keywords                            []string
	occurrences                         int
}

func loadStoredPatterns(ctx context.Context, tx pgx.Tx, clientID string) (map[string][]storedPattern, error) {
	rows, err := tx.Query(ctx, `SELECT p.id::text, p.client_id::text, p.category, p.status, p.suggestion_state, p.keywords, p.occurrences
		FROM client_patterns p JOIN clients c ON c.id = p.client_id
		WHERE c.archived_at IS NULL AND ($1::uuid IS NULL OR p.client_id = $1)
		ORDER BY p.detected_at, p.id`, nullable(clientID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]storedPattern{}
	for rows.Next() {
		var p storedPattern
		if err := rows.Scan(&p.id, &p.client, &p.category, &p.status, &p.state, &p.keywords, &p.occurrences); err != nil {
			return nil, err
		}
		out[p.client] = append(out[p.client], p)
	}
	return out, rows.Err()
}

// bestStored zoekt het opgeslagen patroon dat het best bij een groep past (zelfde categorie,
// kernwoorden die overlappen). Bij gelijke overlap telt het patroon met de meeste keren, dan het
// oudste.
func bestStored(list []storedPattern, g TopicGroup, taken map[string]bool) *storedPattern {
	var best *storedPattern
	bestScore := 0.0
	gs := sliceSet(g.Keywords)
	for i := range list {
		p := &list[i]
		if taken[p.id] || p.category != g.Category {
			continue
		}
		score := keywordOverlap(gs, sliceSet(p.keywords))
		if score < PatternMatchThreshold {
			continue
		}
		if best == nil || score > bestScore || (score == bestScore && p.occurrences > best.occurrences) {
			best, bestScore = p, score
		}
	}
	return best
}

// --- analyse -------------------------------------------------------------------------------------

// detectPatterns is stap 1 van de analyse (binnen tx). Geeft de patronen die suggesties nodig hebben.
func detectPatterns(ctx context.Context, tx pgx.Tx, clientID string, now time.Time) (AnalysisResult, []string, error) {
	var res AnalysisResult
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('slingbag/patronen/' || app_current_org()::text, 0))`); err != nil {
		return res, nil, err
	}
	cfg, err := loadPatternConfig(ctx, tx)
	if err != nil {
		return res, nil, err
	}
	items, err := loadPatternItems(ctx, tx, clientID, now.AddDate(0, 0, -cfg.WindowDays), now)
	if err != nil {
		return res, nil, err
	}
	stored, err := loadStoredPatterns(ctx, tx, clientID)
	if err != nil {
		return res, nil, err
	}
	clients := map[string]bool{}
	for c := range items {
		clients[c] = true
	}
	for c := range stored {
		clients[c] = true
	}
	order := make([]string, 0, len(clients))
	for c := range clients {
		order = append(order, c)
	}
	sort.Strings(order)

	var toSuggest []string
	for _, c := range order {
		res.Clients++
		taken := map[string]bool{}
		for _, g := range GroupTopics(items[c], now, cfg) {
			status := PatternDecreased
			if g.IsPattern(cfg) {
				status = PatternActive
			}
			examples, _ := json.Marshal(g.Examples)
			sources, _ := json.Marshal(g.Sources)
			if p := bestStored(stored[c], g, taken); p != nil {
				taken[p.id] = true
				if _, err := tx.Exec(ctx, `UPDATE client_patterns SET occurrences = $2, recent_count = $3, previous_count = $4,
					trend = $5, status = $6, first_seen_at = least(first_seen_at, $7), last_seen_at = greatest(last_seen_at, $8),
					examples = $9, sources = $10, window_days = $11, min_count = $12, analysed_at = $13 WHERE id = $1`,
					p.id, g.Occurrences, g.Recent, g.Previous, g.Trend, status, g.FirstAt, g.LastAt, examples, sources,
					cfg.WindowDays, cfg.MinCount, now); err != nil {
					return res, nil, err
				}
				if status == PatternDecreased && p.status == PatternActive {
					res.Decreased++
				} else {
					res.Updated++
				}
				if status == PatternActive && (p.state == "nieuw" || p.state == "budget_bereikt" || p.state == "bezig") {
					toSuggest = append(toSuggest, p.id)
				}
				continue
			}
			if status != PatternActive {
				continue
			}
			var id string
			if err := tx.QueryRow(ctx, `INSERT INTO client_patterns (org_id, client_id, category, keywords, keyword_labels,
					occurrences, recent_count, previous_count, trend, status, first_seen_at, last_seen_at, examples, sources,
					window_days, min_count, suggestion_state, detected_at, analysed_at)
				VALUES (app_current_org(), $1, $2, $3, $4, $5, $6, $7, $8, 'actief', $9, $10, $11, $12, $13, $14, 'nieuw', $15, $15)
				RETURNING id::text`,
				c, g.Category, g.Keywords, g.Labels, g.Occurrences, g.Recent, g.Previous, g.Trend, g.FirstAt, g.LastAt,
				examples, sources, cfg.WindowDays, cfg.MinCount, now).Scan(&id); err != nil {
				return res, nil, err
			}
			res.New++
			toSuggest = append(toSuggest, id)
			// Ook een volgende groep die op dit nieuwe patroon lijkt, mag het niet dubbel maken.
			stored[c] = append(stored[c], storedPattern{id: id, client: c, category: g.Category, status: PatternActive,
				state: "nieuw", keywords: g.Keywords, occurrences: g.Occurrences})
			taken[id] = true
		}
		for _, p := range stored[c] {
			if taken[p.id] || (p.occurrences == 0 && p.status == PatternDecreased) {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE client_patterns SET occurrences = 0, recent_count = 0, previous_count = 0,
				trend = CASE WHEN occurrences > 0 THEN 'dalend' ELSE 'gelijk' END, status = 'afgenomen',
				window_days = $2, min_count = $3, analysed_at = $4 WHERE id = $1`, p.id, cfg.WindowDays, cfg.MinCount, now); err != nil {
				return res, nil, err
			}
			if p.status == PatternActive {
				res.Decreased++
			} else {
				res.Updated++
			}
		}
	}
	return res, toSuggest, nil
}

// AnalysePatterns zoekt patronen voor één cliënt (clientID) of de hele organisatie in scope, en
// maakt suggesties voor hooguit maxSuggest patronen (de rest volgt bij een volgende analyse).
func (s *Service) AnalysePatterns(ctx context.Context, scope db.Scope, clientID string, maxSuggest int) (AnalysisResult, error) {
	now := s.Now()
	var res AnalysisResult
	var toSuggest []string
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		var err error
		res, toSuggest, err = detectPatterns(ctx, tx, clientID, now)
		return err
	})
	if err != nil {
		return res, err
	}
	for i, id := range toSuggest {
		if i >= maxSuggest || ctx.Err() != nil {
			res.Pending += len(toSuggest) - i
			break
		}
		n, budget, err := s.generateSuggestions(ctx, scope, id)
		if err != nil {
			return res, err
		}
		res.Suggestions += n
		if budget {
			res.BudgetExceeded = true
			res.Pending += len(toSuggest) - i
			break // de rest wacht ook op budget
		}
	}
	return res, nil
}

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

// RunPatterns analyseert de patronen van alle actieve organisaties (planner). Gaat bij een fout
// in één organisatie door met de volgende.
func (s *Service) RunPatterns(ctx context.Context) (AnalysisResult, error) {
	var total AnalysisResult
	if s.DB == nil {
		return total, nil
	}
	var orgs []string
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM slingbag_active_org_ids() AS id`)
		if err != nil {
			return err
		}
		orgs, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return total, err
	}
	var errs []error
	for _, org := range orgs {
		if ctx.Err() != nil {
			return total, ctx.Err()
		}
		res, err := s.AnalysePatterns(ctx, systemScope(org), "", 20)
		if err != nil {
			s.Log.Warn("patronen analyseren mislukt", "org_id", org, "fout", err)
			errs = append(errs, err)
			continue
		}
		total.Clients += res.Clients
		total.New += res.New
		total.Updated += res.Updated
		total.Decreased += res.Decreased
		total.Suggestions += res.Suggestions
		total.Pending += res.Pending
		total.BudgetExceeded = total.BudgetExceeded || res.BudgetExceeded
	}
	return total, errors.Join(errs...)
}

// --- lezen ---------------------------------------------------------------------------------------

const patternColumns = `p.id::text, p.client_id::text, c.code, c.display_name, p.category, p.keywords, p.keyword_labels,
	p.occurrences, p.recent_count, p.previous_count, p.trend, p.status, p.first_seen_at, p.last_seen_at, p.detected_at,
	p.analysed_at, p.examples, p.sources, p.window_days, p.min_count, p.suggestion_state`

// listPatterns geeft de patronen met hun suggesties (nieuwste en drukste eerst). clientID leeg =
// de hele organisatie; status leeg = alle statussen. withName zet de weergavenaam erbij.
func listPatterns(ctx context.Context, tx pgx.Tx, clientID, status string, withName bool, now time.Time) ([]Pattern, error) {
	newSince := now.AddDate(0, 0, -NewPatternDays)
	rows, err := tx.Query(ctx, `SELECT `+patternColumns+`
		FROM client_patterns p JOIN clients c ON c.id = p.client_id
		WHERE c.archived_at IS NULL AND ($1::uuid IS NULL OR p.client_id = $1) AND ($2::text IS NULL OR p.status = $2)
		ORDER BY (p.detected_at >= $3) DESC, (p.status = 'actief') DESC, p.occurrences DESC, p.last_seen_at DESC, p.id
		LIMIT 200`, nullable(clientID), nullable(status), newSince)
	if err != nil {
		return nil, err
	}
	out := []Pattern{}
	index := map[string]int{}
	for rows.Next() {
		var p Pattern
		var name string
		var examples, sources []byte
		if err := rows.Scan(&p.ID, &p.ClientID, &p.ClientCode, &name, &p.Category, &p.stems, &p.Keywords,
			&p.Occurrences, &p.RecentCount, &p.PreviousCount, &p.Trend, &p.Status, &p.FirstSeenAt, &p.LastSeenAt,
			&p.DetectedAt, &p.AnalysedAt, &examples, &sources, &p.WindowDays, &p.MinCount, &p.SuggestionState); err != nil {
			rows.Close()
			return nil, err
		}
		if withName {
			p.ClientName = &name
		}
		p.Label = PatternLabel(p.Category, p.Keywords)
		p.IsNew = !p.DetectedAt.Before(newSince)
		p.Examples, p.Sources, p.Suggestions = []string{}, map[string]int{}, []Suggestion{}
		_ = json.Unmarshal(examples, &p.Examples)
		_ = json.Unmarshal(sources, &p.Sources)
		index[p.ID] = len(out)
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(out))
	for _, p := range out {
		ids = append(ids, p.ID)
	}
	rows, err = tx.Query(ctx, `SELECT `+suggestionColumns+` FROM pattern_suggestions s
		WHERE s.pattern_id = ANY($1::uuid[]) ORDER BY s.pattern_id, s.position`, ids)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		sg, err := scanSuggestion(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		i := index[sg.PatternID]
		out[i].Suggestions = append(out[i].Suggestions, sg)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := addEffects(ctx, tx, &out[i], now); err != nil {
			return nil, err
		}
	}
	return out, nil
}

const suggestionColumns = `s.id::text, s.pattern_id::text, s.kind, s.text, s.source, s.status, s.note, s.done_at,
	s.acted_by::text, s.acted_at, s.created_at`

func scanSuggestion(row pgx.Row) (Suggestion, error) {
	var sg Suggestion
	err := row.Scan(&sg.ID, &sg.PatternID, &sg.Kind, &sg.Text, &sg.Source, &sg.Status, &sg.Note, &sg.DoneAt,
		&sg.ActedBy, &sg.ActedAt, &sg.CreatedAt)
	return sg, err
}

// addEffects berekent voor elke suggestie met "gedaan" hoe vaak het patroon ervoor en erna voorkwam.
func addEffects(ctx context.Context, tx pgx.Tx, p *Pattern, now time.Time) error {
	var earliest *time.Time
	for _, sg := range p.Suggestions {
		if sg.DoneAt != nil && (earliest == nil || sg.DoneAt.Before(*earliest)) {
			earliest = sg.DoneAt
		}
	}
	if earliest == nil {
		return nil
	}
	items, err := loadPatternItems(ctx, tx, p.ClientID, earliest.AddDate(0, 0, -p.WindowDays), now)
	if err != nil {
		return err
	}
	for i := range p.Suggestions {
		if sg := &p.Suggestions[i]; sg.DoneAt != nil {
			e := ComputeEffect(items[p.ClientID], p.Category, p.stems, *sg.DoneAt, p.WindowDays, now)
			sg.Effect = &e
		}
	}
	return nil
}

// ComputeEffect vergelijkt de periode van windowDays vóór doneAt met de tijd erna (hooguit even
// lang, tot now). Change vergelijkt het aantal per dag; korter dan EffectMinDays is te_vroeg.
func ComputeEffect(items []PatternItem, category string, keywords []string, doneAt time.Time, windowDays int, now time.Time) SuggestionEffect {
	e := SuggestionEffect{DoneAt: doneAt, PeriodDays: windowDays}
	end := doneAt.AddDate(0, 0, windowDays)
	if now.Before(end) {
		end = now
	}
	if end.After(doneAt) {
		e.AfterDays = int(end.Sub(doneAt) / (24 * time.Hour))
	}
	e.Before = CountOccurrences(items, category, keywords, doneAt.AddDate(0, 0, -windowDays), doneAt)
	e.After = CountOccurrences(items, category, keywords, doneAt, end)
	switch {
	case e.AfterDays < EffectMinDays:
		e.Change = "te_vroeg"
	case e.After*windowDays < e.Before*e.AfterDays:
		e.Change = "minder"
	case e.After*windowDays > e.Before*e.AfterDays:
		e.Change = "meer"
	default:
		e.Change = "gelijk"
	}
	return e
}

// --- weekoverzicht -------------------------------------------------------------------------------

// DigestPattern is een nieuw patroon in een weekoverzicht.
type DigestPattern struct {
	PatternID   string `json:"pattern_id"`
	Label       string `json:"label"`
	Occurrences int    `json:"occurrences"`
	Trend       string `json:"trend"`
}

// DigestSuggestion is een openstaande suggestie in een weekoverzicht.
type DigestSuggestion struct {
	SuggestionID string `json:"suggestion_id"`
	PatternID    string `json:"pattern_id"`
	PatternLabel string `json:"pattern_label"`
	Text         string `json:"text"`
}

// digestPatterns geeft de patronen die in [from, to) ontdekt zijn en de openstaande suggesties bij
// actieve patronen van de cliënt. Vaste gegevens; ze gaan niet naar het model.
func digestPatterns(ctx context.Context, tx pgx.Tx, clientID string, from, to time.Time) ([]DigestPattern, []DigestSuggestion, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, category, keyword_labels, occurrences, trend FROM client_patterns
		WHERE client_id = $1 AND detected_at >= $2 AND detected_at < $3 ORDER BY occurrences DESC, detected_at, id LIMIT 10`,
		clientID, from, to)
	if err != nil {
		return nil, nil, err
	}
	newOnes := []DigestPattern{}
	for rows.Next() {
		var p DigestPattern
		var cat string
		var labels []string
		if err := rows.Scan(&p.PatternID, &cat, &labels, &p.Occurrences, &p.Trend); err != nil {
			rows.Close()
			return nil, nil, err
		}
		p.Label = PatternLabel(cat, labels)
		newOnes = append(newOnes, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows, err = tx.Query(ctx, `SELECT s.id::text, p.id::text, p.category, p.keyword_labels, s.text
		FROM pattern_suggestions s JOIN client_patterns p ON p.id = s.pattern_id
		WHERE s.client_id = $1 AND s.status = 'open' AND p.status = 'actief' AND s.created_at < $2
		ORDER BY p.occurrences DESC, p.id, s.position LIMIT 15`, clientID, to)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	open := []DigestSuggestion{}
	for rows.Next() {
		var sg DigestSuggestion
		var cat string
		var labels []string
		if err := rows.Scan(&sg.SuggestionID, &sg.PatternID, &cat, &labels, &sg.Text); err != nil {
			return nil, nil, err
		}
		sg.PatternLabel = PatternLabel(cat, labels)
		open = append(open, sg)
	}
	return newOnes, open, rows.Err()
}
