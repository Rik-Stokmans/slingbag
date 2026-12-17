// Package demodata vult de demo-organisatie "Demo Zorg" met verzonnen gegevens voor de trendomgeving:
// cliënten met slingbags en 8 weken gebruik waarin een paar duidelijke, uit te leggen patronen zitten.
//
// Gebruik via cmd/demoseed. Alleen de demo-organisatie (slug demo-zorg) wordt aangeraakt: elke
// query hangt aan haar org_id en draait in een transactie met organisatiescope (RLS).
//
// De gegevens zijn deterministisch (vaste seed per cliënt) en lopen tot "nu": het zijn de zeven
// volle weken vóór de huidige week plus de week tot nu toe. De patronen:
//
//   - C-0001 vraagt steeds vaker in de avond om gezelschap of de tijd (gespreksaantal loopt op van
//     ongeveer 3 naar ongeveer 17 per week, bijna alles na 18:00).
//   - C-0002 start in het weekend veel minder vaak aan de wandeling en zoekt dan zijn tas (de tas
//     blijft vaker liggen); doordeweeks gaat het goed.
//   - C-0003 loopt steeds vast bij stap 2 van "Koffie zetten"; na de aangepaste sjabloonversie
//     (nieuwe stappen, week 5) daalt de begeleiderhulp en stijgt het afrondpercentage.
//   - C-0004 is de rustige vergelijking: weinig gebruik, geen patroon.
//   - C-0005 meldt de laatste twee weken pijn aan de heup: patroon over gezondheid, met alleen de
//     vaste suggestie "bespreek dit met het zorgteam".
//   - C-0006 vroeg elke dag welke dag het is; na een herinnering in de planning (gedaan in week 5)
//     nam het sterk af.
//
// Wat de trendomgeving gebruikt: gesprekssamenvattingen, hulpvragen en logboekgebeurtenissen
// (uitnodiging, keuze, afgerond, gestopt, hulp_begeleider). Daaruit komen de aggregaten, de
// patronen met suggesties (de echte analyse, week voor week in de tijd teruggedraaid), de
// weekoverzichten (model "demo-analyse") en opgeslagen vragen met antwoord.
package demodata

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/trends"
)

// OrgSlug is de demo-organisatie; niets anders wordt ooit aangeraakt.
const OrgSlug = "demo-zorg"

// Options stuurt Run.
type Options struct {
	Reset bool         // wis eerst alle gegevens van de demo-organisatie (cliënten, apparaten, historie)
	Now   time.Time    // "nu"; leeg = time.Now()
	Log   *slog.Logger // leeg = slog.Default()
}

// Result vat samen wat er gedaan is.
type Result struct {
	Skipped      bool // de gegevens stonden er al
	Clients      int
	Events       int
	Summaries    int
	HelpRequests int
	Digests      int
	Questions    int
	Patterns     int
	Suggestions  int
}

// ErrNoDemoOrg betekent dat de demo-organisatie nog niet bestaat (de API maakt haar bij DEMO_SEED=1).
var ErrNoDemoOrg = errors.New("demodata: organisatie demo-zorg bestaat nog niet; start de API eerst met DEMO_SEED=1")

// Run vult de demo-organisatie. Zonder Reset en als de gegevens er al staan doet het niets.
// Met Reset worden eerst alle gegevens van alleen de demo-organisatie gewist en opnieuw opgebouwd
// (dat vraagt de eigenaarsrol van de database: wissen kan de API-rol niet).
func Run(ctx context.Context, pool *pgxpool.Pool, opt Options) (Result, error) {
	var res Result
	if opt.Log == nil {
		opt.Log = slog.Default()
	}
	if opt.Now.IsZero() {
		opt.Now = time.Now()
	}
	var orgID *string
	if err := pool.QueryRow(ctx, `SELECT slingbag_org_id_by_slug($1)::text`, OrgSlug).Scan(&orgID); err != nil {
		return res, err
	}
	if orgID == nil {
		return res, ErrNoDemoOrg
	}
	sys := db.Scope{OrgID: *orgID, Role: db.RoleSystem}
	var adminID string
	var done bool
	if err := db.WithOrgTx(ctx, pool, sys, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT user_id::text FROM memberships WHERE org_id = $1 AND role = 'admin' ORDER BY created_at LIMIT 1`,
			*orgID).Scan(&adminID); err != nil {
			return fmt.Errorf("geen beheerder in de demo-organisatie: %w", err)
		}
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM trend_digests WHERE model = $1)`, trends.DemoModel).Scan(&done)
	}); err != nil {
		return res, err
	}
	if done && !opt.Reset {
		res.Skipped = true
		return res, nil
	}
	scope := db.Scope{OrgID: *orgID, UserID: adminID, Role: "admin"}

	g := newGen(*orgID, adminID, opt)
	if err := db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		if err := wipe(ctx, tx, *orgID); err != nil {
			return err
		}
		return g.build(ctx, tx)
	}); err != nil {
		return res, fmt.Errorf("demo-gegevens maken: %w", err)
	}

	// Patronen en suggesties: de echte analyse, op de eerste dag van elke week uitgevoerd alsof de
	// planner toen draaide, en tot slot op "nu".
	clock := opt.Now
	svc := trends.NewDemoService(pool, func() time.Time { return clock }, opt.Log)
	for k := 1; k < g.weeks; k++ {
		clock = g.at(g.start.AddDate(0, 0, 7*k), 6, 0)
		if _, err := svc.AnalysePatterns(ctx, scope, "", 50); err != nil {
			return res, fmt.Errorf("patronen analyseren (week %d): %w", k, err)
		}
		if err := g.actOnSuggestions(ctx, pool, scope, k); err != nil {
			return res, err
		}
	}
	clock = opt.Now
	if _, err := svc.AnalysePatterns(ctx, scope, "", 50); err != nil {
		return res, fmt.Errorf("patronen analyseren: %w", err)
	}

	// Weekoverzichten van de volle weken, oudste eerst.
	for k := 0; k < g.weeks-1; k++ {
		monday := g.mondayDate(k)
		clock = g.at(g.start.AddDate(0, 0, 7*(k+1)), 6, 5)
		for _, c := range g.clients {
			if err := svc.MakeDigest(ctx, scope, c.id, monday); err != nil {
				return res, fmt.Errorf("weekoverzicht %s week %d: %w", c.code, k, err)
			}
			res.Digests++
		}
	}
	clock = opt.Now
	if err := g.fixDigestTimes(ctx, pool, scope); err != nil {
		return res, err
	}
	n, err := g.storeQuestions(ctx, pool, scope, svc)
	if err != nil {
		return res, fmt.Errorf("vragen opslaan: %w", err)
	}
	res.Questions = n

	res.Clients, res.Events, res.Summaries, res.HelpRequests = len(g.clients), g.nEvents, g.nSummaries, g.nHelp
	if err := db.WithOrgTx(ctx, pool, scope, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*)::int FROM client_patterns`).Scan(&res.Patterns); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*)::int FROM pattern_suggestions`).Scan(&res.Suggestions)
	}); err != nil {
		return res, err
	}
	return res, nil
}

// wipe verwijdert alle cliënt-, apparaat- en trendgegevens van één organisatie. Medewerkers,
// lidmaatschappen, de organisatie zelf en het auditlog blijven. Alles filtert op org_id.
func wipe(ctx context.Context, tx pgx.Tx, orgID string) error {
	stmts := []string{
		`DELETE FROM ai_usage WHERE org_id = $1`,
		`DELETE FROM trend_questions WHERE org_id = $1`,
		`DELETE FROM trend_digests WHERE org_id = $1`,
		`DELETE FROM pattern_suggestions WHERE org_id = $1`,
		`DELETE FROM client_patterns WHERE org_id = $1`,
		`DELETE FROM pairing_codes WHERE org_id = $1`,
		`DELETE FROM devices WHERE org_id = $1`, // cascade: gebeurtenissen, samenvattingen, hulpvragen, opdrachten
		`UPDATE memberships SET location_id = NULL WHERE org_id = $1`,
		`DELETE FROM clients WHERE org_id = $1`, // cascade: profielen, activiteiten, planning
		`DELETE FROM activity_templates WHERE org_id = $1`,
		`DELETE FROM locations WHERE org_id = $1`,
	}
	for _, q := range stmts {
		if _, err := tx.Exec(ctx, q, orgID); err != nil {
			return fmt.Errorf("opruimen (%.40s…): %w", q, err)
		}
	}
	return nil
}
