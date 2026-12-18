package org_test

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// failingPool is een db.Pool zonder PostgreSQL: elke transactie mislukt en telt mee. Het laat zien
// dat een handler alleen van het db.Pool-contract afhangt (afhankelijkheidsomkering): de
// foutafhandeling van de handler is te testen zonder database.
type failingPool struct{ begins int }

var errFake = errors.New("nepdatabase: kapot")

func (p *failingPool) Begin(context.Context) (pgx.Tx, error) { p.begins++; return nil, errFake }
func (p *failingPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errFake
}
func (p *failingPool) QueryRow(context.Context, string, ...any) pgx.Row { return nil }
func (p *failingPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errFake
}
func (p *failingPool) Ping(context.Context) error { return errFake }

func TestHandlerWithFakeStore(t *testing.T) {
	pool := &failingPool{}
	dev := auth.NewDevIssuer("fake-geheim")
	logger := slog.New(slog.DiscardHandler)
	deps := &app.Deps{Log: logger, DB: pool, Auth: &auth.StaffAuthenticator{Dev: dev}, Dev: dev, Now: time.Now}
	mux := http.NewServeMux()
	org.Register(mux, deps)
	h := httpx.Chain(mux, httpx.RequestIDs(logger), httpx.Recover)

	tok, _, err := dev.Issue(auth.Identity{Kind: "staff", UserID: "11111111-1111-1111-1111-111111111111",
		OrgID: "22222222-2222-2222-2222-222222222222", Role: auth.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/v1/org", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if pool.begins != 1 {
		t.Fatalf("de handler hoort één transactie te openen via de nepdatabase, kreeg %d (status %d: %s)", pool.begins, rec.Code, rec.Body)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("een databasefout hoort een 500 te geven, kreeg %d: %s", rec.Code, rec.Body)
	}
}
