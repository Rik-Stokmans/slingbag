package devices_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/devices/devicestest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

var codePattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)

func TestNewPairingCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 500; i++ {
		c := devices.NewPairingCode()
		if !codePattern.MatchString(c) {
			t.Fatalf("code %q heeft niet de vorm XXXX-XXXX uit het alfabet", c)
		}
		seen[c] = true
	}
	if len(seen) < 495 {
		t.Fatalf("te veel dubbele codes: %d unieke van 500", len(seen))
	}
	if got, want := devices.CodeHash("k7qm 4r9x"), sha256.Sum256([]byte("K7QM4R9X")); string(got) != string(want[:]) {
		t.Fatal("CodeHash normaliseert niet")
	}
}

func claimBody(t *testing.T, code string, key []byte) signing.PairingClaim {
	t.Helper()
	c, err := signing.SignPairingClaim(key, signing.PairingClaim{Code: code, DeviceInfo: json.RawMessage(`{"model":"Raspberry Pi 3B","software":"0.6.0"}`)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPairingFlow(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	ctx := context.Background()

	// Alleen admin en begeleider maken koppelcodes.
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", "", nil).Expect(t, http.StatusUnauthorized)

	var code devices.PairingCode
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", env.Token(t, org, "begeleider"), nil).
		Expect(t, http.StatusCreated).JSON(t, &code)
	if !codePattern.MatchString(code.Code) || code.ClientID != org.Client {
		t.Fatalf("onverwachte koppelcode %+v", code)
	}
	if ttl := time.Until(code.ExpiresAt); ttl < 14*time.Minute || ttl > 15*time.Minute+time.Second {
		t.Fatalf("koppelcode %v geldig, verwacht 15 minuten", ttl)
	}
	// Alleen de hash staat in de database.
	var n int
	if err := env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM pairing_codes WHERE code_hash = $1`, devices.CodeHash(code.Code)).Scan(&n); err != nil || n != 1 {
		t.Fatalf("hash van de code niet gevonden: %v %d", err, n)
	}

	key := devicestest.NewDeviceKey(t)

	// Fout bewijs: ondertekend voor een andere code.
	bad := claimBody(t, "AAAA-BBBB", key)
	bad.Code = code.Code
	env.Do(t, "POST", "/v1/pairing/claim", "", bad).Expect(t, http.StatusBadRequest)
	// Onbekende code.
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, "ZZZZ-ZZZZ", key)).Expect(t, http.StatusNotFound)
	// Onbekende velden worden geweigerd.
	env.Do(t, "POST", "/v1/pairing/claim", "", `{"code":"x","public_key":"y","device_info":{},"proof":"z","extra":1}`).
		Expect(t, http.StatusBadRequest)

	// Goed, met kleine letters en spaties (normaliseren).
	typed := strings.ReplaceAll(strings.ToLower(code.Code), "-", " ")
	var res devices.ClaimResult
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, typed, key)).Expect(t, http.StatusCreated).JSON(t, &res)
	if res.OrgID != org.ID || res.ClientID != org.Client || res.DeviceID == "" || !strings.HasPrefix(res.APIBase, "http://127.0.0.1") {
		t.Fatalf("onverwacht koppelantwoord %+v", res)
	}
	if len(res.CloudKeys) != 1 || res.CloudKeys[0].KeyID != signing.TestCloudKeyID || !res.CloudKeys[0].Current {
		t.Fatalf("cloudsleutels ontbreken: %+v", res.CloudKeys)
	}

	// Het apparaat staat in de lijst met naam en vingerafdruk.
	var dev devices.Device
	env.Do(t, "GET", "/v1/devices/"+res.DeviceID, env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusOK).JSON(t, &dev)
	fp := signing.KeyFingerprint(key.Public().(ed25519.PublicKey))
	if dev.KeyFingerprint != fp || dev.Name != "Slingbag-"+fp[12:] || dev.Online || dev.SoftwareVersion == nil || *dev.SoftwareVersion != "0.6.0" {
		t.Fatalf("onverwacht apparaat %+v", dev)
	}

	// Hetzelfde verzoek nog eens (zelfde code en sleutel, code nog geldig): hetzelfde antwoord.
	var again devices.ClaimResult
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code.Code, key)).Expect(t, http.StatusCreated).JSON(t, &again)
	if again.DeviceID != res.DeviceID || again.OrgID != res.OrgID || again.ClientID != res.ClientID || again.APIBase != res.APIBase {
		t.Fatalf("herhaald koppelverzoek gaf een ander antwoord: %+v, eerst %+v", again, res)
	}
	var devCount int
	if err := env.DB.Admin.QueryRow(ctx, `SELECT count(*) FROM devices WHERE org_id = $1`, org.ID).Scan(&devCount); err != nil || devCount != 1 {
		t.Fatalf("herhaald verzoek maakte een tweede apparaat: %d %v", devCount, err)
	}
	// Eenmalig: dezelfde code met een andere sleutel is een conflict.
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code.Code, devicestest.NewDeviceKey(t))).Expect(t, http.StatusConflict)
	// Dezelfde sleutel met een nieuwe code terwijl het apparaat actief is: conflict.
	var code2 devices.PairingCode
	env.Do(t, "POST", "/v1/clients/"+org.Client+"/pairing-codes", env.Token(t, org, "admin"), nil).Expect(t, http.StatusCreated).JSON(t, &code2)
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code2.Code, key)).Expect(t, http.StatusConflict)

	// Een verlopen code.
	expired := "Q7QM-4R9X"
	if _, err := env.DB.Admin.Exec(ctx, `INSERT INTO pairing_codes (org_id, client_id, code_hash, created_at, expires_at)
		VALUES ($1, $2, $3, now() - interval '20 minutes', now() - interval '5 minutes')`, org.ID, org.Client, devices.CodeHash(expired)); err != nil {
		t.Fatal(err)
	}
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, expired, devicestest.NewDeviceKey(t))).Expect(t, http.StatusNotFound)

	// Na ontkoppelen kan dezelfde slingbag met dezelfde sleutel opnieuw koppelen.
	env.Do(t, "POST", "/v1/devices/"+res.DeviceID+"/revoke", env.Token(t, org, "begeleider"), nil).Expect(t, http.StatusOK)
	var res2 devices.ClaimResult
	env.Do(t, "POST", "/v1/pairing/claim", "", claimBody(t, code2.Code, key)).Expect(t, http.StatusCreated).JSON(t, &res2)
	if res2.DeviceID == res.DeviceID {
		t.Fatal("opnieuw koppelen moet een nieuw apparaat-id geven (nieuwe seq-reeks)")
	}

	// Auditlog: code gemaakt, gekoppeld, ontkoppeld.
	var actions []string
	rows, err := env.DB.Admin.Query(ctx, `SELECT action FROM audit_log WHERE org_id = $1 ORDER BY id`, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var a string
		_ = rows.Scan(&a)
		actions = append(actions, a)
	}
	rows.Close()
	want := "device.pairing_code device.paired device.pairing_code device.revoked device.paired"
	if strings.Join(actions, " ") != want {
		t.Fatalf("auditlog %v, verwacht %s", actions, want)
	}
}

func TestDeviceAuth(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))

	// Het token werkt en bevat de juiste claims.
	claims, err := signing.VerifyDeviceToken(env.Deps.Keys, dev.Token, time.Now())
	if err != nil || claims.DeviceID != dev.ID || claims.OrgID != org.ID || claims.ClientID != org.Client {
		t.Fatalf("apparaattoken klopt niet: %v %+v", err, claims)
	}
	if exp, _ := signing.ParseTime(claims.Expires); time.Until(exp) > 15*time.Minute+time.Second || time.Until(exp) < 14*time.Minute {
		t.Fatalf("token verloopt op %v, verwacht over 15 minuten", exp)
	}
	env.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusOK)
	env.Do(t, "GET", "/v1/device/settings", "sbd1.onzin.onzin", nil).Expect(t, http.StatusUnauthorized)

	challenge := func(id string) signing.Challenge {
		var ch signing.Challenge
		env.Do(t, "POST", "/v1/device/auth/challenge", "", map[string]string{"device_id": id}).Expect(t, http.StatusOK).JSON(t, &ch)
		return ch
	}
	// Ook voor een onbekend apparaat komt er een uitdaging; inwisselen faalt.
	unknown := "11111111-2222-4333-8444-555555555555"
	other := devicestest.NewDeviceKey(t)
	resp, _ := signing.SignChallengeResponse(other, challenge(unknown))
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusUnauthorized)
	env.Do(t, "POST", "/v1/device/auth/challenge", "", map[string]string{"device_id": "geen-uuid"}).Expect(t, http.StatusUnprocessableEntity)

	// Ondertekend met een verkeerde sleutel.
	resp, _ = signing.SignChallengeResponse(other, challenge(dev.ID))
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusUnauthorized)
	// Uitdaging aangepast (handtekening van de cloud klopt dan niet meer).
	ch := challenge(dev.ID)
	ch.Nonce = signing.B64.EncodeToString(make([]byte, 32))
	resp, _ = signing.SignChallengeResponse(dev.Key, ch)
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusUnauthorized)
	// Verlopen uitdaging (door de cloud zelf ondertekend, maar in het verleden).
	old, _ := devicestest.CloudSigner().SignChallenge(signing.Challenge{DeviceID: dev.ID, Nonce: ch.Nonce,
		ExpiresAt: signing.FormatTime(time.Now().Add(-time.Minute))})
	resp, _ = signing.SignChallengeResponse(dev.Key, old)
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusUnauthorized)
	// Een antwoord kan maar één keer gebruikt worden.
	resp, _ = signing.SignChallengeResponse(dev.Key, challenge(dev.ID))
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusOK)
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusUnauthorized)

	// Na ontkoppelen: geen nieuw token (403) en het oude token werkt meteen niet meer.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", env.Token(t, org, "admin"), nil).Expect(t, http.StatusOK)
	resp, _ = signing.SignChallengeResponse(dev.Key, challenge(dev.ID))
	env.Do(t, "POST", "/v1/device/auth/token", "", resp).Expect(t, http.StatusForbidden)
	env.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusForbidden)
}

func TestManageDevices(t *testing.T) {
	env := devicestest.New(t)
	org := devicestest.SeedOrg(t, env.DB, "linde")
	dev := env.Pair(t, org, devicestest.NewDeviceKey(t))
	admin := env.Token(t, org, "admin")
	ctx := context.Background()

	var list struct{ Items []devices.Device }
	env.Do(t, "GET", "/v1/devices", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 1 || list.Items[0].ID != dev.ID {
		t.Fatalf("lijst klopt niet: %+v", list.Items)
	}
	env.Do(t, "GET", "/v1/devices?client_id="+org.Client, admin, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 1 {
		t.Fatal("filter op cliënt werkt niet")
	}
	// Eerste pakket ophalen zodat er een versie is.
	env.Do(t, "GET", "/v1/device/settings", dev.Token, nil).Expect(t, http.StatusOK)

	// Naam wijzigen; alleen-lezen mag dat niet.
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, env.Token(t, org, "alleen_lezen"), map[string]string{"name": "Keuken"}).Expect(t, http.StatusForbidden)
	var d devices.Device
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]string{"name": "  Keuken  "}).Expect(t, http.StatusOK).JSON(t, &d)
	if d.Name != "Keuken" || d.SettingsVersion != 1 || d.LastSeenAt == nil {
		t.Fatalf("na wijzigen: %+v", d)
	}
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]string{"name": ""}).Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]string{"client_id": "11111111-2222-4333-8444-555555555555"}).
		Expect(t, http.StatusUnprocessableEntity)
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]any{"onbekend": 1}).Expect(t, http.StatusBadRequest)

	// Andere cliënt (met eigen instellingen): meteen een nieuw pakket.
	var client2 string
	if err := env.DB.Admin.QueryRow(ctx, `INSERT INTO clients (org_id, code, display_name, volume) VALUES ($1, 'C-0002', 'Cliënt B', 40) RETURNING id::text`, org.ID).Scan(&client2); err != nil {
		t.Fatal(err)
	}
	if _, err := env.DB.Admin.Exec(ctx, `INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key)
		VALUES ($1, $2, $3, $4, 'koffie')`, org.ID, client2, org.Template, org.Version); err != nil {
		t.Fatal(err)
	}
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]string{"client_id": client2}).Expect(t, http.StatusOK).JSON(t, &d)
	if d.ClientID == nil || *d.ClientID != client2 || d.SettingsVersion != 2 {
		t.Fatalf("na cliëntwissel: %+v", d)
	}

	// Ontkoppelen.
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", env.Token(t, org, "alleen_lezen"), nil).Expect(t, http.StatusForbidden)
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", admin, nil).Expect(t, http.StatusOK).JSON(t, &d)
	if d.RevokedAt == nil {
		t.Fatal("revoked_at ontbreekt")
	}
	env.Do(t, "POST", "/v1/devices/"+dev.ID+"/revoke", admin, nil).Expect(t, http.StatusOK) // nog eens: geen fout
	env.Do(t, "GET", "/v1/devices", admin, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 0 {
		t.Fatal("ontkoppeld apparaat hoort niet in de standaardlijst")
	}
	env.Do(t, "GET", "/v1/devices?include_revoked=true", admin, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 1 {
		t.Fatal("include_revoked werkt niet")
	}
	env.Do(t, "PATCH", "/v1/devices/"+dev.ID, admin, map[string]string{"client_id": org.Client}).Expect(t, http.StatusConflict)
	env.Do(t, "GET", "/v1/devices/niet-een-uuid", admin, nil).Expect(t, http.StatusNotFound)
}

func TestClientIPAndLimiter(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	l := devices.NewLimiterForTest(2, func() time.Time { return now })
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("eerste poging geweigerd")
	}
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("tweede poging geweigerd")
	}
	ok, wait := l.Allow("a")
	if ok || wait < 1 || wait > 31 {
		t.Fatalf("derde poging: ok=%v wacht=%d", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("ander IP-adres hoort een eigen emmer te hebben")
	}
	now = now.Add(31 * time.Second)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("na 30 seconden hoort er weer een poging bij te komen")
	}

	r, _ := http.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	// De aanvrager stuurt zelf "1.2.3.4" mee; de proxy voegt het echte adres achteraan toe.
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7")
	if got := devices.ClientIPForTest(r, false, 1); got != "10.0.0.1" {
		t.Fatalf("zonder proxyvertrouwen: %s", got)
	}
	if got := devices.ClientIPForTest(r, true, 1); got != "203.0.113.7" {
		t.Fatalf("met proxyvertrouwen (1 proxy): %s, verwacht de meest rechtse waarde", got)
	}
	// Twee vertrouwde proxy's: de tweede van rechts.
	r.Header.Set("X-Forwarded-For", "1.2.3.4, 203.0.113.7, 10.1.1.1")
	if got := devices.ClientIPForTest(r, true, 2); got != "203.0.113.7" {
		t.Fatalf("met 2 proxy's: %s", got)
	}
	// Meer headers tellen samen; minder waarden dan proxy's: de meest linkse.
	r.Header.Del("X-Forwarded-For")
	r.Header.Add("X-Forwarded-For", "1.2.3.4")
	r.Header.Add("X-Forwarded-For", "198.51.100.9")
	if got := devices.ClientIPForTest(r, true, 1); got != "198.51.100.9" {
		t.Fatalf("meer headers: %s", got)
	}
	if got := devices.ClientIPForTest(r, true, 5); got != "1.2.3.4" {
		t.Fatalf("minder waarden dan proxy's: %s", got)
	}
	// Geen geldig adres: terug naar RemoteAddr.
	r.Header.Set("X-Forwarded-For", "onzin")
	if got := devices.ClientIPForTest(r, true, 1); got != "10.0.0.1" {
		t.Fatalf("ongeldige header: %s", got)
	}
}

// Een aanvrager die zelf X-Forwarded-For vult, kan de pogingenlimiet niet omzeilen.
func TestClaimLimitIgnoresSpoofedForwardedFor(t *testing.T) {
	env := devicestest.New(t)
	mux := http.NewServeMux()
	devices.RegisterWith(mux, env.Deps, devices.Options{TrustProxy: true, ProxyHops: 1, ClaimsPerMinute: 2, AuthPerMinute: 1000})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	key := devicestest.NewDeviceKey(t)
	codes := 0
	for i := 0; i < 4; i++ {
		raw, _ := json.Marshal(claimBody(t, "ZZZZ-ZZZZ", key))
		req, _ := http.NewRequest("POST", srv.URL+"/v1/pairing/claim", strings.NewReader(string(raw)))
		req.Header.Set("Content-Type", "application/json")
		// Elke poging een ander verzonnen adres links, en dezelfde proxy-waarde rechts.
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("10.9.9.%d, 203.0.113.50", i))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			codes++
		}
	}
	if codes != 2 {
		t.Fatalf("%d van de 4 pogingen geweigerd, verwacht 2", codes)
	}
}

// Een medewerker van organisatie B kan niets zien of doen met apparaten en cliënten van A,
// en een apparaat van A kan niets schrijven namens een ander apparaat.
func TestCrossOrgIsolation(t *testing.T) {
	env := devicestest.New(t)
	a := devicestest.SeedOrg(t, env.DB, "linde")
	b := devicestest.SeedOrg(t, env.DB, "eik")
	devA := env.Pair(t, a, devicestest.NewDeviceKey(t))
	devB := env.Pair(t, b, devicestest.NewDeviceKey(t))
	env.Do(t, "GET", "/v1/device/settings", devA.Token, nil).Expect(t, http.StatusOK)
	env.Do(t, "POST", "/v1/device/events", devA.Token, map[string]any{"device_id": devA.ID, "events": []map[string]any{
		{"seq": 1, "ts": "2026-11-30T10:30:00+01:00", "type": "opgestart"}}}).Expect(t, http.StatusOK)
	adminB := env.Token(t, b, "admin")

	notFound := []struct{ method, path string }{
		{"GET", "/v1/devices/" + devA.ID},
		{"PATCH", "/v1/devices/" + devA.ID},
		{"POST", "/v1/devices/" + devA.ID + "/revoke"},
		{"POST", "/v1/clients/" + a.Client + "/pairing-codes"},
		{"GET", "/v1/clients/" + a.Client + "/settings-preview"},
		{"GET", "/v1/clients/" + a.Client + "/conversations"},
		{"GET", "/v1/devices/" + devA.ID + "/settings"},
		{"POST", "/v1/devices/" + devA.ID + "/settings"},
		{"GET", "/v1/devices/" + devA.ID + "/settings/latest"},
		{"GET", "/v1/devices/" + devA.ID + "/events"},
		{"POST", "/v1/devices/" + devA.ID + "/relay-token"},
		{"POST", "/v1/relay/devices/" + devA.ID + "/settings-ack"},
		{"GET", "/v1/devices/" + devA.ID + "/commands"},
		{"POST", "/v1/devices/" + devA.ID + "/commands"},
		{"GET", "/v1/devices/" + devA.ID + "/status"},
		{"POST", "/v1/relay/devices/" + devA.ID + "/status"},
		{"POST", "/v1/relay/devices/" + devA.ID + "/command-acks"},
	}
	bodies := map[string]any{
		"PATCH /v1/devices/" + devA.ID:                        map[string]string{"name": "Overgenomen"},
		"POST /v1/relay/devices/" + devA.ID + "/settings-ack": map[string]any{"version": 1, "result": "toegepast"},
		"POST /v1/devices/" + devA.ID + "/commands":           map[string]any{"command": "stop"},
		"POST /v1/relay/devices/" + devA.ID + "/status": map[string]any{"ts": "2026-11-30T10:31:02+01:00", "toestand": "rust",
			"settings_version": 1},
		"POST /v1/relay/devices/" + devA.ID + "/command-acks": map[string]any{"cmd_id": "11111111-2222-4333-8444-555555555555", "result": "ok"},
	}
	for _, c := range notFound {
		r := env.Do(t, c.method, c.path, adminB, bodies[c.method+" "+c.path])
		if r.Status != http.StatusNotFound {
			t.Errorf("%s %s door een andere organisatie: %d (verwacht 404)\n%s", c.method, c.path, r.Status, r.Body)
		}
	}
	// Doorgegeven gebeurtenissen van A (geldig ondertekend) worden bij B niet aangenomen.
	raw, _ := json.Marshal(map[string]any{"device_id": devA.ID, "events": []map[string]any{
		{"seq": 2, "ts": "2026-11-30T10:30:00+01:00", "type": "afsluiten"}}})
	sig, _ := signing.SignEventBatch(devA.Key, raw)
	var batch map[string]any
	_ = json.Unmarshal(raw, &batch)
	batch["signature"] = sig
	env.Do(t, "POST", "/v1/relay/devices/"+devA.ID+"/events", adminB, batch).Expect(t, http.StatusNotFound)

	// De lijst van B bevat alleen het apparaat van B.
	var list struct{ Items []devices.Device }
	env.Do(t, "GET", "/v1/devices?include_revoked=true", adminB, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 1 || list.Items[0].ID != devB.ID {
		t.Fatalf("lijst van B: %+v", list.Items)
	}
	// Filteren op een cliënt van A geeft niets.
	env.Do(t, "GET", "/v1/devices?client_id="+a.Client, adminB, nil).Expect(t, http.StatusOK).JSON(t, &list)
	if len(list.Items) != 0 {
		t.Fatal("filter op cliënt van A gaf apparaten")
	}
	// B kan zijn apparaat niet aan een cliënt van A hangen.
	env.Do(t, "PATCH", "/v1/devices/"+devB.ID, adminB, map[string]string{"client_id": a.Client}).Expect(t, http.StatusUnprocessableEntity)

	// Een apparaat van A kan geen gebeurtenissen voor B sturen.
	env.Do(t, "POST", "/v1/device/events", devA.Token, map[string]any{"device_id": devB.ID, "events": []map[string]any{
		{"seq": 1, "ts": "2026-11-30T10:30:00+01:00", "type": "opgestart"}}}).Expect(t, http.StatusForbidden)

	// Niets van A is gewijzigd.
	var name string
	var events int
	_ = env.DB.Admin.QueryRow(context.Background(), `SELECT name, (SELECT count(*) FROM device_events WHERE device_id = $1)
		FROM devices WHERE id = $1`, devA.ID).Scan(&name, &events)
	if strings.HasPrefix(name, "Overgenomen") || events != 1 {
		t.Fatalf("apparaat van A is gewijzigd: %s, %d gebeurtenissen", name, events)
	}
}
