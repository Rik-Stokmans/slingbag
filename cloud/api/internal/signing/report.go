package signing

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"slices"
)

// --- apparaatrapport (bevestigingen en status) ---------------------------------------------------

// Soorten apparaatrapport.
const (
	ReportSettingsResult = "settings_result"
	ReportCommandAck     = "command_ack"
	ReportStatus         = "status"
)

// ReportKinds zijn de toegestane soorten apparaatrapport.
var ReportKinds = []string{ReportSettingsResult, ReportCommandAck, ReportStatus}

// DeviceReport is een door het apparaat ondertekend rapport: het resultaat van een
// instellingenpakket, de bevestiging van een opdracht of een status (docs/protocol.md, 7.4).
// Domein slingbag/device-report/v1, ondertekend zoals een gebeurtenissenbatch: over de
// canonieke JSON zonder het veld "signature". Zo kan een telefoon die het rapport via
// bluetooth doorgeeft, het niet aanpassen of verzinnen.
type DeviceReport struct {
	DeviceID  string          `json:"device_id"`
	Kind      string          `json:"kind"`
	Body      json.RawMessage `json:"body"`
	TS        string          `json:"ts"`
	Signature string          `json:"signature,omitempty"`
}

// SignDeviceReport vult signature in met de apparaatsleutel.
func SignDeviceReport(deviceKey ed25519.PrivateKey, r DeviceReport) (DeviceReport, error) {
	r.Signature = ""
	if len(r.Body) == 0 {
		r.Body = json.RawMessage("{}")
	}
	sig, err := SignObject(deviceKey, DomainDeviceReport, r)
	if err != nil {
		return r, err
	}
	r.Signature = sig
	return r, nil
}

// ParseDeviceReport leest een rapport streng: alleen de velden van DeviceReport, een bekende
// soort, body als object, ts in TimeFormat en een handtekening. De handtekening zelf wordt hier
// niet gecontroleerd (zie VerifyDeviceReport).
func ParseDeviceReport(raw []byte) (DeviceReport, error) {
	var r DeviceReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, ErrMalformed
	}
	if dec.More() {
		return r, ErrMalformed
	}
	body := bytes.TrimSpace(r.Body)
	if len(body) == 0 || body[0] != '{' {
		return r, fmt.Errorf("%w: body moet een object zijn", ErrMalformed)
	}
	if _, err := ParseTime(r.TS); err != nil {
		return r, fmt.Errorf("%w: ts moet een UTC-tijd zijn, zoals 2026-11-30T09:15:00Z", ErrMalformed)
	}
	if !slices.Contains(ReportKinds, r.Kind) {
		return r, fmt.Errorf("%w: onbekende soort %q", ErrMalformed, r.Kind)
	}
	if r.Signature == "" {
		return r, ErrBadSignature
	}
	return r, nil
}

// VerifyDeviceReport controleert een rapport: vorm, handtekening met de apparaatsleutel, het
// bedoelde apparaat en (als kind niet leeg is) de soort.
func VerifyDeviceReport(devicePub ed25519.PublicKey, raw []byte, deviceID, kind string) (DeviceReport, error) {
	r, err := ParseDeviceReport(raw)
	if err != nil {
		return r, err
	}
	if err := VerifyObject(devicePub, DomainDeviceReport, raw); err != nil {
		return r, err
	}
	if r.DeviceID != deviceID {
		return r, ErrWrongDevice
	}
	if kind != "" && r.Kind != kind {
		return r, fmt.Errorf("%w: verwacht soort %q, kreeg %q", ErrMalformed, kind, r.Kind)
	}
	return r, nil
}

// UnwrapReport geeft het rapport uit een bericht. Een rapport mag los komen of in een envelop
// met het veld "report" (zoals de WebSocket-boodschap {"t":"report","report":{…}} of een
// bluetooth-notify die de telefoon ongewijzigd doorstuurt).
func UnwrapReport(raw []byte) []byte {
	var env struct {
		Report json.RawMessage `json:"report"`
	}
	if json.Unmarshal(raw, &env) == nil && len(bytes.TrimSpace(env.Report)) > 0 && bytes.TrimSpace(env.Report)[0] == '{' {
		return env.Report
	}
	return raw
}
