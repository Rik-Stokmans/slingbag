// Package auth regelt wie een verzoek doet: medewerkers (OIDC-JWT van Entra External ID of,
// alleen in dev, een lokaal uitgegeven token) en apparaten (apparaattoken, zie internal/signing).
//
// De middleware zet een Identity in de context. Domeinpakketten lezen die met FromContext en
// geven Identity.Scope() door aan db.WithOrgTx.
package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Rollen van medewerkers.
const (
	RoleAdmin      = "admin"
	RoleBegeleider = "begeleider"
	RoleReadOnly   = "alleen_lezen"
)

// Roles zijn alle medewerkersrollen.
var Roles = []string{RoleAdmin, RoleBegeleider, RoleReadOnly}

// ValidRole meldt of r een bestaande medewerkersrol is.
func ValidRole(r string) bool { return slices.Contains(Roles, r) }

// Soorten identiteit.
const (
	KindStaff  = "medewerker"
	KindDevice = "apparaat"
)

// Identity is de ingelogde medewerker of het apparaat.
type Identity struct {
	Kind     string `json:"kind"`
	UserID   string `json:"user_id,omitempty"`
	OrgID    string `json:"org_id"`
	Role     string `json:"role,omitempty"`
	Email    string `json:"email,omitempty"`
	Name     string `json:"name,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	ClientID string `json:"client_id,omitempty"`
}

// Scope geeft de databasescope voor db.WithOrgTx.
func (i Identity) Scope() db.Scope {
	if i.Kind == KindDevice {
		return db.Scope{OrgID: i.OrgID, Role: db.RoleDevice}
	}
	return db.Scope{OrgID: i.OrgID, UserID: i.UserID, Role: i.Role}
}

// CanWrite meldt of de medewerker gegevens mag wijzigen (admin of begeleider).
func (i Identity) CanWrite() bool {
	return i.Kind == KindStaff && (i.Role == RoleAdmin || i.Role == RoleBegeleider)
}

// IsAdmin meldt of de medewerker beheerder is.
func (i Identity) IsAdmin() bool { return i.Kind == KindStaff && i.Role == RoleAdmin }

type ctxKey struct{}

// WithIdentity zet een identiteit in de context (ook handig in tests van domeinpakketten).
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext geeft de identiteit uit de context.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

// MustFromContext geeft de identiteit; alleen gebruiken achter RequireStaff of RequireDevice.
func MustFromContext(ctx context.Context) Identity {
	id, ok := FromContext(ctx)
	if !ok {
		panic("auth: geen identiteit in de context; ontbreekt de middleware?")
	}
	return id
}

// Fouten bij authenticatie.
var (
	ErrNoToken       = errors.New("auth: geen token")
	ErrInvalidToken  = errors.New("auth: ongeldig token")
	ErrNoMembership  = errors.New("auth: geen lidmaatschap")
	ErrChooseOrg     = errors.New("auth: kies een organisatie")
	ErrDeviceRevoked = errors.New("auth: apparaat ingetrokken")
	ErrUnknownDevice = errors.New("auth: onbekend apparaat")
)

// Authenticator controleert een bearer-token van een medewerker en geeft de identiteit.
// orgHint is de waarde van de header X-Org-Id (leeg als die ontbreekt) voor medewerkers
// die lid zijn van meer organisaties.
type Authenticator interface {
	Authenticate(ctx context.Context, token, orgHint string) (Identity, error)
}

// HeaderOrg kiest de organisatie voor medewerkers met meer lidmaatschappen.
const HeaderOrg = "X-Org-Id"

// BearerToken haalt het token uit "Authorization: Bearer …".
func BearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func authError(err error) *httpx.Error {
	switch {
	case errors.Is(err, ErrNoMembership):
		return httpx.Forbidden("Je hebt geen toegang tot een organisatie op dit platform.")
	case errors.Is(err, ErrChooseOrg):
		e := httpx.Forbidden("Je bent lid van meer organisaties: kies er één met de header X-Org-Id.")
		e.Code = "kies_organisatie"
		return e
	case errors.Is(err, ErrDeviceRevoked):
		return httpx.Forbidden("Dit apparaat is ontkoppeld.")
	case errors.Is(err, ErrNoToken):
		return httpx.Unauthorized("Log eerst in.")
	default:
		return httpx.Unauthorized("Je sessie is ongeldig of verlopen. Log opnieuw in.")
	}
}

// RequireStaff laat alleen ingelogde medewerkers door. Met roles erbij moet de rol daarin staan.
func RequireStaff(a Authenticator, roles ...string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := BearerToken(r)
			if token == "" {
				httpx.WriteError(w, r, authError(ErrNoToken))
				return
			}
			id, err := a.Authenticate(r.Context(), token, r.Header.Get(HeaderOrg))
			if err != nil {
				httpx.Logger(r.Context()).Info("inloggen geweigerd", "reden", err.Error())
				httpx.WriteError(w, r, authError(err))
				return
			}
			if len(roles) > 0 && !slices.Contains(roles, id.Role) {
				httpx.WriteError(w, r, httpx.Forbidden("Je rol heeft hier geen rechten voor."))
				return
			}
			ctx := WithIdentity(r.Context(), id)
			ctx = httpx.WithLogger(ctx, httpx.Logger(ctx).With("org_id", id.OrgID, "user_id", id.UserID))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Writers zijn de rollen die mogen wijzigen.
var Writers = []string{RoleAdmin, RoleBegeleider}

// RequireRole controleert de rol binnen een handler (als de route meer rollen toelaat).
func RequireRole(ctx context.Context, roles ...string) error {
	id, ok := FromContext(ctx)
	if !ok || id.Kind != KindStaff {
		return httpx.Unauthorized("Log eerst in.")
	}
	if !slices.Contains(roles, id.Role) {
		return httpx.Forbidden("Je rol heeft hier geen rechten voor.")
	}
	return nil
}

// DeviceLookup zoekt een apparaat op (bijv. met de databasefunctie slingbag_device_lookup),
// zodat een ingetrokken apparaat meteen geen toegang meer heeft.
type DeviceLookup interface {
	DeviceStatus(ctx context.Context, deviceID string) (orgID string, revoked bool, err error)
}

// RequireDevice laat alleen apparaten met een geldig apparaattoken door.
// lookup mag nil zijn (dan alleen het token); clock nil = time.Now.
func RequireDevice(keys func() signing.KeySet, lookup DeviceLookup, clock func() time.Time) httpx.Middleware {
	if clock == nil {
		clock = time.Now
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := BearerToken(r)
			if token == "" {
				httpx.WriteError(w, r, authError(ErrNoToken))
				return
			}
			claims, err := signing.VerifyDeviceToken(keys(), token, clock())
			if err != nil {
				httpx.WriteError(w, r, authError(ErrInvalidToken))
				return
			}
			if lookup != nil {
				org, revoked, err := lookup.DeviceStatus(r.Context(), claims.DeviceID)
				switch {
				case errors.Is(err, ErrUnknownDevice) || (err == nil && org != claims.OrgID):
					httpx.WriteError(w, r, authError(ErrInvalidToken))
					return
				case err != nil:
					httpx.WriteError(w, r, httpx.Internal(err))
					return
				case revoked:
					httpx.WriteError(w, r, authError(ErrDeviceRevoked))
					return
				}
			}
			id := Identity{Kind: KindDevice, OrgID: claims.OrgID, DeviceID: claims.DeviceID, ClientID: claims.ClientID}
			ctx := WithIdentity(r.Context(), id)
			ctx = httpx.WithLogger(ctx, httpx.Logger(ctx).With("org_id", id.OrgID, "device_id", id.DeviceID))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
