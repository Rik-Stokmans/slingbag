package trends

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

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
