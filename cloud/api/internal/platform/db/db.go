// Package db maakt de databasepool en voert werk uit binnen een transactie met de juiste
// organisatiecontext, zodat Row-Level Security altijd geldt.
//
// Regel voor alle domeinpakketten: lees en schrijf gegevens van een organisatie ALLEEN via
// WithOrgTx (of WithDeviceTx). Zet daarnaast org_id expliciet in elke INSERT; RLS controleert dat.
package db

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Scope is de context waarin een transactie draait. OrgID is verplicht.
type Scope struct {
	OrgID  string
	UserID string // leeg bij apparaten en systeemtaken
	Role   string // admin, begeleider, alleen_lezen; "apparaat" of "systeem" voor niet-medewerkers
}

// Rollen voor niet-medewerkers.
const (
	RoleDevice = "apparaat"
	RoleSystem = "systeem"
)

// ErrNoOrg betekent dat er geen organisatie in de scope stond.
var ErrNoOrg = errors.New("db: geen organisatie in de scope")

// Connect maakt een pool en controleert de verbinding.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: ongeldige DATABASE_URL: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: geen verbinding: %w", err)
	}
	return pool, nil
}

// Beginner is wat WithOrgTx nodig heeft: een pool, een verbinding of een transactie.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Querier is wat een losse query buiten een scope-transactie nodig heeft (zoeken van lidmaatschappen,
// apparaatstatus). *pgxpool.Pool, pgx.Conn en pgx.Tx voldoen er alle drie aan.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// BeginQuerier is Beginner plus Querier: wat de inlogroutes nodig hebben.
type BeginQuerier interface {
	Beginner
	Querier
}

// Pool is de databasetoegang zoals Deps die aanbiedt: transacties met scope, losse queries en een
// gezondheidscheck. De echte *pgxpool.Pool voldoet eraan (zie de controle hieronder); een test kan
// een eigen implementatie meegeven. Pakketten die minder nodig hebben, vragen om Beginner of Querier.
type Pool interface {
	BeginQuerier
	Ping(ctx context.Context) error
}

var _ Pool = (*pgxpool.Pool)(nil)

// WithOrgTx voert fn uit in een transactie waarin app.org_id, app.user_id en app.role gezet
// zijn met set_config(…, true): dat is hetzelfde als SET LOCAL en verdwijnt na de transactie.
// Gaat fn fout (of panic), dan wordt de transactie teruggedraaid.
func WithOrgTx(ctx context.Context, db Beginner, s Scope, fn func(pgx.Tx) error) error {
	if s.OrgID == "" {
		return ErrNoOrg
	}
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`SELECT set_config('app.org_id', $1, true), set_config('app.user_id', $2, true), set_config('app.role', $3, true)`,
			s.OrgID, s.UserID, s.Role); err != nil {
			return fmt.Errorf("db: scope zetten: %w", err)
		}
		return fn(tx)
	})
}

// WithDeviceTx is WithOrgTx voor verzoeken van een apparaat.
func WithDeviceTx(ctx context.Context, db Beginner, orgID string, fn func(pgx.Tx) error) error {
	return WithOrgTx(ctx, db, Scope{OrgID: orgID, Role: RoleDevice}, fn)
}

// IsUniqueViolation meldt of err een schending van een UNIQUE-constraint is (bijv. dubbele seq).
func IsUniqueViolation(err error) bool { return hasCode(err, "23505") }

// IsForeignKeyViolation meldt of err een schending van een foreign key is.
func IsForeignKeyViolation(err error) bool { return hasCode(err, "23503") }

// IsCheckViolation meldt of err een schending van een CHECK-constraint is.
func IsCheckViolation(err error) bool { return hasCode(err, "23514") }

// IsRLSViolation meldt of een INSERT of UPDATE door Row-Level Security is geweigerd.
func IsRLSViolation(err error) bool { return hasCode(err, "42501") }

func hasCode(err error, code string) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == code
}
