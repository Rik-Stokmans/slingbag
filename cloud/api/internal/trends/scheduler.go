package trends

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// De planner maakt na afloop van elke week automatisch een weekoverzicht voor elke cliënt bij
// wie die week iets gebeurd is. Hij draait in het API-proces. Met meer API-instanties is dat
// veilig: een overzicht wordt geclaimd met INSERT … ON CONFLICT DO NOTHING op
// (client_id, period_start), dus maar één instantie maakt het.

// RunScheduled maakt de ontbrekende weekoverzichten van de laatste volledige week (ten opzichte
// van now) en geeft het aantal gemaakte overzichten terug. Overzichten worden één voor één
// gemaakt, zodat er nooit een piek aan AI-aanroepen ontstaat.
func (s *Service) RunScheduled(ctx context.Context, now time.Time) (int, error) {
	if s.DB == nil {
		return 0, nil
	}
	monday := mondayOf(dateOf(now, s.Agg.Loc)).AddDate(0, 0, -7)
	from, to := weekRange(monday, s.Agg.Loc)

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
		return 0, err
	}
	made := 0
	for _, org := range orgs {
		if ctx.Err() != nil {
			return made, ctx.Err()
		}
		scope := systemScope(org)
		// Maandbudget op: geen automatische weekoverzichten voor deze organisatie (de beheerder
		// ziet de waarschuwing in de web-app). De hulpknop gaat gewoon door.
		if st, err := s.budgetStatus(ctx, scope); err != nil {
			return made, err
		} else if st.Exceeded {
			s.Log.Warn("AI-budget bereikt; geen automatische weekoverzichten", "org_id", org)
			continue
		}
		type job struct{ digest, client string }
		var jobs []job
		err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `
				SELECT c.id::text FROM clients c
				WHERE c.archived_at IS NULL
				  AND NOT EXISTS (SELECT 1 FROM trend_digests d WHERE d.client_id = c.id AND d.period_start = $1)
				  AND (EXISTS (SELECT 1 FROM conversation_summaries s WHERE s.client_id = c.id AND s.started_at >= $2 AND s.started_at < $3)
				       OR EXISTS (SELECT 1 FROM device_events e WHERE e.client_id = c.id AND e.ts >= $2 AND e.ts < $3))
				ORDER BY c.code`, monday, from, to)
			if err != nil {
				return err
			}
			clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}
			for _, c := range clients {
				id, claimed, err := claimDigest(ctx, tx, c, monday, false)
				if err != nil {
					return err
				}
				if claimed {
					jobs = append(jobs, job{digest: id, client: c})
				}
			}
			return nil
		})
		if err != nil {
			return made, err
		}
		for _, j := range jobs {
			if err := s.generateDigest(ctx, scope, j.digest, j.client, monday); err != nil {
				s.Log.Warn("weekoverzicht mislukt", "org_id", org, "client_id", j.client, "fout", err)
			}
			made++
		}
	}
	return made, nil
}

// StartScheduler start de planner op de achtergrond tot ctx klaar is. De eerste ronde is na
// initialDelay, daarna elke s.SchedulerInterval. Elke ronde werkt eerst de patronen bij
// (RunPatterns) en maakt daarna de ontbrekende weekoverzichten (RunScheduled).
func (s *Service) StartScheduler(ctx context.Context, initialDelay time.Duration) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		timer := time.NewTimer(initialDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			s.runPatternsInLoop(ctx)
			n, err := s.RunScheduled(ctx, s.Now())
			switch {
			case err != nil && ctx.Err() == nil:
				s.Log.Error("planner weekoverzichten", "fout", err)
			case n > 0:
				s.Log.Info("weekoverzichten gemaakt", "aantal", n)
			}
			timer.Reset(s.SchedulerInterval)
		}
	}()
}
