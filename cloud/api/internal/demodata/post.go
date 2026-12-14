package demodata

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/trends"
)

// clientID zoekt de cliënt bij een code.
func (g *gen) clientID(code string) string {
	for _, c := range g.clients {
		if c.code == code {
			return c.id
		}
	}
	return ""
}

// actOnSuggestions zet na de analyse van week k de suggesties op "gedaan" die het verhaal nodig
// heeft: de herinnering voor C-0006 en de sjabloonwijziging voor C-0003, allebei in week 5.
func (g *gen) actOnSuggestions(ctx context.Context, pool *pgxpool.Pool, scope db.Scope, k int) error {
	if k != 4 {
		return nil
	}
	done := []struct {
		code, kind, note string
		at               time.Time
	}{
		{"C-0006", "herinnering", "Herinnering met dag en datum in de planning gezet.", g.at(g.day(7*4), 10, 0)},
		{"C-0003", "activiteit", "Sjabloon aangepast: stap 2 is nu drie korte stappen.", g.at(g.day(7*4), 9, 5)},
	}
	return db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		for _, d := range done {
			if _, err := tx.Exec(ctx, `UPDATE pattern_suggestions SET status = 'gedaan', done_at = $3, acted_by = $4, acted_at = $3, note = $5
				WHERE id = (SELECT id FROM pattern_suggestions WHERE client_id = $1 AND kind = $2 AND status = 'open'
				            ORDER BY created_at, position LIMIT 1)`,
				g.clientID(d.code), d.kind, d.at, g.adminID, d.note); err != nil {
				return err
			}
		}
		return nil
	})
}

// fixDigestTimes zet de aanmaaktijd van elk weekoverzicht op de maandagochtend na die week.
func (g *gen) fixDigestTimes(ctx context.Context, pool *pgxpool.Pool, scope db.Scope) error {
	return db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE trend_digests SET created_at = (period_end + 1)::timestamp AT TIME ZONE 'Europe/Amsterdam' + interval '6 hours 5 minutes'`)
		return err
	})
}

func pct(a, b int) int {
	if b == 0 {
		return 0
	}
	return int(math.Round(float64(a) / float64(b) * 100))
}

func change(cur, prev int) int {
	if prev == 0 {
		return 0
	}
	return int(math.Round((float64(cur) - float64(prev)) / float64(prev) * 100))
}

type storedQ struct {
	client   string // code of leeg
	question string
	answer   string
	calls    []trends.ToolCallLog
}

// storeQuestions slaat de vragen met een vooraf berekend antwoord op (model "demo-analyse"). De
// cijfers komen uit dezelfde aggregaten als de rest van de trendomgeving, over de laatste vier weken.
func (g *gen) storeQuestions(ctx context.Context, pool *pgxpool.Pool, scope db.Scope, svc *trends.Service) (int, error) {
	to := g.now
	from4 := to.AddDate(0, 0, -28)
	prev4 := from4.AddDate(0, 0, -28)
	period := func(a, b time.Time) map[string]string {
		return map[string]string{"van": a.In(g.loc).Format("2006-01-02"), "tot_en_met": b.In(g.loc).Format("2006-01-02")}
	}
	call := func(tool string, args any) trends.ToolCallLog {
		return trends.ToolCallLog{Tool: tool, Arguments: args, OK: true}
	}
	var qs []storedQ
	err := db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		agg := svc.Agg
		// 1. Wie neemt het meest toe?
		counts, err := agg.ClientCounts(ctx, tx, trends.Filter{}, from4, to, 0)
		if err != nil {
			return err
		}
		sort.SliceStable(counts, func(i, j int) bool {
			return counts[i].HelpConversations-counts[i].Previous > counts[j].HelpConversations-counts[j].Previous
		})
		a := fmt.Sprintf("In de laatste vier weken (%s t/m %s) nam het aantal hulpknopgesprekken het sterkst toe bij", period(from4, to)["van"], period(from4, to)["tot_en_met"])
		for i, c := range counts {
			if i == 2 || c.HelpConversations <= c.Previous {
				break
			}
			sep := " "
			if i > 0 {
				sep = ", daarna bij "
			}
			a += fmt.Sprintf("%s%s: %d gesprekken tegen %d in de vier weken ervoor (%d procent meer)", sep, c.Code, c.HelpConversations, c.Previous, change(c.HelpConversations, c.Previous))
		}
		qs = append(qs, storedQ{question: "Bij welke cliënten neemt het gebruik van de hulpknop het meest toe?",
			answer: a + ". " + trends.Disclaimer,
			calls:  []trends.ToolCallLog{call(trends.ToolListClients, period(from4, to))}})

		// 2. Moment van de dag.
		tot, err := agg.Totals(ctx, tx, trends.Filter{}, from4, to)
		if err != nil {
			return err
		}
		parts := tot.DayParts()
		weekend := tot.ByWeekday[5] + tot.ByWeekday[6]
		qs = append(qs, storedQ{question: "Op welk moment van de dag wordt de hulpknop het meest gebruikt?",
			answer: fmt.Sprintf("Van de %d hulpknopgesprekken in de laatste vier weken waren er %d in de avond (%d procent), %d in de middag, %d in de ochtend en %d in de nacht. Op zaterdag en zondag samen waren het %d gesprekken (%d procent). De avonden zijn dus het drukst. %s",
				tot.HelpConversations, parts["avond"], pct(parts["avond"], tot.HelpConversations), parts["middag"], parts["ochtend"], parts["nacht"], weekend, pct(weekend, tot.HelpConversations), trends.Disclaimer),
			calls: []trends.ToolCallLog{call(trends.ToolClientTrend, map[string]any{"granularity": "week", "van": period(from4, to)["van"], "tot_en_met": period(from4, to)["tot_en_met"]})}})

		// 3. C-0001 in de avond.
		cur, err := agg.Totals(ctx, tx, trends.Filter{ClientID: g.clientID("C-0001")}, from4, to)
		if err != nil {
			return err
		}
		prev, err := agg.Totals(ctx, tx, trends.Filter{ClientID: g.clientID("C-0001")}, prev4, from4)
		if err != nil {
			return err
		}
		cp, pp := cur.DayParts(), prev.DayParts()
		qs = append(qs, storedQ{client: "C-0001", question: "Neemt het gebruik van de hulpknop in de avond toe?",
			answer: fmt.Sprintf("Ja. In de laatste vier weken kwamen %d van de %d gesprekken in de avond (%d procent), in de vier weken ervoor %d van de %d (%d procent). Het totaal steeg van %d naar %d gesprekken. Het gaat vooral om vragen naar gezelschap en naar de tijd of bedtijd; het aantal keren dat de begeleider werd ingeschakeld nam mee toe (%d tegen %d). %s",
				cp["avond"], cur.HelpConversations, pct(cp["avond"], cur.HelpConversations), pp["avond"], prev.HelpConversations, pct(pp["avond"], prev.HelpConversations),
				prev.HelpConversations, cur.HelpConversations, cur.ByOutcomeGroup["begeleider_nodig"], prev.ByOutcomeGroup["begeleider_nodig"], trends.Disclaimer),
			calls: []trends.ToolCallLog{call(trends.ToolComparePeriods, map[string]any{"periode_a": period(prev4, from4), "periode_b": period(from4, to)}), call(trends.ToolTopCategories, period(from4, to))}})

		// 4. C-0002 in het weekend.
		series, err := agg.SeriesBy(ctx, tx, trends.Filter{ClientID: g.clientID("C-0002")}, from4, to, trends.PerDay)
		if err != nil {
			return err
		}
		var invW, stW, invD, stD, helpW int
		for _, s := range series {
			d, err := time.Parse(trends.DateFormat, s.PeriodStart)
			if err != nil {
				return err
			}
			if d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
				invW, stW, helpW = invW+s.Invitations, stW+s.ActivitiesStarted, helpW+s.HelpConversations
			} else {
				invD, stD = invD+s.Invitations, stD+s.ActivitiesStarted
			}
		}
		qs = append(qs, storedQ{client: "C-0002", question: "Wordt de slingbag in het weekend vaker vergeten of laten liggen?",
			answer: fmt.Sprintf("Het lijkt erop. In het weekend leidden %d van de %d uitnodigingen voor de wandeling tot een gestarte activiteit (%d procent), doordeweeks %d van de %d (%d procent). In het weekend vroeg de cliënt %d keer hulp, meestal omdat zijn wandeltas niet te vinden was. Een vaste plek of een label met foto bij de tas kan helpen. %s",
				stW, invW, pct(stW, invW), stD, invD, pct(stD, invD), helpW, trends.Disclaimer),
			calls: []trends.ToolCallLog{call(trends.ToolClientTrend, map[string]any{"client_id": "C-0002", "granularity": "dag", "van": period(from4, to)["van"], "tot_en_met": period(from4, to)["tot_en_met"]}), call(trends.ToolRepeated, period(from4, to))}})

		// 5. C-0003 na de sjabloonwijziging.
		changeAt := g.at(g.day(7*4), 9, 0)
		before, err := agg.Totals(ctx, tx, trends.Filter{ClientID: g.clientID("C-0003")}, g.start, changeAt)
		if err != nil {
			return err
		}
		after, err := agg.Totals(ctx, tx, trends.Filter{ClientID: g.clientID("C-0003")}, changeAt, to)
		if err != nil {
			return err
		}
		wksAfter := math.Max(to.Sub(changeAt).Hours()/24/7, 1)
		rate := func(n int, w float64) string { return strings.Replace(fmt.Sprintf("%.1f", float64(n)/w), ".", ",", 1) }
		cr := func(s trends.Series) int {
			if s.CompletionRate == nil {
				return 0
			}
			return int(math.Round(*s.CompletionRate))
		}
		qs = append(qs, storedQ{client: "C-0003", question: "Heeft de aanpassing van de koffie-activiteit geholpen?",
			answer: fmt.Sprintf("Ja, het ziet er goed uit. Voor de aanpassing (vier weken) hielp een begeleider %s keer per week bij een stap, daarna %s keer per week. Het aandeel afgeronde activiteiten steeg van %d naar %d procent en het aantal keren niet verstaan of niet begrepen daalde van %d naar %d. De wijziging: stap 2 is opgesplitst in drie korte stappen. %s",
				rate(before.CaretakerHelp, 4), rate(after.CaretakerHelp, wksAfter), cr(before), cr(after), before.Misunderstandings, after.Misunderstandings, trends.Disclaimer),
			calls: []trends.ToolCallLog{call(trends.ToolComparePeriods, map[string]any{"client_id": "C-0003", "periode_a": period(g.start, changeAt.AddDate(0, 0, -1)), "periode_b": period(changeAt, to)})}})

		// 6. Herhaalde vragen.
		rep, err := agg.RepeatedQuestions(ctx, tx, trends.Filter{}, from4, to)
		if err != nil {
			return err
		}
		a = "De vragen die het vaakst terugkomen in de laatste vier weken:"
		for i, r := range rep {
			if i == 3 {
				break
			}
			a += fmt.Sprintf(" %d. \"%s\" (%d keer).", i+1, r.Text, r.Count)
		}
		qs = append(qs, storedQ{question: "Welke vragen komen het vaakst terug?", answer: a + " " + trends.Disclaimer,
			calls: []trends.ToolCallLog{call(trends.ToolRepeated, period(from4, to))}})
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(qs), db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		for i, q := range qs {
			calls, _ := json.Marshal(q.calls)
			var clientID any
			if q.client != "" {
				clientID = g.clientID(q.client)
			}
			created := g.now.Add(-time.Duration(len(qs)-i) * 27 * time.Hour)
			if _, err := tx.Exec(ctx, `INSERT INTO trend_questions (org_id, user_id, client_id, question, answer, tool_calls, model, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, g.orgID, g.adminID, clientID, q.question, q.answer, calls, trends.DemoModel, created); err != nil {
				return err
			}
		}
		return nil
	})
}
