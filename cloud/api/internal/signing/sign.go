package signing

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// Domeinen: elk soort bericht heeft een eigen voorvoegsel, zodat een handtekening
// voor het ene soort bericht nooit geldig is voor een ander soort.
const (
	DomainSettings     = "slingbag/settings/v1"
	DomainCommand      = "slingbag/command/v1"
	DomainChallenge    = "slingbag/challenge/v1"
	DomainDeviceAuth   = "slingbag/device-auth/v1"
	DomainDeviceToken  = "slingbag/device-token/v1"
	DomainPairingClaim = "slingbag/pairing-claim/v1"
	DomainEventBatch   = "slingbag/events/v1"
	DomainRelay        = "slingbag/relay/v1"
	DomainDeviceReport = "slingbag/device-report/v1"
	DomainEventAck     = "slingbag/event-ack/v1"
)

// SignatureField is het veld dat bij ondertekenen en controleren wordt weggelaten.
const SignatureField = "signature"

var (
	ErrBadSignature = errors.New("signing: handtekening klopt niet")
	ErrBadKey       = errors.New("signing: ongeldige sleutel")
)

// B64 is base64url zonder opvulling (RFC 4648 §5), gebruikt voor sleutels en handtekeningen.
var B64 = base64.RawURLEncoding

// SigningInput maakt de bytes die worden ondertekend: domein, één LF (0x0A), canonieke JSON.
func SigningInput(domain string, canonical []byte) []byte {
	out := make([]byte, 0, len(domain)+1+len(canonical))
	out = append(out, domain...)
	out = append(out, '\n')
	return append(out, canonical...)
}

// SignCanonical ondertekent canonieke bytes en geeft de handtekening als base64url.
func SignCanonical(key ed25519.PrivateKey, domain string, canonical []byte) string {
	return B64.EncodeToString(ed25519.Sign(key, SigningInput(domain, canonical)))
}

// VerifyCanonical controleert een base64url-handtekening over canonieke bytes.
func VerifyCanonical(pub ed25519.PublicKey, domain string, canonical []byte, signature string) error {
	if len(pub) != ed25519.PublicKeySize {
		return ErrBadKey
	}
	sig, err := B64.DecodeString(signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	if !ed25519.Verify(pub, SigningInput(domain, canonical), sig) {
		return ErrBadSignature
	}
	return nil
}

// SignObject ondertekent v (zonder veld "signature") en geeft de handtekening terug.
func SignObject(key ed25519.PrivateKey, domain string, v any) (string, error) {
	canonical, err := unsignedCanonical(v)
	if err != nil {
		return "", err
	}
	return SignCanonical(key, domain, canonical), nil
}

// VerifyObject controleert een ondertekend JSON-object: het veld "signature" wordt
// weggehaald, de rest canoniek gemaakt en tegen de handtekening gecontroleerd.
func VerifyObject(pub ed25519.PublicKey, domain string, raw []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("%w: geen JSON-object", ErrNotCanonicalizable)
	}
	sigRaw, ok := obj[SignatureField]
	if !ok {
		return ErrBadSignature
	}
	var sig string
	if err := json.Unmarshal(sigRaw, &sig); err != nil {
		return ErrBadSignature
	}
	canonical, err := unsignedCanonical(raw)
	if err != nil {
		return err
	}
	return VerifyCanonical(pub, domain, canonical, sig)
}

// UnsignedCanonical geeft de canonieke bytes van v zonder het veld "signature".
func UnsignedCanonical(v any) ([]byte, error) { return unsignedCanonical(v) }

func unsignedCanonical(v any) ([]byte, error) {
	var raw []byte
	switch t := v.(type) {
	case []byte:
		raw = t
	case json.RawMessage:
		raw = t
	default:
		var err error
		if raw, err = json.Marshal(v); err != nil {
			return nil, err
		}
	}
	// Eerst volledig controleren (dubbele sleutels, getallen, UTF-8) op de oorspronkelijke tekst.
	if _, err := Canonicalize(raw); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%w: ondertekenen kan alleen bij een JSON-object", ErrNotCanonicalizable)
	}
	delete(obj, SignatureField)
	stripped, err := json.Marshal(obj)
	if err != nil {
		return nil, err
	}
	return Canonicalize(stripped)
}

// KeyFingerprint is een korte, leesbare vingerafdruk van een publieke sleutel:
// de eerste 16 hextekens van SHA-256 over de 32 ruwe sleutelbytes.
func KeyFingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

// ParsePublicKey leest een base64url-gecodeerde Ed25519-sleutel van 32 bytes.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := B64.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, ErrBadKey
	}
	return ed25519.PublicKey(b), nil
}

// EncodePublicKey codeert een publieke sleutel als base64url zonder opvulling.
func EncodePublicKey(pub ed25519.PublicKey) string { return B64.EncodeToString(pub) }

// ParseSeed leest een privésleutel uit een seed van 32 bytes (base64url, base64 of hex).
func ParseSeed(s string) (ed25519.PrivateKey, error) {
	for _, dec := range []func(string) ([]byte, error){
		B64.DecodeString, base64.StdEncoding.DecodeString, base64.RawStdEncoding.DecodeString,
		base64.URLEncoding.DecodeString, hex.DecodeString,
	} {
		if b, err := dec(s); err == nil && len(b) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(b), nil
		}
	}
	return nil, ErrBadKey
}
