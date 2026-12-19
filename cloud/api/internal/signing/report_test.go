package signing

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func signedReport(t *testing.T, key ed25519.PrivateKey, kind, body string) []byte {
	t.Helper()
	r, err := SignDeviceReport(key, DeviceReport{DeviceID: TestDeviceID, Kind: kind, Body: json.RawMessage(body), TS: "2026-11-30T09:16:05Z"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDeviceReport(t *testing.T) {
	device := ed25519.NewKeyFromSeed(TestDeviceSeed)
	pub := device.Public().(ed25519.PublicKey)
	raw := signedReport(t, device, ReportCommandAck, `{"cmd_id":"c0ffee00-1111-4222-8333-444455556666","result":"ok"}`)

	r, err := VerifyDeviceReport(pub, raw, TestDeviceID, ReportCommandAck)
	if err != nil || r.Kind != ReportCommandAck {
		t.Fatalf("geldig rapport: %+v %v", r, err)
	}
	// Witruimte en sleutelvolgorde maken niet uit (canoniek).
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	pretty, _ := json.MarshalIndent(obj, "", "   ")
	if _, err := VerifyDeviceReport(pub, pretty, TestDeviceID, ""); err != nil {
		t.Fatalf("zelfde rapport met witruimte: %v", err)
	}
	// Ander apparaat, andere soort.
	if _, err := VerifyDeviceReport(pub, raw, "ander-apparaat", ReportCommandAck); !errors.Is(err, ErrWrongDevice) {
		t.Fatalf("ander apparaat: %v", err)
	}
	if _, err := VerifyDeviceReport(pub, raw, TestDeviceID, ReportStatus); !errors.Is(err, ErrMalformed) {
		t.Fatalf("andere soort: %v", err)
	}
	// Body aangepast door de telefoon: handtekening klopt niet meer.
	tampered := []byte(strings.Replace(string(raw), `"result":"ok"`, `"result":"fout"`, 1))
	if _, err := VerifyDeviceReport(pub, tampered, TestDeviceID, ""); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("aangepast rapport: %v", err)
	}
	// Met een andere sleutel ondertekend.
	_, other, _ := ed25519.GenerateKey(nil)
	if _, err := VerifyDeviceReport(pub, signedReport(t, other, ReportCommandAck, `{}`), TestDeviceID, ""); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("andere sleutel: %v", err)
	}
	// Een handtekening uit een ander domein (gebeurtenissen) geldt niet.
	unsigned, _ := UnsignedCanonical(raw)
	foreign := SignCanonical(device, DomainEventBatch, unsigned)
	obj["signature"] = foreign
	swapped, _ := json.Marshal(obj)
	if _, err := VerifyDeviceReport(pub, swapped, TestDeviceID, ""); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("handtekening uit ander domein: %v", err)
	}
	// Vorm: zonder handtekening, onbekend veld, onbekende soort, ongeldige tijd, body geen object.
	for name, bad := range map[string]string{
		"zonder handtekening": `{"device_id":"` + TestDeviceID + `","kind":"status","body":{},"ts":"2026-11-30T09:16:05Z"}`,
		"onbekend veld":       `{"device_id":"x","kind":"status","body":{},"ts":"2026-11-30T09:16:05Z","signature":"a","extra":1}`,
		"onbekende soort":     `{"device_id":"x","kind":"iets","body":{},"ts":"2026-11-30T09:16:05Z","signature":"a"}`,
		"tijd met offset":     `{"device_id":"x","kind":"status","body":{},"ts":"2026-11-30T10:16:05+01:00","signature":"a"}`,
		"body geen object":    `{"device_id":"x","kind":"status","body":[1],"ts":"2026-11-30T09:16:05Z","signature":"a"}`,
	} {
		if _, err := ParseDeviceReport([]byte(bad)); err == nil {
			t.Errorf("%s: geaccepteerd", name)
		}
	}
}

func TestUnwrapReport(t *testing.T) {
	inner := `{"device_id":"d","kind":"status","body":{},"ts":"2026-11-30T09:16:05Z","signature":"s"}`
	if got := string(UnwrapReport([]byte(`{"t":"report","report":` + inner + `}`))); got != inner {
		t.Fatalf("envelop: %s", got)
	}
	if got := string(UnwrapReport([]byte(inner))); got != inner {
		t.Fatalf("los rapport: %s", got)
	}
}
