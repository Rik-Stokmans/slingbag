package trends

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Orkestratie van de patroonanalyse. Het patroon-bestand is verdeeld naar reden om te veranderen:
// patterns_types.go (typen), patterns_detect.go (vaste regels, geen database), patterns_store.go (SQL),
// patterns_analyse.go (dit bestand: de analyse en de planner), patterns_generate.go (suggesties
// maken, met het model), patterns_suggest.go (prompt en controle) en patterns_effect.go (effectmeting).
// Alles draait in een transactie met organisatiescope (RLS).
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
