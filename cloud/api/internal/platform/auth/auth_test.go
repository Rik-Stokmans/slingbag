package auth

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

const (
	testIssuer   = "https://login.example/tenant/v2.0"
	testAudience = "api://slingbag"
)

type oidcFixture struct {
	rsaKey *rsa.PrivateKey
	ecKey  *ecdsa.PrivateKey
	server *httptest.Server
	hits   int
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func newOIDC(t *testing.T) *oidcFixture {
	t.Helper()
	f := &oidcFixture{}
	var err error
	if f.rsaKey, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if f.ecKey, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	ecBytes, err := f.ecKey.PublicKey.Bytes() // 0x04 || X || Y
	if err != nil {
		t.Fatal(err)
	}
	jwks := map[string]any{"keys": []map[string]string{
		{"kty": "RSA", "kid": "rsa1", "use": "sig", "n": b64(f.rsaKey.N.Bytes()), "e": b64(big.NewInt(int64(f.rsaKey.E)).Bytes())},
		{"kty": "EC", "kid": "ec1", "crv": "P-256", "x": b64(ecBytes[1:33]), "y": b64(ecBytes[33:])},
	}}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.hits++
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func (f *oidcFixture) token(t *testing.T, method jwt.SigningMethod, kid string, key any, mutate func(jwt.MapClaims)) string {
	t.Helper()
	claims := jwt.MapClaims{"iss": testIssuer, "aud": testAudience, "sub": "user-sub-1", "email": "a@example.org",
		"name": "Anna", "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
	if mutate != nil {
		mutate(claims)
	}
	tok := jwt.NewWithClaims(method, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOIDCVerify(t *testing.T) {
	f := newOIDC(t)
	v := NewOIDCVerifier(testIssuer, testAudience, f.server.URL)
	ctx := context.Background()

	c, err := v.Verify(ctx, f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, nil))
	if err != nil || c.Subject != "user-sub-1" || c.Email != "a@example.org" || c.Name != "Anna" {
		t.Fatalf("RS256: %+v %v", c, err)
	}
	if _, err := v.Verify(ctx, f.token(t, jwt.SigningMethodES256, "ec1", f.ecKey, nil)); err != nil {
		t.Fatalf("ES256: %v", err)
	}
	bad := map[string]string{
		"verkeerde audience": f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, func(c jwt.MapClaims) { c["aud"] = "ander" }),
		"verkeerde issuer":   f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, func(c jwt.MapClaims) { c["iss"] = "https://evil" }),
		"verlopen":           f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }),
		"geen exp":           f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, func(c jwt.MapClaims) { delete(c, "exp") }),
		"geen sub":           f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, func(c jwt.MapClaims) { delete(c, "sub") }),
		"onbekende kid":      f.token(t, jwt.SigningMethodRS256, "nope", f.rsaKey, nil),
		// Algoritmeverwarring: HS256 met de publieke sleutel als geheim moet worden geweigerd.
		"HS256": f.token(t, jwt.SigningMethodHS256, "rsa1", []byte("geheim"), nil),
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	bad["andere sleutel"] = f.token(t, jwt.SigningMethodRS256, "rsa1", other, nil)
	for name, tok := range bad {
		if _, err := v.Verify(ctx, tok); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: kreeg %v", name, err)
		}
	}
	if f.hits > 2 {
		t.Errorf("JWKS %d keer opgehaald; cache werkt niet", f.hits)
	}
}

// TestOIDCEmailVerified: een e-mailadres geldt alleen als geverifieerd bij email_verified=true
// of een vertrouwde issuer; de lijst "emails" telt nooit mee.
func TestOIDCEmailVerified(t *testing.T) {
	f := newOIDC(t)
	ctx := context.Background()
	v := NewOIDCVerifier(testIssuer, testAudience, f.server.URL)
	tok := func(mutate func(jwt.MapClaims)) string {
		return f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, mutate)
	}
	cases := []struct {
		name     string
		mutate   func(jwt.MapClaims)
		email    string
		verified bool
	}{
		{"claim ontbreekt", nil, "a@example.org", false},
		{"expliciet true", func(c jwt.MapClaims) { c["email_verified"] = true }, "a@example.org", true},
		{"als tekst true", func(c jwt.MapClaims) { c["email_verified"] = "true" }, "a@example.org", true},
		{"false", func(c jwt.MapClaims) { c["email_verified"] = false }, "a@example.org", false},
		{"onzin", func(c jwt.MapClaims) { c["email_verified"] = 1 }, "a@example.org", false},
		{"alleen emails-lijst", func(c jwt.MapClaims) {
			delete(c, "email")
			c["emails"] = []string{"b@example.org"}
			c["email_verified"] = true
		}, "", true},
	}
	for _, c := range cases {
		got, err := v.Verify(ctx, tok(c.mutate))
		if err != nil || got.Email != c.email || got.EmailVerified != c.verified {
			t.Errorf("%s: %+v %v", c.name, got, err)
		}
	}
	// Een vertrouwde issuer: ook zonder claim geverifieerd.
	v.TrustEmailIssuers = []string{testIssuer}
	if got, err := v.Verify(ctx, tok(nil)); err != nil || !got.EmailVerified {
		t.Fatalf("vertrouwde issuer: %+v %v", got, err)
	}
	if got, _ := v.Verify(ctx, tok(func(c jwt.MapClaims) { c["email_verified"] = false })); !got.EmailVerified {
		t.Fatalf("vertrouwde issuer met false: %+v", got)
	}
}

// claimRecorder onthoudt of ClaimInvitations werd aangeroepen.
type claimRecorder struct {
	fakeMemberships
	claimed []string
}

func (c *claimRecorder) ClaimInvitations(_ context.Context, _, _, email string) (int, error) {
	c.claimed = append(c.claimed, email)
	return 0, nil
}

func TestStaffAuthenticatorClaimsOnlyVerifiedEmail(t *testing.T) {
	f := newOIDC(t)
	ctx := context.Background()
	rec := &claimRecorder{fakeMemberships: fakeMemberships{{UserID: "u1", OrgID: "o1", Role: RoleBegeleider}}}
	a := &StaffAuthenticator{OIDC: NewOIDCVerifier(testIssuer, testAudience, f.server.URL), Memberships: rec}
	for _, mutate := range []func(jwt.MapClaims){
		nil,
		func(c jwt.MapClaims) { c["email_verified"] = false },
		func(c jwt.MapClaims) {
			delete(c, "email")
			c["emails"] = []string{"a@example.org"}
			c["email_verified"] = true
		},
	} {
		if _, err := a.Authenticate(ctx, f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, mutate), ""); err != nil {
			t.Fatal(err)
		}
	}
	if len(rec.claimed) != 0 {
		t.Fatalf("uitnodiging gekoppeld zonder geverifieerd e-mailadres: %v", rec.claimed)
	}
	if _, err := a.Authenticate(ctx, f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey,
		func(c jwt.MapClaims) { c["email_verified"] = true }), ""); err != nil {
		t.Fatal(err)
	}
	a.OIDC.TrustEmailIssuers = []string{testIssuer}
	if _, err := a.Authenticate(ctx, f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, nil), ""); err != nil {
		t.Fatal(err)
	}
	if len(rec.claimed) != 2 || rec.claimed[0] != "a@example.org" {
		t.Fatalf("gekoppeld: %v", rec.claimed)
	}
}

type fakeMemberships []Membership

func (f fakeMemberships) Memberships(context.Context, string, string) ([]Membership, error) {
	return f, nil
}

func TestStaffAuthenticator(t *testing.T) {
	f := newOIDC(t)
	tok := f.token(t, jwt.SigningMethodRS256, "rsa1", f.rsaKey, nil)
	ctx := context.Background()
	two := fakeMemberships{{UserID: "u1", OrgID: "o1", Role: RoleAdmin}, {UserID: "u1", OrgID: "o2", Role: RoleReadOnly}}
	a := &StaffAuthenticator{OIDC: NewOIDCVerifier(testIssuer, testAudience, f.server.URL), Memberships: two}

	if _, err := a.Authenticate(ctx, tok, ""); !errors.Is(err, ErrChooseOrg) {
		t.Fatalf("twee organisaties zonder keuze: %v", err)
	}
	id, err := a.Authenticate(ctx, tok, "o2")
	if err != nil || id.OrgID != "o2" || id.Role != RoleReadOnly || id.CanWrite() {
		t.Fatalf("met keuze: %+v %v", id, err)
	}
	if _, err := a.Authenticate(ctx, tok, "o3"); !errors.Is(err, ErrNoMembership) {
		t.Fatalf("onbekende organisatie: %v", err)
	}
	a.Memberships = fakeMemberships{}
	if _, err := a.Authenticate(ctx, tok, ""); !errors.Is(err, ErrNoMembership) {
		t.Fatalf("geen lidmaatschap: %v", err)
	}

	// Ontwikkeltokens werken alleen als Dev is ingesteld.
	dev := NewDevIssuer("test-geheim")
	devTok, _, err := dev.Issue(Identity{UserID: "u9", OrgID: "o9", Role: RoleBegeleider})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(ctx, devTok, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("ontwikkeltoken zonder Dev: %v", err)
	}
	a.Dev = dev
	// Het lidmaatschap moet (nog) bestaan; de rol komt uit de bron, niet uit het token.
	a.Memberships = fakeMemberships{{UserID: "u9", OrgID: "o9", Role: RoleAdmin}}
	if id, err := a.Authenticate(ctx, devTok, ""); err != nil || id.Role != RoleAdmin {
		t.Fatalf("ontwikkeltoken met rol uit de database: %+v %v", id, err)
	}
	a.Memberships = fakeMemberships{{UserID: "u8", OrgID: "o9", Role: RoleAdmin}}
	if _, err := a.Authenticate(ctx, devTok, ""); !errors.Is(err, ErrNoMembership) {
		t.Fatalf("ontwikkeltoken zonder lidmaatschap: %v", err)
	}
	a.Memberships = nil
	id, err = a.Authenticate(ctx, devTok, "")
	if err != nil || id.UserID != "u9" || id.Role != RoleBegeleider || !id.CanWrite() || id.Kind != KindStaff {
		t.Fatalf("ontwikkeltoken: %+v %v", id, err)
	}
	if _, err := a.Authenticate(ctx, devTok, "o1"); !errors.Is(err, ErrNoMembership) {
		t.Fatalf("ontwikkeltoken met andere organisatie: %v", err)
	}
	forged, _, _ := NewDevIssuer("ander-geheim").Issue(Identity{UserID: "u9", OrgID: "o9", Role: RoleAdmin})
	if _, err := a.Authenticate(ctx, forged, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("vervalst ontwikkeltoken: %v", err)
	}
	dev.Now = func() time.Time { return time.Now().Add(13 * time.Hour) }
	if _, err := a.Authenticate(ctx, devTok, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verlopen ontwikkeltoken: %v", err)
	}
}

func serve(h http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRequireStaffMiddleware(t *testing.T) {
	dev := NewDevIssuer("x")
	a := &StaffAuthenticator{Dev: dev}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := MustFromContext(r.Context())
		if id.Scope().OrgID != "o1" {
			t.Errorf("scope: %+v", id.Scope())
		}
		w.WriteHeader(204)
	})
	reader, _, _ := dev.Issue(Identity{UserID: "u1", OrgID: "o1", Role: RoleReadOnly})
	admin, _, _ := dev.Issue(Identity{UserID: "u2", OrgID: "o1", Role: RoleAdmin})

	h := RequireStaff(a, Writers...)(ok)
	if rec := serve(h, "GET", "/", "", nil); rec.Code != 401 {
		t.Errorf("zonder token: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/", "rommel", nil); rec.Code != 401 {
		t.Errorf("ongeldig token: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/", reader, nil); rec.Code != 403 {
		t.Errorf("alleen_lezen op schrijfroute: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/", admin, nil); rec.Code != 204 {
		t.Errorf("admin: %d", rec.Code)
	}
	if rec := serve(RequireStaff(a)(ok), "GET", "/", reader, nil); rec.Code != 204 {
		t.Errorf("alleen_lezen op leesroute: %d", rec.Code)
	}
}

type fakeLookup struct {
	org     string
	revoked bool
}

func (f fakeLookup) DeviceStatus(context.Context, string) (string, bool, error) {
	if f.org == "" {
		return "", false, ErrUnknownDevice
	}
	return f.org, f.revoked, nil
}

func TestRequireDevice(t *testing.T) {
	signer := signing.Signer{KeyID: "k1", Key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{1}, 32))}
	keys := StaticKeys(signing.KeySet{"k1": signer.Public()})
	now := time.Now()
	token, err := signer.IssueDeviceToken(signing.DeviceClaims{DeviceID: "d1", OrgID: "o1",
		IssuedAt: signing.FormatTime(now), Expires: signing.FormatTime(now.Add(15 * time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	var got Identity
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = MustFromContext(r.Context())
		w.WriteHeader(204)
	})
	if rec := serve(RequireDevice(keys, fakeLookup{org: "o1"}, nil)(ok), "GET", "/", token, nil); rec.Code != 204 ||
		got.Kind != KindDevice || got.DeviceID != "d1" || got.Scope().Role != "apparaat" {
		t.Fatalf("geldig apparaat: %d %+v", rec.Code, got)
	}
	if rec := serve(RequireDevice(keys, fakeLookup{org: "o1", revoked: true}, nil)(ok), "GET", "/", token, nil); rec.Code != 403 {
		t.Errorf("ingetrokken: %d", rec.Code)
	}
	if rec := serve(RequireDevice(keys, fakeLookup{}, nil)(ok), "GET", "/", token, nil); rec.Code != 401 {
		t.Errorf("onbekend apparaat: %d", rec.Code)
	}
	if rec := serve(RequireDevice(keys, fakeLookup{org: "o2"}, nil)(ok), "GET", "/", token, nil); rec.Code != 401 {
		t.Errorf("andere organisatie: %d", rec.Code)
	}
	late := func() time.Time { return now.Add(time.Hour) }
	if rec := serve(RequireDevice(keys, nil, late)(ok), "GET", "/", token, nil); rec.Code != 401 {
		t.Errorf("verlopen: %d", rec.Code)
	}
	// Een medewerkerstoken is geen apparaattoken.
	staff, _, _ := NewDevIssuer("x").Issue(Identity{UserID: "u", OrgID: "o1", Role: RoleAdmin})
	if rec := serve(RequireDevice(keys, nil, nil)(ok), "GET", "/", staff, nil); rec.Code != 401 {
		t.Errorf("medewerkerstoken: %d", rec.Code)
	}
}

func TestDevLoginWithDatabase(t *testing.T) {
	d := testdb.New(t)
	dev := NewDevIssuer("x")
	a := &StaffAuthenticator{Dev: dev, Memberships: DBMemberships{Pool: d.App}}
	mux := http.NewServeMux()
	Register(mux, d.App, a, dev)

	login := func(body DevLoginRequest) DevLoginResponse {
		t.Helper()
		rec := serve(mux, "POST", "/v1/auth/dev/login", "", body)
		if rec.Code != 200 {
			t.Fatalf("login %+v: %d %s", body, rec.Code, rec.Body.String())
		}
		var resp DevLoginResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp
	}
	first := login(DevLoginRequest{Email: "Anna@Example.org", OrgSlug: "de-linde", OrgName: "De Linde", Role: RoleAdmin})
	again := login(DevLoginRequest{Email: "anna@example.org", OrgSlug: "de-linde", Role: RoleBegeleider})
	if first.Identity.UserID != again.Identity.UserID || first.Identity.OrgID != again.Identity.OrgID || again.Identity.Role != RoleBegeleider {
		t.Fatalf("tweede login: %+v vs %+v", first.Identity, again.Identity)
	}
	other := login(DevLoginRequest{Email: "anna@example.org", OrgSlug: "het-anker", Role: RoleReadOnly})
	if other.Identity.UserID != first.Identity.UserID || other.Identity.OrgID == first.Identity.OrgID {
		t.Fatalf("tweede organisatie: %+v", other.Identity)
	}

	rec := serve(mux, "GET", "/v1/auth/me", again.Token, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"role":"begeleider"`) {
		t.Fatalf("me: %d %s", rec.Code, rec.Body.String())
	}
	if rec := serve(mux, "POST", "/v1/auth/dev/login", "", map[string]string{"email": "x", "org_slug": "A", "role": "baas"}); rec.Code != 422 {
		t.Fatalf("validatie: %d %s", rec.Code, rec.Body.String())
	}

	ms, err := DBMemberships{Pool: d.App}.Memberships(context.Background(), DevIssuerName, "anna@example.org")
	if err != nil || len(ms) != 2 {
		t.Fatalf("lidmaatschappen: %+v %v", ms, err)
	}
	// Zonder dev-issuer bestaat de route niet.
	prod := http.NewServeMux()
	Register(prod, d.App, a, nil)
	if rec := serve(prod, "POST", "/v1/auth/dev/login", "", DevLoginRequest{}); rec.Code != 404 {
		t.Fatalf("dev-login in prod: %d", rec.Code)
	}
}
