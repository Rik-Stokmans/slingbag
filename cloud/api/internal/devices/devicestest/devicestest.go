// Package devicestest bevat testhulpmiddelen voor devices, sync en live: een API met een echte
// wegwerp-PostgreSQL (testdb), een gevulde organisatie en een gekoppelde slingbag.
//
// Gebruik alleen in tests; elk testpakket roept testdb.Main aan in TestMain.
package devicestest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
)

// Env is één API-instantie met database.
type Env struct {
	DB     *testdb.DB
	Deps   *app.Deps
	Server *httptest.Server
	Dev    *auth.DevIssuer
}

// Option past de afhankelijkheden aan voordat de routes worden geregistreerd.
type Option func(*app.Deps)

// WithNow zet een vaste klok.
func WithNow(now func() time.Time) Option { return func(d *app.Deps) { d.Now = now } }

// CloudSigner is de testsleutel van de testvectoren (cloud-test-1).
func CloudSigner() signing.Signer {
	return signing.Signer{KeyID: signing.TestCloudKeyID, Key: ed25519.NewKeyFromSeed(signing.TestCloudSeed)}
}

// New start een API-instantie op een verse database.
func New(t *testing.T, opts ...Option) *Env {
	t.Helper()
	return NewOn(t, testdb.New(t), opts...)
}

// NewOn start nog een API-instantie op dezelfde database (bijv. om LISTEN/NOTIFY tussen
// instanties te testen). Elke instantie heeft eigen afhankelijkheden en dus een eigen hub.
func NewOn(t *testing.T, tdb *testdb.DB, opts ...Option) *Env {
	t.Helper()
	cfg, err := config.Load(func(k string) string {
		if k == "API_ENV" {
			return "test"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	signer := CloudSigner()
	dev := auth.NewDevIssuer("devicestest-geheim")
	d := &app.Deps{
		Config:  cfg,
		Log:     slog.New(slog.DiscardHandler),
		DB:      tdb.App,
		Auth:    &auth.StaffAuthenticator{Dev: dev},
		Devices: auth.DBDeviceLookup{Pool: tdb.App},
		Dev:     dev,
		Signer:  signer,
		Keys:    signing.KeySet{signer.KeyID: signer.Public()},
		Now:     time.Now,
	}
	for _, o := range opts {
		o(d)
	}
	mux := http.NewServeMux()
	devices.RegisterWith(mux, d, devices.Options{ClaimsPerMinute: 1000, AuthPerMinute: 1000})
	sync.Register(mux, d)
	live.Register(mux, d)
	h := httpx.Chain(mux, httpx.RequestIDs(d.Log), httpx.Recover, httpx.AccessLog)
	srv := httptest.NewServer(h)
	t.Cleanup(func() {
		live.Release(d)
		srv.Close()
		sync.Release(d)
	})
	select {
	case <-live.HubFor(d).Ready():
	case <-time.After(10 * time.Second):
		t.Fatal("LISTEN werd niet actief")
	}
	return &Env{DB: tdb, Deps: d, Server: srv, Dev: dev}
}

// Hub geeft de live-hub van deze instantie.
func (e *Env) Hub() *live.Hub { return live.HubFor(e.Deps) }

// Token geeft een ontwikkeltoken voor een medewerker.
func (e *Env) Token(t *testing.T, org Org, role string) string {
	t.Helper()
	user := org.Users[role]
	if user == "" {
		t.Fatalf("geen medewerker met rol %s", role)
	}
	tok, _, err := e.Dev.Issue(auth.Identity{Kind: auth.KindStaff, UserID: user, OrgID: org.ID, Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// Response is een antwoord met de gelezen body.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON leest de body in v.
func (r Response) JSON(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("antwoord is geen JSON (%d): %v\n%s", r.Status, err, r.Body)
	}
}

// Do doet een verzoek; body mag nil, []byte of een waarde voor JSON zijn.
func (e *Env) Do(t *testing.T, method, path, token string, body any, headers ...string) Response {
	t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case []byte:
		rd = bytes.NewReader(b)
	case string:
		rd = bytes.NewReader([]byte(b))
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.Server.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: data}
}

// Expect faalt als de status niet klopt.
func (r Response) Expect(t *testing.T, status int) Response {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status %d, verwacht %d\n%s", r.Status, status, r.Body)
	}
	return r
}

// Device is een gekoppelde slingbag met zijn sleutel en een geldig apparaattoken.
type Device struct {
	ID       string
	OrgID    string
	ClientID string
	Key      ed25519.PrivateKey
	Token    string
}

// Report maakt een door dit apparaat ondertekend rapport (settings_result, command_ack of
// status) met als tijdstip nu, als JSON.
func (d Device) Report(t *testing.T, kind string, body any) []byte {
	t.Helper()
	return d.ReportAt(t, kind, body, time.Now())
}

// ReportAt is Report met een eigen tijdstip.
func (d Device) ReportAt(t *testing.T, kind string, body any, ts time.Time) []byte {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := signing.SignDeviceReport(d.Key, signing.DeviceReport{DeviceID: d.ID, Kind: kind, Body: raw, TS: signing.FormatTime(ts)})
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// NewDeviceKey maakt een willekeurige apparaatsleutel.
func NewDeviceKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// Pair koppelt een slingbag met key aan de cliënt van org, helemaal via de API.
func (e *Env) Pair(t *testing.T, org Org, key ed25519.PrivateKey) Device {
	t.Helper()
	var code devices.PairingCode
	e.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", e.Token(t, org, "begeleider"), nil).
		Expect(t, http.StatusCreated).JSON(t, &code)
	claim, err := signing.SignPairingClaim(key, signing.PairingClaim{Code: code.Code,
		DeviceInfo: json.RawMessage(`{"model":"Raspberry Pi 3B","software":"0.6.0"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var res devices.ClaimResult
	e.Do(t, "POST", "/v1/pairing/claim", "", claim).Expect(t, http.StatusCreated).JSON(t, &res)
	dev := Device{ID: res.DeviceID, OrgID: res.OrgID, ClientID: res.ClientID, Key: key}
	dev.Token = e.DeviceToken(t, dev)
	return dev
}

// DeviceToken doet de challenge-response en geeft een apparaattoken.
func (e *Env) DeviceToken(t *testing.T, dev Device) string {
	t.Helper()
	var ch signing.Challenge
	e.Do(t, "POST", "/v1/device/auth/challenge", "", map[string]string{"device_id": dev.ID}).
		Expect(t, http.StatusOK).JSON(t, &ch)
	resp, err := signing.SignChallengeResponse(dev.Key, ch)
	if err != nil {
		t.Fatal(err)
	}
	var tok devices.TokenResponse
	e.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusOK).JSON(t, &tok)
	return tok.Token
}
