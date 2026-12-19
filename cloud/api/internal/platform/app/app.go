// Package app bevat Deps: alles wat een domeinpakket nodig heeft om zijn routes te registreren.
//
// Elk domeinpakket heeft precies één ingang:
//
//	func Register(mux *http.ServeMux, d *app.Deps)
//
// cmd/api/main.go roept die aan. Zo hoeven parallel werkende ontwikkelaars (of agents) geen
// gedeelde bestanden aan te passen: nieuwe routes komen in het eigen pakket.
package app

import (
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Deps zijn de gedeelde afhankelijkheden.
type Deps struct {
	Config  config.Config
	Log     *slog.Logger
	DB      db.Pool            // inlog als app-rol (RLS); nil als er (in dev) geen database is
	Auth    auth.Authenticator // medewerkers
	Devices auth.DeviceLookup  // apparaatstatus voor RequireDevice; nil = alleen het token
	Dev     *auth.DevIssuer    // alleen in dev/test, anders nil
	Signer  signing.Signer     // huidige cloudsleutel
	Keys    signing.KeySet     // alle geldige publieke cloudsleutels (incl. de huidige)
	Now     func() time.Time
}

// Staff beschermt een handler: alleen medewerkers, eventueel met een van de gegeven rollen.
func (d *Deps) Staff(h httpx.HandlerFunc, roles ...string) http.Handler {
	return httpx.Chain(httpx.Handle(h), auth.RequireStaff(d.Auth, roles...))
}

// Writer is Staff voor routes die gegevens wijzigen (admin en begeleider).
func (d *Deps) Writer(h httpx.HandlerFunc) http.Handler { return d.Staff(h, auth.Writers...) }

// Admin is Staff voor beheerroutes.
func (d *Deps) Admin(h httpx.HandlerFunc) http.Handler { return d.Staff(h, auth.RoleAdmin) }

// Device beschermt een handler: alleen apparaten met een geldig apparaattoken.
func (d *Deps) Device(h httpx.HandlerFunc) http.Handler {
	return httpx.Chain(httpx.Handle(h), auth.RequireDevice(func() signing.KeySet { return d.Keys }, d.Devices, d.Now))
}

// Public is een handler zonder inloggen (bijv. koppelen of de uitdaging voor apparaten).
func (d *Deps) Public(h httpx.HandlerFunc) http.Handler { return httpx.Handle(h) }

// LoadSigning maakt de signer en de sleutelset uit de configuratie. Zonder sleutel in dev of
// test wordt een tijdelijke sleutel gemaakt (apparaten moeten dan na elke herstart opnieuw
// de publieke sleutel krijgen); in prod is een sleutel verplicht (zie config.Load).
func LoadSigning(cfg config.Config, log *slog.Logger) (signing.Signer, signing.KeySet, error) {
	var s signing.Signer
	if cfg.SigningKeySeed != "" {
		key, err := signing.ParseSeed(cfg.SigningKeySeed)
		if err != nil {
			return s, nil, fmt.Errorf("CLOUD_SIGNING_KEY: %w", err)
		}
		s = signing.Signer{KeyID: cfg.SigningKeyID, Key: key}
		if s.KeyID == "" {
			s.KeyID = "cloud-" + signing.KeyFingerprint(s.Public())
		}
	} else {
		if !cfg.IsDev() {
			return s, nil, fmt.Errorf("CLOUD_SIGNING_KEY ontbreekt")
		}
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return s, nil, err
		}
		s = signing.Signer{Key: key}
		s.KeyID = "dev-" + signing.KeyFingerprint(s.Public())
		log.Warn("tijdelijke ondertekensleutel gemaakt; zet CLOUD_SIGNING_KEY voor een vaste sleutel", "key_id", s.KeyID)
	}
	keys := signing.KeySet{s.KeyID: s.Public()}
	for id, enc := range cfg.ExtraPublicKeys {
		pub, err := signing.ParsePublicKey(enc)
		if err != nil {
			return s, nil, fmt.Errorf("CLOUD_PUBLIC_KEYS %s: %w", id, err)
		}
		if _, dup := keys[id]; dup {
			return s, nil, fmt.Errorf("CLOUD_PUBLIC_KEYS: key_id %s komt dubbel voor", id)
		}
		keys[id] = pub
	}
	return s, keys, nil
}

// PublicKey is één publieke cloudsleutel zoals GET /v1/cloud-keys hem teruggeeft.
type PublicKey struct {
	KeyID       string `json:"key_id"`
	Algorithm   string `json:"alg"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
	Current     bool   `json:"current"`
}

// PublicKeys geeft de sleutelset voor publicatie, huidige sleutel eerst.
func (d *Deps) PublicKeys() []PublicKey {
	out := []PublicKey{{KeyID: d.Signer.KeyID, Algorithm: "Ed25519", PublicKey: signing.EncodePublicKey(d.Signer.Public()),
		Fingerprint: signing.KeyFingerprint(d.Signer.Public()), Current: true}}
	for id, pub := range d.Keys {
		if id == d.Signer.KeyID {
			continue
		}
		out = append(out, PublicKey{KeyID: id, Algorithm: "Ed25519", PublicKey: signing.EncodePublicKey(pub),
			Fingerprint: signing.KeyFingerprint(pub)})
	}
	sort.Slice(out[1:], func(i, j int) bool { return out[1+i].KeyID < out[1+j].KeyID })
	return out
}
