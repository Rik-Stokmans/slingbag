// Command api is de Go-API van het slingbag-platform.
//
// Configuratie via omgevingsvariabelen (zie internal/platform/config en cloud/api/README.md).
// Stoppen met SIGINT of SIGTERM: lopende verzoeken krijgen SHUTDOWN_TIMEOUT om af te ronden.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	stdsync "sync"
	"syscall"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/clients"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/migrate"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/templates"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/trends"
	"github.com/Rik-Stokmans/slingbag/cloud/api/migrations"
)

// Version wordt bij het bouwen gezet: go build -ldflags "-X main.Version=0.1.0".
var Version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Getenv, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "api gestopt met fout:", err)
		os.Exit(1)
	}
}

func newLogger(cfg config.Config, out io.Writer) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == "text" {
		return slog.New(slog.NewTextHandler(out, opts))
	}
	return slog.New(slog.NewJSONHandler(out, opts))
}

// run start de API en blokkeert tot ctx klaar is.
func run(ctx context.Context, getenv func(string) string, out io.Writer) error {
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	log := newLogger(cfg, out).With("dienst", "slingbag-api", "versie", Version)
	slog.SetDefault(log)

	deps, cleanup, err := setup(ctx, cfg, log)
	if err != nil {
		return err
	}
	defer cleanup()

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           buildHandler(deps),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// Geen WriteTimeout: AI-streams en WebSockets duren langer. Handlers zetten zelf limieten.
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errCh := make(chan error, 1)
	go func() {
		log.Info("api luistert", "adres", cfg.HTTPAddr, "omgeving", cfg.Env)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("afsluiten", "timeout", cfg.ShutdownTTL.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTTL)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("netjes afsluiten mislukt: %w", err)
	}
	log.Info("afgesloten")
	return nil
}

// setup bouwt de afhankelijkheden: migraties, databasepool, sleutels en authenticatie.
func setup(ctx context.Context, cfg config.Config, log *slog.Logger) (*app.Deps, func(), error) {
	cleanup := func() {}
	signer, keys, err := app.LoadSigning(cfg, log)
	if err != nil {
		return nil, cleanup, err
	}
	d := &app.Deps{Config: cfg, Log: log, Signer: signer, Keys: keys, Now: time.Now}

	if cfg.MigrateURL != "" {
		owner, err := db.Connect(ctx, cfg.MigrateURL)
		if err != nil {
			return nil, cleanup, fmt.Errorf("migreren: %w", err)
		}
		applied, err := migrate.Up(ctx, owner, migrations.FS, log)
		owner.Close()
		if err != nil {
			return nil, cleanup, err
		}
		log.Info("migraties bijgewerkt", "nieuw", len(applied))
	}
	if cfg.DatabaseURL != "" {
		pool, err := db.Connect(ctx, cfg.DatabaseURL)
		if err != nil {
			return nil, cleanup, err
		}
		d.DB = pool
		d.Devices = auth.DBDeviceLookup{Pool: pool}
		cleanup = func() {
			// Eerst de achtergrondtaken stoppen (LISTEN-lus, hartslag, planner), dan de pool.
			trends.Release(d)
			live.Release(d)
			sync.Release(d)
			pool.Close()
		}
	} else {
		log.Warn("geen DATABASE_URL: de API draait zonder database (alleen health en sleutels)")
	}

	staff := &auth.StaffAuthenticator{}
	if d.DB != nil {
		staff.Memberships = auth.DBMemberships{Pool: d.DB}
	}
	if cfg.OIDCIssuer != "" {
		staff.OIDC = auth.NewOIDCVerifier(cfg.OIDCIssuer, cfg.OIDCAudience, cfg.OIDCJWKSURL)
		staff.OIDC.TrustEmailIssuers = cfg.OIDCTrustEmailIssuers
	}
	if cfg.IsDev() {
		d.Dev = auth.NewDevIssuer(cfg.DevTokenSecret)
		staff.Dev = d.Dev
		log.Warn("ontwikkel-login staat aan (API_ENV=" + cfg.Env + ")")
		if cfg.DemoPassword != "" {
			d.Dev.EnableDemo(cfg.DemoPassword)
			log.Info("demo-omgeving: inloggen alleen met het demowachtwoord als bestaande medewerker")
			if cfg.DemoSeed && d.DB != nil {
				if err := auth.SeedDemo(ctx, d.DB, log); err != nil {
					cleanup()
					return nil, func() {}, fmt.Errorf("demo-gegevens maken: %w", err)
				}
			}
		}
	}
	d.Auth = staff
	return d, cleanup, nil
}

// buildHandler zet alle routes op één mux en voegt de gedeelde middleware toe.
func buildHandler(d *app.Deps) http.Handler {
	return httpx.Chain(buildMux(d),
		httpx.RequestIDs(d.Log),
		httpx.Recover,
		httpx.AccessLog,
		httpx.CORS(d.Config.CORSOrigins),
	)
}

// buildMux registreert de routes van het platform en van alle domeinpakketten.
func buildMux(d *app.Deps) *http.ServeMux {
	mux := http.NewServeMux()
	registerPlatform(mux, d)
	auth.Register(mux, d.DB, d.Auth, d.Dev)

	// Domeinpakketten: elk registreert zijn eigen routes (zie cloud/README.md voor de eigenaren).
	org.Register(mux, d)
	templates.Register(mux, d)
	clients.Register(mux, d)
	devices.Register(mux, d)
	sync.Register(mux, d)
	live.Register(mux, d)
	trends.Register(mux, d)
	ai.Register(mux, d)
	wireClientChanges(d)
	return mux
}

var clientHookOnce stdsync.Once

// wireClientChanges koppelt internal/clients aan internal/sync: na elke vastgelegde wijziging
// die de Pi raakt, maakt sync zo nodig een nieuw instellingenpakket en meldt dat aan het
// apparaat. clients kent sync niet (geen importcyclus); de koppeling gebeurt hier, één keer per
// proces. sync.MarkDirty gebruikt de laatst geregistreerde sync-service.
func wireClientChanges(d *app.Deps) {
	if d.DB == nil {
		return
	}
	clientHookOnce.Do(func() {
		clients.OnChange(func(ctx context.Context, orgID, clientID string) {
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := sync.MarkDirty(ctx, clientID); err != nil {
				// Niet erg: het apparaat krijgt het pakket alsnog bij de volgende keer ophalen.
				slog.Default().Warn("nieuw instellingenpakket maken mislukt", "org", orgID, "fout", err)
			}
		})
	})
}

func registerPlatform(mux *http.ServeMux, d *app.Deps) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": Version})
	})
	mux.Handle("GET /readyz", httpx.Handle(func(w http.ResponseWriter, r *http.Request) error {
		if d.DB == nil {
			return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := d.DB.Ping(ctx); err != nil {
			e := httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "De database is niet bereikbaar.")
			e.Err = err
			return e
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return nil
	}))
	mux.HandleFunc("GET /v1/cloud-keys", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=300")
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"keys": d.PublicKeys()})
	})
}
