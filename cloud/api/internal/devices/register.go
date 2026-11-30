package devices

import (
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	stdsync "sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Options zijn de instellingen van dit pakket die niet in de gedeelde configuratie staan.
type Options struct {
	// PublicURL is api_base in het koppelantwoord (API_PUBLIC_URL); leeg = afgeleid van het verzoek.
	PublicURL string
	// TrustProxy: X-Forwarded-For en X-Forwarded-Proto vertrouwen (TRUST_PROXY_HEADERS=1).
	TrustProxy bool
	// ProxyHops is het aantal vertrouwde proxy's vóór de API (TRUSTED_PROXY_HOPS, standaard 1);
	// het IP-adres van de aanvrager is de zoveelste waarde van rechts in X-Forwarded-For.
	ProxyHops int
	// ClaimsPerMinute en AuthPerMinute begrenzen pogingen per IP-adres.
	ClaimsPerMinute, AuthPerMinute int
}

// OptionsFromEnv leest de opties uit de omgeving.
func OptionsFromEnv(getenv func(string) string) Options {
	hops := config.Int(getenv, "TRUSTED_PROXY_HOPS", 1)
	if hops < 1 {
		hops = 1
	}
	return Options{PublicURL: getenv("API_PUBLIC_URL"), TrustProxy: getenv("TRUST_PROXY_HEADERS") == "1",
		ProxyHops: hops, ClaimsPerMinute: 10, AuthPerMinute: 30}
}

type api struct {
	d       *app.Deps
	opts    Options
	hub     *live.Hub
	sync    *sync.Service
	claims  *limiter
	auths   *limiter
	nonceMu stdsync.Mutex
	nonces  map[string]time.Time // gebruikte uitdagingen tot ze verlopen (tegen herhalen)
}

// Register zet de routes van dit pakket op mux.
func Register(mux *http.ServeMux, d *app.Deps) {
	RegisterWith(mux, d, OptionsFromEnv(os.Getenv))
}

// RegisterWith is Register met expliciete opties (voor tests).
func RegisterWith(mux *http.ServeMux, d *app.Deps, opts Options) {
	if opts.ClaimsPerMinute <= 0 {
		opts.ClaimsPerMinute = 10
	}
	if opts.AuthPerMinute <= 0 {
		opts.AuthPerMinute = 30
	}
	a := &api{d: d, opts: opts, hub: live.HubFor(d), sync: sync.For(d),
		claims: newLimiter(opts.ClaimsPerMinute, opts.ClaimsPerMinute, d.Now),
		auths:  newLimiter(opts.AuthPerMinute, opts.AuthPerMinute, d.Now),
		nonces: map[string]time.Time{}}

	mux.Handle("POST /v1/clients/{clientId}/pairing-codes", d.Writer(a.createPairingCode))
	mux.Handle("POST /v1/pairing/claim", d.Public(a.claim))
	mux.Handle("POST /v1/device/auth/challenge", d.Public(a.challenge))
	mux.Handle("POST /v1/device/auth/token", d.Public(a.token))
	mux.Handle("GET /v1/devices", d.Staff(a.list))
	mux.Handle("GET /v1/devices/{deviceId}", d.Staff(a.get))
	mux.Handle("PATCH /v1/devices/{deviceId}", d.Writer(a.update))
	mux.Handle("POST /v1/devices/{deviceId}/revoke", d.Writer(a.revoke))
	mux.Handle("POST /v1/device/unpair", d.Device(a.unpair))
}

var (
	errNoDB           = httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
	errDeviceNotFound = httpx.NotFound("Dit apparaat bestaat niet.")
	errClientNotFound = httpx.NotFound("Deze cliënt bestaat niet.")
)

func (a *api) staffTx(r *http.Request, fn func(pgx.Tx) error) error {
	if a.d.DB == nil {
		return errNoDB
	}
	return db.WithOrgTx(r.Context(), a.d.DB, auth.MustFromContext(r.Context()).Scope(), fn)
}

func (a *api) rateLimited(w http.ResponseWriter, r *http.Request, l *limiter) error {
	ok, wait := l.allow(clientIP(r, a.opts.TrustProxy, a.opts.ProxyHops))
	if ok {
		return nil
	}
	w.Header().Set("Retry-After", itoa(wait))
	return httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited, "Te veel pogingen. Probeer het over een minuut opnieuw.")
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// audit schrijft een regel in het auditlog (alleen id's, geen geheimen).
func audit(r *http.Request, tx pgx.Tx, orgID string, userID, deviceID *string, action, entityID string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(r.Context(), `INSERT INTO audit_log (org_id, actor_user_id, actor_device_id, action, entity_type, entity_id, details, request_id)
		VALUES ($1, $2, $3, $4, 'device', $5, $6, $7)`, orgID, userID, deviceID, action, entityID, raw, httpx.RequestID(r.Context()))
	return err
}

func userPtr(id auth.Identity) *string {
	if id.UserID == "" {
		return nil
	}
	return &id.UserID
}
