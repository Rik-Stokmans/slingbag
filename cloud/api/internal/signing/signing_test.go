package signing

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCanonicalCases(t *testing.T) {
	for _, c := range CanonicalCases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := Canonicalize([]byte(c.Input))
			if c.Error {
				if err == nil {
					t.Fatalf("fout verwacht, kreeg %s", got)
				}
				if !errors.Is(err, ErrNotCanonicalizable) {
					t.Fatalf("verkeerde fout: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.Canonical {
				t.Fatalf("\nkreeg  %q\nwilde  %q", got, c.Canonical)
			}
			// Canoniek maken is idempotent.
			again, err := Canonicalize(got)
			if err != nil || !bytes.Equal(again, got) {
				t.Fatalf("niet idempotent: %q", again)
			}
		})
	}
}

func TestCanonicalInvalidUTF8(t *testing.T) {
	if _, err := Canonicalize([]byte("[\"\xff\"]")); err == nil {
		t.Fatal("ongeldige UTF-8 moet worden geweigerd")
	}
	if _, err := Canonicalize([]byte("\xef\xbb\xbf{}")); err == nil {
		t.Fatal("BOM moet worden geweigerd")
	}
}

func TestMarshalStruct(t *testing.T) {
	got, err := Marshal(struct {
		B string  `json:"b"`
		A float64 `json:"a"`
	}{B: "<x>", A: 2})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":2,"b":"<x>"}` {
		t.Fatalf("kreeg %s", got)
	}
}

func newSigner(t *testing.T) Signer {
	t.Helper()
	return Signer{KeyID: "k1", Key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))}
}

func TestSettingsRoundTripAndTamper(t *testing.T) {
	s := newSigner(t)
	keys := KeySet{"k1": s.Public()}
	pkg, err := s.SignSettings(SettingsPackage{DeviceID: "d1", Version: 3, IssuedAt: "2026-11-30T09:00:00Z",
		Payload: json.RawMessage(`{"volume": 70, "lampje": "normaal"}`)})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(pkg)
	if _, err := VerifySettings(keys, raw, "d1", 2); err != nil {
		t.Fatalf("geldig pakket geweigerd: %v", err)
	}
	// Witruimte en sleutelvolgorde mogen verschillen: de handtekening gaat over de canonieke vorm.
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	pretty, _ := json.MarshalIndent(generic, "", "    ")
	if _, err := VerifySettings(keys, pretty, "d1", 2); err != nil {
		t.Fatalf("anders opgemaakt pakket geweigerd: %v", err)
	}
	if _, err := VerifySettings(keys, raw, "d1", 3); err == nil {
		t.Fatal("zelfde versie moet worden geweigerd (monotoon)")
	}
	if _, err := VerifySettings(keys, raw, "d2", 0); !errors.Is(err, ErrWrongDevice) {
		t.Fatalf("ander apparaat: %v", err)
	}
	tampered := bytes.Replace(raw, []byte(`"volume":70`), []byte(`"volume":100`), 1)
	if bytes.Equal(tampered, raw) {
		t.Fatal("testopzet: vervangen mislukt")
	}
	if _, err := VerifySettings(keys, tampered, "d1", 0); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("gewijzigd pakket: %v", err)
	}
	if _, err := VerifySettings(KeySet{"k2": s.Public()}, raw, "d1", 0); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("onbekende sleutel: %v", err)
	}
}

func TestDomainSeparation(t *testing.T) {
	s := newSigner(t)
	pkg, _ := s.SignSettings(SettingsPackage{DeviceID: "d1", Version: 1, IssuedAt: "2026-11-30T09:00:00Z",
		Payload: json.RawMessage(`{}`)})
	raw, _ := json.Marshal(pkg)
	if err := VerifyObject(s.Public(), DomainCommand, raw); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("handtekening mag niet gelden in een ander domein: %v", err)
	}
}

func TestCommandWindow(t *testing.T) {
	s := newSigner(t)
	keys := KeySet{"k1": s.Public()}
	iat := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	cmd, err := s.SignCommand(CommandToken{CmdID: "c1", DeviceID: "d1", Command: "stop",
		IssuedAt: FormatTime(iat), ExpiresAt: FormatTime(iat.Add(time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(cmd)
	if string(cmd.Args) != "{}" {
		t.Fatalf("lege args moeten {} worden, kreeg %s", cmd.Args)
	}
	cases := []struct {
		at   time.Time
		want error
	}{
		{iat.Add(30 * time.Second), nil},
		{iat.Add(-time.Minute), nil}, // binnen de klokspeling
		{iat.Add(-3 * time.Minute), ErrNotYetValid},
		{iat.Add(5 * time.Minute), ErrExpired},
	}
	for _, c := range cases {
		_, err := VerifyCommand(keys, raw, "d1", c.at)
		if !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Errorf("op %s: kreeg %v, wilde %v", c.at, err, c.want)
		}
	}
}

func TestDeviceTokenAndChallenge(t *testing.T) {
	s := newSigner(t)
	keys := KeySet{"k1": s.Public()}
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	device := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))

	ch, _ := s.SignChallenge(Challenge{DeviceID: "d1", Nonce: "bm9uY2U", ExpiresAt: FormatTime(now.Add(time.Minute))})
	resp, err := SignChallengeResponse(device, ch)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyChallengeResponse(keys, device.Public().(ed25519.PublicKey), resp, now); err != nil {
		t.Fatalf("geldig antwoord geweigerd: %v", err)
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{10}, 32))
	if err := VerifyChallengeResponse(keys, other.Public().(ed25519.PublicKey), resp, now); err == nil {
		t.Fatal("antwoord met andere apparaatsleutel moet worden geweigerd")
	}
	if err := VerifyChallengeResponse(keys, device.Public().(ed25519.PublicKey), resp, now.Add(2*time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("verlopen uitdaging: %v", err)
	}
	forged := resp
	forged.Challenge.Nonce = "YW5kZXJz"
	forged, _ = SignChallengeResponse(device, forged.Challenge)
	if err := VerifyChallengeResponse(keys, device.Public().(ed25519.PublicKey), forged, now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("zelfgemaakte uitdaging moet worden geweigerd: %v", err)
	}

	token, err := s.IssueDeviceToken(DeviceClaims{DeviceID: "d1", OrgID: "o1", IssuedAt: FormatTime(now),
		Expires: FormatTime(now.Add(15 * time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	claims, err := VerifyDeviceToken(keys, token, now.Add(time.Minute))
	if err != nil || claims.DeviceID != "d1" || claims.OrgID != "o1" {
		t.Fatalf("token: %+v %v", claims, err)
	}
	if _, err := VerifyDeviceToken(keys, token, now.Add(16*time.Minute)); !errors.Is(err, ErrExpired) {
		t.Fatalf("verlopen token: %v", err)
	}
	parts := strings.Split(token, ".")
	parts[1] = B64.EncodeToString([]byte(`{"device_id":"d2","exp":"2026-11-30T09:15:00Z","iat":"2026-11-30T09:00:00Z","key_id":"k1","org_id":"o1"}`))
	if _, err := VerifyDeviceToken(keys, strings.Join(parts, "."), now); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("vervalst token: %v", err)
	}
}

func TestPairingClaim(t *testing.T) {
	device := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, 32))
	c, err := SignPairingClaim(device, PairingClaim{Code: "k7qm-4r9x", DeviceInfo: json.RawMessage(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	c.Code = "K7QM 4R9X" // anders getypt, zelfde code
	if _, err := VerifyPairingClaim(c); err != nil {
		t.Fatalf("bewijs geweigerd: %v", err)
	}
	c.Code = "K7QM4R9Y"
	if _, err := VerifyPairingClaim(c); err == nil {
		t.Fatal("bewijs voor een andere code moet worden geweigerd")
	}
	if NormalizePairingCode("ab-cd oil") != "ABCD011" {
		t.Fatalf("normaliseren: %s", NormalizePairingCode("ab-cd oil"))
	}
}

// --- testvectoren ------------------------------------------------------------------------

func vectorsPath() string {
	return filepath.Join("..", "..", "..", "..", "docs", "protocol-testvectors.json")
}

// TestVectorsFileUpToDate controleert dat het bestand in docs/ gelijk is aan wat de generator maakt.
func TestVectorsFileUpToDate(t *testing.T) {
	file, err := os.ReadFile(vectorsPath())
	if err != nil {
		t.Fatalf("testvectoren niet gevonden (make testvectors): %v", err)
	}
	v, err := BuildTestVectors()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), file) {
		t.Fatal("docs/protocol-testvectors.json is verouderd: draai 'make testvectors'")
	}
}

// TestVectorsIndependently controleert het bestand alleen met de primitieven, zoals een
// andere implementatie (Python op de Pi) dat zou doen.
func TestVectorsIndependently(t *testing.T) {
	file, err := os.ReadFile(vectorsPath())
	if err != nil {
		t.Fatal(err)
	}
	var v TestVectors
	if err := json.Unmarshal(file, &v); err != nil {
		t.Fatal(err)
	}
	pub := func(name string) ed25519.PublicKey {
		k := v.Keys[name]
		seed, _ := hex.DecodeString(k.SeedHex)
		p := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
		if EncodePublicKey(p) != k.PublicKey || KeyFingerprint(p) != k.Fingerprint {
			t.Fatalf("sleutel %s klopt niet met seed", name)
		}
		return p
	}
	cloud, device := pub("cloud"), pub("device")

	for _, c := range v.CanonicalJSON {
		got, err := Canonicalize([]byte(c.Input))
		if c.Error != (err != nil) || (!c.Error && string(got) != c.Canonical) {
			t.Errorf("canoniek %q: %q %v", c.Name, got, err)
		}
	}
	check := func(name string, sv SignedVec, key ed25519.PublicKey) {
		t.Helper()
		input, _ := hex.DecodeString(sv.SigningInputHex)
		if string(input) != sv.Domain+"\n"+sv.UnsignedCanonical {
			t.Errorf("%s: signing input klopt niet met domein en canonieke tekst", name)
		}
		sig, _ := B64.DecodeString(sv.Signature)
		if !ed25519.Verify(key, input, sig) {
			t.Errorf("%s: handtekening klopt niet", name)
		}
	}
	check("settings", v.Settings, cloud)
	check("command", v.Command, cloud)
	check("challenge", v.Challenge.Challenge, cloud)
	check("pairing", v.PairingClaim, device)
	check("events", v.EventBatch, device)
	check("relay", v.RelayToken, cloud)
	check("device_report", v.DeviceReport, device)
	check("event_ack", v.EventAck, cloud)
	if v.Domains["event_ack"] != "slingbag/event-ack/v1" {
		t.Errorf("domein event_ack: %q", v.Domains["event_ack"])
	}
	if v.Domains["device_report"] != "slingbag/device-report/v1" {
		t.Errorf("domein device_report: %q", v.Domains["device_report"])
	}
	if r, err := VerifyDeviceReport(device, v.DeviceReport.Message, TestDeviceID, ReportSettingsResult); err != nil || r.TS == "" {
		t.Errorf("apparaatrapport: %v", err)
	}
	if len(v.DeviceReports) != len(ReportKinds) {
		t.Fatalf("device_reports: %d vectoren, verwacht %d", len(v.DeviceReports), len(ReportKinds))
	}
	seen := map[string]bool{}
	for _, sv := range v.DeviceReports {
		check("device_reports", sv, device)
		r, err := VerifyDeviceReport(device, sv.Message, TestDeviceID, "")
		if err != nil {
			t.Errorf("device_reports %s: %v", r.Kind, err)
		}
		seen[r.Kind] = true
	}
	for _, k := range ReportKinds {
		if !seen[k] {
			t.Errorf("device_reports mist soort %q", k)
		}
	}

	keys := KeySet{TestCloudKeyID: cloud}
	if _, err := VerifySettings(keys, v.Settings.Message, TestDeviceID, 41); err != nil {
		t.Errorf("settings via VerifySettings: %v", err)
	}
	if err := VerifyEventBatch(device, v.EventBatch.Message); err != nil {
		t.Errorf("events: %v", err)
	}
	if a, err := VerifyEventAck(keys, v.EventAck.Message, TestDeviceID); err != nil || a.AckSeq != 103 {
		t.Errorf("gebeurtenisbevestiging: %v", err)
	}
	var resp ChallengeResponse
	if err := json.Unmarshal(v.Challenge.Response, &resp); err != nil {
		t.Fatal(err)
	}
	at, _ := ParseTime(v.Challenge.VerifyAt)
	if err := VerifyChallengeResponse(keys, device, resp, at); err != nil {
		t.Errorf("uitdaging: %v", err)
	}
	at, _ = ParseTime(v.DeviceToken.VerifyAt)
	if _, err := VerifyDeviceToken(keys, v.DeviceToken.Token, at); err != nil {
		t.Errorf("apparaattoken: %v", err)
	}
	if _, err := VerifyRelayToken(keys, v.RelayToken.Message, TestDeviceID, "log", time.Date(2026, 11, 30, 9, 31, 0, 0, time.UTC)); err != nil {
		t.Errorf("relaytoken: %v", err)
	}
	var claim PairingClaim
	_ = json.Unmarshal(v.PairingClaim.Message, &claim)
	if p, err := VerifyPairingClaim(claim); err != nil || !p.Equal(device) {
		t.Errorf("koppelverzoek: %v", err)
	}
}

func TestRelayToken(t *testing.T) {
	s := newSigner(t)
	keys := KeySet{"k1": s.Public()}
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	tok, err := s.SignRelayToken(RelayToken{DeviceID: "d1", Scope: []string{"log"}, IssuedAt: FormatTime(now),
		ExpiresAt: FormatTime(now.Add(5 * time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tok)
	if _, err := VerifyRelayToken(keys, raw, "d1", "log", now.Add(time.Minute)); err != nil {
		t.Fatalf("geldig relaytoken: %v", err)
	}
	if _, err := VerifyRelayToken(keys, raw, "d1", "instellingen", now); !errors.Is(err, ErrMalformed) {
		t.Fatalf("andere scope: %v", err)
	}
	if _, err := VerifyRelayToken(keys, raw, "d2", "log", now); !errors.Is(err, ErrWrongDevice) {
		t.Fatalf("ander apparaat: %v", err)
	}
	if _, err := VerifyRelayToken(keys, raw, "d1", "log", now.Add(time.Hour)); !errors.Is(err, ErrExpired) {
		t.Fatalf("verlopen: %v", err)
	}
}

func TestEventAck(t *testing.T) {
	s := newSigner(t)
	keys := KeySet{"k1": s.Public()}
	ack, err := s.SignEventAck(EventAck{DeviceID: "d1", AckSeq: 7, TS: "2026-11-30T09:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(ack)
	if a, err := VerifyEventAck(keys, raw, "d1"); err != nil || a.AckSeq != 7 || a.KeyID != "k1" {
		t.Fatalf("geldige bevestiging: %+v %v", a, err)
	}
	if _, err := VerifyEventAck(keys, raw, "d2"); !errors.Is(err, ErrWrongDevice) {
		t.Fatalf("ander apparaat: %v", err)
	}
	// Een hogere ack_seq (de telefoon die de outbox wil leegmaken) breekt de handtekening.
	forged := ack
	forged.AckSeq = 500
	raw, _ = json.Marshal(forged)
	if _, err := VerifyEventAck(keys, raw, "d1"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("aangepaste ack_seq: %v", err)
	}
	// Dezelfde bytes met een ander domein (bijvoorbeeld als relaytoken) zijn niet geldig.
	sig, _ := SignObject(s.Key, DomainRelay, EventAck{DeviceID: "d1", AckSeq: 500, TS: "2026-11-30T09:00:00Z", KeyID: "k1"})
	raw, _ = json.Marshal(EventAck{DeviceID: "d1", AckSeq: 500, TS: "2026-11-30T09:00:00Z", KeyID: "k1", Signature: sig})
	if _, err := VerifyEventAck(keys, raw, "d1"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("ander domein: %v", err)
	}
}
