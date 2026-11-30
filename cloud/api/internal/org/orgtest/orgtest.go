// Package orgtest bouwt voor tests een complete API met de routes van auth, org, templates en
// clients op een wegwerp-PostgreSQL (testdb), met ontwikkel-login en een nep-OIDC-aanbieder.
//
// Gebruik in een testpakket (extern, bijv. package clients_test):
//
//	func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
//
//	func TestIets(t *testing.T) {
//		e := orgtest.New(t)
//		admin := e.Login("anna@example.org", "de-linde", "admin")
//		res := e.Do("GET", "/v1/org", admin, nil)
//	}
package orgtest

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/clients"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/templates"
)

// Issuer en Audience van de nep-OIDC-aanbieder.
const (
	Issuer   = "https://login.voorbeeld.test/tenant/v2.0"
	Audience = "api://slingbag-test"
)

// Env is een API met database voor één test.
type Env struct {
	t       *testing.T
	DB      *testdb.DB
	Handler http.Handler
	Logs    *SafeBuffer
	OIDC    *auth.OIDCVerifier // de nep-aanbieder; TrustEmailIssuers is in een test aan te passen
	oidcKey *rsa.PrivateKey
}

// User is een ingelogde medewerker.
type User struct {
	Token    string
	Identity auth.Identity
}

// SafeBuffer is een buffer die gelijktijdig beschreven kan worden (logs).
type SafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *SafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *SafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var (
	keyOnce sync.Once
	rsaKey  *rsa.PrivateKey
)

// New maakt een verse database en een API met alle routes van org, templates en clients.
// Alle verzoeken lopen via de app-rol, dus onder Row-Level Security.
func New(t *testing.T) *Env {
	t.Helper()
	d := testdb.New(t)
	keyOnce.Do(func() {
		var err error
		if rsaKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
			panic(err)
		}
	})
	e := &Env{t: t, DB: d, Logs: &SafeBuffer{}, oidcKey: rsaKey}

	jwks := map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "test1", "use": "sig",
		"n": b64(rsaKey.N.Bytes()), "e": b64(big.NewInt(int64(rsaKey.E)).Bytes())}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(srv.Close)

	logger := slog.New(slog.NewJSONHandler(e.Logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dev := auth.NewDevIssuer("orgtest-geheim")
	e.OIDC = auth.NewOIDCVerifier(Issuer, Audience, srv.URL)
	authn := &auth.StaffAuthenticator{
		OIDC:        e.OIDC,
		Dev:         dev,
		Memberships: auth.DBMemberships{Pool: d.App},
	}
	deps := &app.Deps{Log: logger, DB: d.App, Auth: authn, Dev: dev, Now: time.Now}
	mux := http.NewServeMux()
	auth.Register(mux, d.App, authn, dev)
	org.Register(mux, deps)
	templates.Register(mux, deps)
	clients.Register(mux, deps)
	e.Handler = httpx.Chain(mux, httpx.RequestIDs(logger), httpx.Recover, httpx.AccessLog)
	return e
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// Login logt in met de ontwikkel-login (maakt zo nodig organisatie, medewerker en lidmaatschap).
func (e *Env) Login(email, orgSlug, role string) User {
	e.t.Helper()
	res := e.Do("POST", "/v1/auth/dev/login", User{}, auth.DevLoginRequest{Email: email, OrgSlug: orgSlug, Role: role})
	res.Expect(e.t, http.StatusOK)
	var out auth.DevLoginResponse
	res.Decode(e.t, &out)
	return User{Token: out.Token, Identity: out.Identity}
}

// OIDCToken maakt een geldig OIDC-token van de nep-aanbieder, met email_verified=true
// (mutate kan dat aanpassen of weghalen).
func (e *Env) OIDCToken(subject, email string, mutate func(jwt.MapClaims)) User {
	e.t.Helper()
	claims := jwt.MapClaims{"iss": Issuer, "aud": Audience, "sub": subject, "email": email, "email_verified": true,
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
	if mutate != nil {
		mutate(claims)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "test1"
	s, err := tok.SignedString(e.oidcKey)
	if err != nil {
		e.t.Fatal(err)
	}
	return User{Token: s}
}

// Response is het antwoord op een testverzoek.
type Response struct {
	Code int
	Body []byte
}

// Do voert een verzoek uit. body mag nil, een string (rauwe JSON) of een waarde zijn.
func (e *Env) Do(method, path string, u User, body any) Response {
	e.t.Helper()
	return e.DoWithHeaders(method, path, u, body, nil)
}

// DoWithHeaders is Do met extra headers (bijv. X-Org-Id).
func (e *Env) DoWithHeaders(method, path string, u User, body any, headers map[string]string) Response {
	e.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, path, rd)
	if rd != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if u.Token != "" {
		r.Header.Set("Authorization", "Bearer "+u.Token)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.Handler.ServeHTTP(rec, r)
	if rec.Code >= 500 {
		// Interne fouten staan alleen in het log; toon ze bij de test.
		for _, line := range strings.Split(e.Logs.String(), "\n") {
			if strings.Contains(line, `"level":"ERROR"`) {
				e.t.Log(line)
			}
		}
	}
	return Response{Code: rec.Code, Body: rec.Body.Bytes()}
}

// Expect faalt de test als de status anders is.
func (r Response) Expect(t testing.TB, code int) Response {
	t.Helper()
	if r.Code != code {
		t.Fatalf("status %d, verwacht %d: %s", r.Code, code, r.Body)
	}
	return r
}

// Decode leest het antwoord als JSON.
func (r Response) Decode(t testing.TB, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("antwoord is geen JSON (%v): %s", err, r.Body)
	}
}

// Map leest het antwoord als object.
func (r Response) Map(t testing.TB) map[string]any {
	t.Helper()
	var m map[string]any
	r.Decode(t, &m)
	return m
}

// ErrorCode geeft error.code uit een foutantwoord.
func (r Response) ErrorCode(t testing.TB) string {
	t.Helper()
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	r.Decode(t, &e)
	return e.Error.Code
}

// Items leest {"items": [...]} als lijst van objecten.
func (r Response) Items(t testing.TB) []map[string]any {
	t.Helper()
	var out struct {
		Items []map[string]any `json:"items"`
	}
	r.Decode(t, &out)
	return out.Items
}
