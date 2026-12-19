package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
)

// pingPool is een db.Pool zonder PostgreSQL; alleen Ping doet iets.
type pingPool struct{ err error }

func (p pingPool) Begin(context.Context) (pgx.Tx, error)                   { return nil, p.err }
func (p pingPool) Query(context.Context, string, ...any) (pgx.Rows, error) { return nil, p.err }
func (p pingPool) QueryRow(context.Context, string, ...any) pgx.Row        { return nil }
func (p pingPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, p.err
}
func (p pingPool) Ping(context.Context) error { return p.err }

// TestReadyzWithFakePool: /readyz hangt alleen van db.Pool af, dus beide uitkomsten zijn zonder
// PostgreSQL te testen.
func TestReadyzWithFakePool(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{"database bereikbaar": {nil, http.StatusOK}, "database weg": {errors.New("weg"), http.StatusServiceUnavailable}} {
		t.Run(name, func(t *testing.T) {
			mux := http.NewServeMux()
			registerPlatform(mux, &app.Deps{Log: slog.New(slog.DiscardHandler), DB: pingPool{err: tc.err}})
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
			if rec.Code != tc.want {
				t.Fatalf("readyz: %d %s, verwacht %d", rec.Code, rec.Body, tc.want)
			}
		})
	}
}
