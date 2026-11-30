package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// OIDCClaims zijn de velden uit een OIDC-token die wij gebruiken.
type OIDCClaims struct {
	Issuer  string
	Subject string
	Email   string
	Name    string
	// EmailVerified is false als de aanbieder email_verified=false meldt; ontbreekt de claim,
	// dan geldt het e-mailadres als geverifieerd (Entra External ID verifieert e-mail bij aanmelden).
	EmailVerified bool
}

// OIDCVerifier controleert JWT's van een OIDC-aanbieder (Entra External ID) met diens JWKS.
type OIDCVerifier struct {
	Issuer   string
	Audience string
	JWKSURL  string
	Client   *http.Client
	Leeway   time.Duration
	CacheTTL time.Duration

	mu        sync.Mutex
	keys      map[string]any
	fetchedAt time.Time
}

// NewOIDCVerifier maakt een verifier met redelijke standaardwaarden.
func NewOIDCVerifier(issuer, audience, jwksURL string) *OIDCVerifier {
	return &OIDCVerifier{Issuer: issuer, Audience: audience, JWKSURL: jwksURL,
		Client: &http.Client{Timeout: 10 * time.Second}, Leeway: time.Minute, CacheTTL: time.Hour}
}

// minRefetch voorkomt dat onbekende kid's de JWKS-server overspoelen.
const minRefetch = time.Minute

// Verify controleert handtekening, issuer, audience en geldigheid en geeft de claims.
func (v *OIDCVerifier) Verify(ctx context.Context, token string) (OIDCClaims, error) {
	parser := jwt.NewParser(
		jwt.WithValidMethods([]string{"RS256", "ES256"}),
		jwt.WithIssuer(v.Issuer),
		jwt.WithAudience(v.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithLeeway(v.Leeway),
	)
	claims := jwt.MapClaims{}
	_, err := parser.ParseWithClaims(token, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return v.key(ctx, kid)
	})
	if err != nil {
		return OIDCClaims{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return OIDCClaims{}, fmt.Errorf("%w: sub ontbreekt", ErrInvalidToken)
	}
	out := OIDCClaims{Issuer: v.Issuer, Subject: sub}
	out.Email, _ = claims["email"].(string)
	if out.Email == "" {
		if emails, ok := claims["emails"].([]any); ok && len(emails) > 0 {
			out.Email, _ = emails[0].(string)
		}
	}
	out.Name, _ = claims["name"].(string)
	out.EmailVerified = true
	if v, ok := claims["email_verified"].(bool); ok && !v {
		out.EmailVerified = false
	}
	return out, nil
}

func (v *OIDCVerifier) key(ctx context.Context, kid string) (any, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	stale := time.Since(v.fetchedAt) > v.CacheTTL
	if k, ok := v.keys[kid]; ok && !stale {
		return k, nil
	}
	if !stale && time.Since(v.fetchedAt) < minRefetch {
		return nil, errors.New("onbekende sleutel (kid)")
	}
	keys, err := fetchJWKS(ctx, v.Client, v.JWKSURL)
	if err != nil {
		if k, ok := v.keys[kid]; ok {
			return k, nil // oude sleutel blijft bruikbaar als de JWKS-server even weg is
		}
		return nil, err
	}
	v.keys, v.fetchedAt = keys, time.Now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("onbekende sleutel (kid)")
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func fetchJWKS(ctx context.Context, client *http.Client, url string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jwks ophalen: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jwks ophalen: status %d", resp.StatusCode)
	}
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("jwks lezen: %w", err)
	}
	out := map[string]any{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		if key, err := parseJWK(k); err == nil {
			out[k.Kid] = key
		}
	}
	return out, nil
}

func b64int(s string) (*big.Int, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	return new(big.Int).SetBytes(b), nil
}

func parseJWK(k jwk) (any, error) {
	switch k.Kty {
	case "RSA":
		n, err1 := b64int(k.N)
		e, err2 := b64int(k.E)
		if err1 != nil || err2 != nil || !e.IsInt64() || n.BitLen() < 2048 {
			return nil, errors.New("ongeldige RSA-sleutel")
		}
		return &rsa.PublicKey{N: n, E: int(e.Int64())}, nil
	case "EC":
		if k.Crv != "P-256" {
			return nil, errors.New("alleen P-256 wordt ondersteund")
		}
		x, err1 := base64.RawURLEncoding.DecodeString(k.X)
		y, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		if err1 != nil || err2 != nil || len(x) != 32 || len(y) != 32 {
			return nil, errors.New("ongeldige EC-sleutel")
		}
		// ParseUncompressedPublicKey controleert ook of het punt op de curve ligt.
		return ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...))
	}
	return nil, fmt.Errorf("sleuteltype %q niet ondersteund", k.Kty)
}
