package signing

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TimeFormat is het tijdformaat in ondertekende berichten: RFC 3339 in UTC, hele seconden, met "Z".
const TimeFormat = "2006-01-02T15:04:05Z"

// FormatTime zet een tijd om naar TimeFormat.
func FormatTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(TimeFormat) }

// ParseTime leest een tijd in TimeFormat.
func ParseTime(s string) (time.Time, error) { return time.Parse(TimeFormat, s) }

var (
	ErrExpired       = errors.New("signing: verlopen")
	ErrWrongDevice   = errors.New("signing: bedoeld voor een ander apparaat")
	ErrMalformed     = errors.New("signing: onjuist opgebouwd bericht")
	ErrUnknownKey    = errors.New("signing: onbekende sleutel")
	ErrNotCanonical  = errors.New("signing: token is niet canoniek")
	ErrNotYetValid   = errors.New("signing: nog niet geldig")
	ErrClockRequired = errors.New("signing: tijd onbekend")
)

// KeySet is een verzameling publieke cloudsleutels op key_id (voor sleutelrotatie).
type KeySet map[string]ed25519.PublicKey

func (ks KeySet) lookup(keyID string) (ed25519.PublicKey, error) {
	pub, ok := ks[keyID]
	if !ok {
		return nil, ErrUnknownKey
	}
	return pub, nil
}

// Signer bevat de privésleutel van de cloud met zijn key_id.
type Signer struct {
	KeyID string
	Key   ed25519.PrivateKey
}

// Public geeft de publieke sleutel van de signer.
func (s Signer) Public() ed25519.PublicKey { return s.Key.Public().(ed25519.PublicKey) }

// --- (b) instellingenpakket -----------------------------------------------------------

// SettingsPackage is een ondertekend instellingenpakket voor één apparaat.
type SettingsPackage struct {
	DeviceID  string          `json:"device_id"`
	Version   int64           `json:"version"`
	IssuedAt  string          `json:"issued_at"`
	Payload   json.RawMessage `json:"payload"`
	KeyID     string          `json:"key_id"`
	Signature string          `json:"signature,omitempty"`
}

// SignSettings vult key_id en signature in.
func (s Signer) SignSettings(p SettingsPackage) (SettingsPackage, error) {
	p.KeyID = s.KeyID
	p.Signature = ""
	sig, err := SignObject(s.Key, DomainSettings, p)
	if err != nil {
		return p, err
	}
	p.Signature = sig
	return p, nil
}

// VerifySettings controleert een instellingenpakket zoals de Pi dat doet: handtekening,
// bedoeld apparaat en een versie die hoger is dan de huidige.
func VerifySettings(keys KeySet, raw []byte, deviceID string, currentVersion int64) (SettingsPackage, error) {
	var p SettingsPackage
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, ErrMalformed
	}
	pub, err := keys.lookup(p.KeyID)
	if err != nil {
		return p, err
	}
	if err := VerifyObject(pub, DomainSettings, raw); err != nil {
		return p, err
	}
	if p.DeviceID != deviceID {
		return p, ErrWrongDevice
	}
	if p.Version <= currentVersion {
		return p, fmt.Errorf("%w: versie %d is niet nieuwer dan %d", ErrMalformed, p.Version, currentVersion)
	}
	return p, nil
}

// --- (d) opdrachttoken ------------------------------------------------------------------

// CommandToken is een kortlevende, ondertekende live-opdracht.
type CommandToken struct {
	CmdID     string          `json:"cmd_id"`
	DeviceID  string          `json:"device_id"`
	Command   string          `json:"command"`
	Args      json.RawMessage `json:"args"`
	IssuedAt  string          `json:"issued_at"`
	ExpiresAt string          `json:"expires_at"`
	KeyID     string          `json:"key_id"`
	Signature string          `json:"signature,omitempty"`
}

// Commands zijn de toegestane live-opdrachten.
var Commands = []string{"volume", "hulp_begeleider", "profiel", "uitnodigen", "stop"}

// SignCommand vult key_id en signature in.
func (s Signer) SignCommand(c CommandToken) (CommandToken, error) {
	c.KeyID = s.KeyID
	c.Signature = ""
	if len(c.Args) == 0 {
		c.Args = json.RawMessage("{}")
	}
	sig, err := SignObject(s.Key, DomainCommand, c)
	if err != nil {
		return c, err
	}
	c.Signature = sig
	return c, nil
}

// ClockSkew is de toegestane klokafwijking bij het controleren van geldigheidstijden.
const ClockSkew = 120 * time.Second

// VerifyCommand controleert een opdrachttoken: handtekening, apparaat en geldigheid.
// Dubbele cmd_id's afwijzen (replay) is de taak van de ontvanger.
func VerifyCommand(keys KeySet, raw []byte, deviceID string, now time.Time) (CommandToken, error) {
	var c CommandToken
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, ErrMalformed
	}
	pub, err := keys.lookup(c.KeyID)
	if err != nil {
		return c, err
	}
	if err := VerifyObject(pub, DomainCommand, raw); err != nil {
		return c, err
	}
	if c.DeviceID != deviceID {
		return c, ErrWrongDevice
	}
	if err := checkWindow(c.IssuedAt, c.ExpiresAt, now); err != nil {
		return c, err
	}
	return c, nil
}

func checkWindow(issued, expires string, now time.Time) error {
	iat, err1 := ParseTime(issued)
	exp, err2 := ParseTime(expires)
	if err1 != nil || err2 != nil || !exp.After(iat) {
		return ErrMalformed
	}
	if now.Add(ClockSkew).Before(iat) {
		return ErrNotYetValid
	}
	if now.Add(-ClockSkew).After(exp) {
		return ErrExpired
	}
	return nil
}

// --- (a) uitdaging en apparaatbewijs ----------------------------------------------------

// Challenge is een door de cloud ondertekende uitdaging; de cloud hoeft hem niet op te slaan.
type Challenge struct {
	DeviceID  string `json:"device_id"`
	Nonce     string `json:"nonce"`
	ExpiresAt string `json:"expires_at"`
	KeyID     string `json:"key_id"`
	Signature string `json:"signature,omitempty"`
}

// SignChallenge vult key_id en signature in.
func (s Signer) SignChallenge(c Challenge) (Challenge, error) {
	c.KeyID = s.KeyID
	c.Signature = ""
	sig, err := SignObject(s.Key, DomainChallenge, c)
	if err != nil {
		return c, err
	}
	c.Signature = sig
	return c, nil
}

// ChallengeResponse is het antwoord van het apparaat: de volledige uitdaging (met de
// handtekening van de cloud) en de handtekening van het apparaat daarover.
type ChallengeResponse struct {
	Challenge       Challenge `json:"challenge"`
	DeviceSignature string    `json:"device_signature"`
}

// SignChallengeResponse maakt het antwoord met de apparaatsleutel.
func SignChallengeResponse(deviceKey ed25519.PrivateKey, c Challenge) (ChallengeResponse, error) {
	canonical, err := Marshal(c)
	if err != nil {
		return ChallengeResponse{}, err
	}
	return ChallengeResponse{Challenge: c, DeviceSignature: SignCanonical(deviceKey, DomainDeviceAuth, canonical)}, nil
}

// VerifyChallengeResponse controleert eerst de eigen cloudhandtekening en de geldigheid,
// daarna de handtekening van het apparaat met diens geregistreerde publieke sleutel.
func VerifyChallengeResponse(keys KeySet, devicePub ed25519.PublicKey, r ChallengeResponse, now time.Time) error {
	pub, err := keys.lookup(r.Challenge.KeyID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(r.Challenge)
	if err != nil {
		return err
	}
	if err := VerifyObject(pub, DomainChallenge, raw); err != nil {
		return err
	}
	exp, err := ParseTime(r.Challenge.ExpiresAt)
	if err != nil {
		return ErrMalformed
	}
	if now.After(exp) {
		return ErrExpired
	}
	canonical, err := Marshal(r.Challenge)
	if err != nil {
		return err
	}
	return VerifyCanonical(devicePub, DomainDeviceAuth, canonical, r.DeviceSignature)
}

// --- apparaattoken -------------------------------------------------------------------------

// DeviceTokenPrefix staat voor elk apparaattoken: "sbd1.<claims>.<handtekening>".
const DeviceTokenPrefix = "sbd1"

// DeviceClaims staan in een apparaattoken.
type DeviceClaims struct {
	DeviceID string `json:"device_id"`
	OrgID    string `json:"org_id"`
	ClientID string `json:"client_id,omitempty"`
	IssuedAt string `json:"iat"`
	Expires  string `json:"exp"`
	KeyID    string `json:"key_id"`
}

// IssueDeviceToken maakt een kortlevend apparaattoken.
func (s Signer) IssueDeviceToken(c DeviceClaims) (string, error) {
	c.KeyID = s.KeyID
	canonical, err := Marshal(c)
	if err != nil {
		return "", err
	}
	sig := SignCanonical(s.Key, DomainDeviceToken, canonical)
	return DeviceTokenPrefix + "." + B64.EncodeToString(canonical) + "." + sig, nil
}

// VerifyDeviceToken controleert een apparaattoken en geeft de claims terug.
func VerifyDeviceToken(keys KeySet, token string, now time.Time) (DeviceClaims, error) {
	var c DeviceClaims
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != DeviceTokenPrefix {
		return c, ErrMalformed
	}
	canonical, err := B64.DecodeString(parts[1])
	if err != nil {
		return c, ErrMalformed
	}
	if !IsCanonical(canonical) {
		return c, ErrNotCanonical
	}
	dec := json.NewDecoder(bytes.NewReader(canonical))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, ErrMalformed
	}
	pub, err := keys.lookup(c.KeyID)
	if err != nil {
		return c, err
	}
	if err := VerifyCanonical(pub, DomainDeviceToken, canonical, parts[2]); err != nil {
		return c, err
	}
	if err := checkWindow(c.IssuedAt, c.Expires, now); err != nil {
		return c, err
	}
	// Voor tokens geen speling na de vervaltijd: de cloud en de API delen dezelfde klok.
	if exp, _ := ParseTime(c.Expires); now.After(exp) {
		return c, ErrExpired
	}
	return c, nil
}

// --- (a) koppelen ----------------------------------------------------------------------------

// PairingClaim is het koppelverzoek van het apparaat. Met proof bewijst het apparaat
// dat het de privésleutel bij public_key heeft.
type PairingClaim struct {
	Code       string          `json:"code"`
	PublicKey  string          `json:"public_key"`
	DeviceInfo json.RawMessage `json:"device_info"`
	Proof      string          `json:"proof,omitempty"`
}

// claimProofBody is wat het apparaat ondertekent bij het koppelen.
type claimProofBody struct {
	Code      string `json:"code"`
	PublicKey string `json:"public_key"`
}

// SignPairingClaim vult proof in met de privésleutel van het apparaat.
func SignPairingClaim(deviceKey ed25519.PrivateKey, c PairingClaim) (PairingClaim, error) {
	c.PublicKey = EncodePublicKey(deviceKey.Public().(ed25519.PublicKey))
	canonical, err := Marshal(claimProofBody{Code: NormalizePairingCode(c.Code), PublicKey: c.PublicKey})
	if err != nil {
		return c, err
	}
	c.Proof = SignCanonical(deviceKey, DomainPairingClaim, canonical)
	return c, nil
}

// VerifyPairingClaim controleert het bezitsbewijs en geeft de publieke sleutel terug.
func VerifyPairingClaim(c PairingClaim) (ed25519.PublicKey, error) {
	pub, err := ParsePublicKey(c.PublicKey)
	if err != nil {
		return nil, err
	}
	canonical, err := Marshal(claimProofBody{Code: NormalizePairingCode(c.Code), PublicKey: c.PublicKey})
	if err != nil {
		return nil, err
	}
	if err := VerifyCanonical(pub, DomainPairingClaim, canonical, c.Proof); err != nil {
		return nil, err
	}
	return pub, nil
}

// PairingAlphabet is Crockford-base32 zonder I, L, O en U: geen verwarring bij overtypen.
const PairingAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NormalizePairingCode maakt hoofdletters, haalt streepjes en spaties weg en
// vervangt verwarrende tekens (O→0, I/L→1).
func NormalizePairingCode(code string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(code) {
		switch r {
		case '-', ' ':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// --- relaytoken (bluetooth) ---------------------------------------------------------------------

// RelayToken geeft een telefoon kort toestemming om via bluetooth iets te lezen dat niet
// ondertekend is door de cloud (nu alleen het logboek: scope "log").
type RelayToken struct {
	DeviceID  string   `json:"device_id"`
	Scope     []string `json:"scope"`
	IssuedAt  string   `json:"issued_at"`
	ExpiresAt string   `json:"expires_at"`
	KeyID     string   `json:"key_id"`
	Signature string   `json:"signature,omitempty"`
}

// RelayScopes zijn de toegestane scopes van een relaytoken.
var RelayScopes = []string{"log"}

// SignRelayToken vult key_id en signature in.
func (s Signer) SignRelayToken(t RelayToken) (RelayToken, error) {
	t.KeyID = s.KeyID
	t.Signature = ""
	sig, err := SignObject(s.Key, DomainRelay, t)
	if err != nil {
		return t, err
	}
	t.Signature = sig
	return t, nil
}

// VerifyRelayToken controleert een relaytoken: handtekening, apparaat, scope en geldigheid.
func VerifyRelayToken(keys KeySet, raw []byte, deviceID, scope string, now time.Time) (RelayToken, error) {
	var t RelayToken
	if err := json.Unmarshal(raw, &t); err != nil {
		return t, ErrMalformed
	}
	pub, err := keys.lookup(t.KeyID)
	if err != nil {
		return t, err
	}
	if err := VerifyObject(pub, DomainRelay, raw); err != nil {
		return t, err
	}
	if t.DeviceID != deviceID {
		return t, ErrWrongDevice
	}
	found := false
	for _, s := range t.Scope {
		found = found || s == scope
	}
	if !found {
		return t, fmt.Errorf("%w: scope %q ontbreekt", ErrMalformed, scope)
	}
	return t, checkWindow(t.IssuedAt, t.ExpiresAt, now)
}

// --- (c) gebeurtenissen via relay ---------------------------------------------------------------

// SignEventBatch ondertekent een gebeurtenissenbatch met de apparaatsleutel (verplicht bij relay).
func SignEventBatch(deviceKey ed25519.PrivateKey, batch json.RawMessage) (string, error) {
	return SignObject(deviceKey, DomainEventBatch, batch)
}

// VerifyEventBatch controleert de apparaathandtekening van een batch.
func VerifyEventBatch(devicePub ed25519.PublicKey, raw []byte) error {
	return VerifyObject(devicePub, DomainEventBatch, raw)
}

// --- bevestiging van gebeurtenissen ---------------------------------------------------------------

// EventAck is de door de cloud ondertekende bevestiging van een gebeurtenissenbatch: alles t/m
// AckSeq staat in de cloud. De Pi haalt gebeurtenissen pas uit zijn outbox na zo'n bevestiging,
// ook als die via de telefoon binnenkomt; zo kan een telefoon de outbox niet leegmaken zonder af te
// leveren (docs/protocol.md, 6.2 en 8.5).
type EventAck struct {
	DeviceID  string `json:"device_id"`
	AckSeq    int64  `json:"ack_seq"`
	TS        string `json:"ts"`
	KeyID     string `json:"key_id"`
	Signature string `json:"signature,omitempty"`
}

// SignEventAck vult key_id en signature in.
func (s Signer) SignEventAck(a EventAck) (EventAck, error) {
	a.KeyID = s.KeyID
	a.Signature = ""
	sig, err := SignObject(s.Key, DomainEventAck, a)
	if err != nil {
		return a, err
	}
	a.Signature = sig
	return a, nil
}

// VerifyEventAck controleert een bevestiging zoals de Pi dat doet: handtekening, apparaat en een
// niet-negatieve ack_seq.
func VerifyEventAck(keys KeySet, raw []byte, deviceID string) (EventAck, error) {
	var a EventAck
	if err := json.Unmarshal(raw, &a); err != nil {
		return a, ErrMalformed
	}
	pub, err := keys.lookup(a.KeyID)
	if err != nil {
		return a, err
	}
	if err := VerifyObject(pub, DomainEventAck, raw); err != nil {
		return a, err
	}
	if a.DeviceID != deviceID {
		return a, ErrWrongDevice
	}
	if a.AckSeq < 0 {
		return a, ErrMalformed
	}
	if _, err := ParseTime(a.TS); err != nil {
		return a, ErrMalformed
	}
	return a, nil
}
