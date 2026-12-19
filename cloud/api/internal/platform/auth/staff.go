package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// DevIssuerName staat als iss in lokaal uitgegeven ontwikkeltokens.
const DevIssuerName = "slingbag-dev"

const devAudience = "slingbag-api"

// DevIssuer geeft in API_ENV=dev lokale tokens uit (HS256) en controleert ze.
// Deze tokens dragen de identiteit zelf; er is geen OIDC-aanbieder nodig.
type DevIssuer struct {
	secret []byte
	TTL    time.Duration
	Now    func() time.Time

	demo *demoState // gezet door EnableDemo: de ontwikkel-login vraagt dan om het demowachtwoord
}

// NewDevIssuer maakt een issuer; met een leeg geheim wordt een willekeurig geheim gekozen
// (tokens vervallen dan bij een herstart).
func NewDevIssuer(secret string) *DevIssuer {
	b := []byte(secret)
	if len(b) == 0 {
		b = make([]byte, 32)
		_, _ = rand.Read(b)
	}
	return &DevIssuer{secret: b, TTL: 12 * time.Hour, Now: time.Now}
}

type devClaims struct {
	OrgID string `json:"org_id"`
	Role  string `json:"role"`
	Email string `json:"email,omitempty"`
	Name  string `json:"name,omitempty"`
	jwt.RegisteredClaims
}

// Issue maakt een token voor een identiteit en geeft ook de vervaltijd.
func (d *DevIssuer) Issue(id Identity) (string, time.Time, error) {
	now := d.Now()
	exp := now.Add(d.TTL)
	claims := devClaims{OrgID: id.OrgID, Role: id.Role, Email: id.Email, Name: id.Name,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer: DevIssuerName, Subject: id.UserID, Audience: jwt.ClaimStrings{devAudience},
			IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(exp),
		}}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(d.secret)
	return token, exp, err
}

// Verify controleert een ontwikkeltoken.
func (d *DevIssuer) Verify(token string) (Identity, error) {
	var c devClaims
	_, err := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}), jwt.WithIssuer(DevIssuerName),
		jwt.WithAudience(devAudience), jwt.WithExpirationRequired(), jwt.WithTimeFunc(d.Now)).
		ParseWithClaims(token, &c, func(*jwt.Token) (any, error) { return d.secret, nil })
	if err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if c.Subject == "" || c.OrgID == "" || !ValidRole(c.Role) {
		return Identity{}, fmt.Errorf("%w: onvolledige claims", ErrInvalidToken)
	}
	return Identity{Kind: KindStaff, UserID: c.Subject, OrgID: c.OrgID, Role: c.Role, Email: c.Email, Name: c.Name}, nil
}

// Membership is één lidmaatschap van een medewerker.
type Membership struct {
	UserID string
	OrgID  string
	Role   string
}

// MembershipSource zoekt de lidmaatschappen bij een OIDC-identiteit.
type MembershipSource interface {
	Memberships(ctx context.Context, issuer, subject string) ([]Membership, error)
}

// InvitationClaimer koppelt openstaande uitnodigingen (op e-mailadres) aan een OIDC-identiteit.
// Een MembershipSource die dit ook implementeert, wordt bij elke login gebruikt om nieuwe
// uitnodigingen op te pakken voordat de lidmaatschappen worden opgezocht.
type InvitationClaimer interface {
	ClaimInvitations(ctx context.Context, issuer, subject, email string) (int, error)
}

// InviteIssuer staat als oidc_issuer in users zolang een medewerker alleen is uitgenodigd.
const InviteIssuer = "uitnodiging"

// DBMemberships zoekt lidmaatschappen via de databasefunctie slingbag_find_memberships.
type DBMemberships struct{ Pool db.Querier }

// ClaimInvitations implementeert InvitationClaimer met slingbag_claim_invitations.
func (m DBMemberships) ClaimInvitations(ctx context.Context, issuer, subject, email string) (int, error) {
	return ClaimInvitations(ctx, m.Pool, issuer, subject, email)
}

// Querier is wat ClaimInvitations nodig heeft: een pool, verbinding of transactie.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ClaimInvitations roept slingbag_claim_invitations aan en geeft het aantal gekoppelde lidmaatschappen.
func ClaimInvitations(ctx context.Context, q Querier, issuer, subject, email string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT slingbag_claim_invitations($1, $2, $3)`, issuer, subject, email).Scan(&n)
	return n, err
}

// Memberships implementeert MembershipSource.
func (m DBMemberships) Memberships(ctx context.Context, issuer, subject string) ([]Membership, error) {
	rows, err := m.Pool.Query(ctx, `SELECT user_id::text, org_id::text, role FROM slingbag_find_memberships($1, $2)`, issuer, subject)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Membership, error) {
		var ms Membership
		err := r.Scan(&ms.UserID, &ms.OrgID, &ms.Role)
		return ms, err
	})
}

// StaffAuthenticator combineert OIDC (productie) en ontwikkeltokens (alleen dev).
type StaffAuthenticator struct {
	OIDC        *OIDCVerifier // nil = OIDC uit
	Dev         *DevIssuer    // nil = ontwikkeltokens uit (altijd nil in prod)
	Memberships MembershipSource
}

// Authenticate implementeert Authenticator.
func (s *StaffAuthenticator) Authenticate(ctx context.Context, token, orgHint string) (Identity, error) {
	if token == "" {
		return Identity{}, ErrNoToken
	}
	var peek jwt.RegisteredClaims
	if _, _, err := jwt.NewParser().ParseUnverified(token, &peek); err != nil {
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	if peek.Issuer == DevIssuerName {
		if s.Dev == nil {
			return Identity{}, fmt.Errorf("%w: ontwikkeltokens zijn uitgeschakeld", ErrInvalidToken)
		}
		id, err := s.Dev.Verify(token)
		if err != nil {
			return Identity{}, err
		}
		if orgHint != "" && orgHint != id.OrgID {
			return Identity{}, ErrNoMembership
		}
		return s.checkDevMembership(ctx, id)
	}
	if s.OIDC == nil {
		return Identity{}, fmt.Errorf("%w: OIDC is niet ingesteld", ErrInvalidToken)
	}
	claims, err := s.OIDC.Verify(ctx, token)
	if err != nil {
		return Identity{}, err
	}
	if s.Memberships == nil {
		return Identity{}, errors.New("auth: geen bron voor lidmaatschappen")
	}
	if c, ok := s.Memberships.(InvitationClaimer); ok && claims.Email != "" && claims.EmailVerified {
		if _, err := c.ClaimInvitations(ctx, claims.Issuer, claims.Subject, claims.Email); err != nil {
			return Identity{}, err
		}
	}
	list, err := s.Memberships.Memberships(ctx, claims.Issuer, claims.Subject)
	if err != nil {
		return Identity{}, err
	}
	ms, err := chooseMembership(list, orgHint)
	if err != nil {
		return Identity{}, err
	}
	return Identity{Kind: KindStaff, UserID: ms.UserID, OrgID: ms.OrgID, Role: ms.Role,
		Email: claims.Email, Name: claims.Name}, nil
}

// checkDevMembership controleert een ontwikkeltoken tegen de database (als er een bron is):
// het lidmaatschap moet nog bestaan en de rol komt uit de database, zodat een gewijzigde rol of
// een verwijderde medewerker meteen geldt, net als bij OIDC. Het subject van een
// ontwikkelgebruiker in users is zijn e-mailadres.
func (s *StaffAuthenticator) checkDevMembership(ctx context.Context, id Identity) (Identity, error) {
	if s.Memberships == nil {
		return id, nil
	}
	list, err := s.Memberships.Memberships(ctx, DevIssuerName, id.Email)
	if err != nil {
		return Identity{}, err
	}
	for _, m := range list {
		if m.OrgID == id.OrgID && m.UserID == id.UserID {
			id.Role = m.Role
			return id, nil
		}
	}
	return Identity{}, ErrNoMembership
}

func chooseMembership(list []Membership, orgHint string) (Membership, error) {
	if orgHint != "" {
		for _, m := range list {
			if m.OrgID == orgHint {
				return m, nil
			}
		}
		return Membership{}, ErrNoMembership
	}
	switch len(list) {
	case 0:
		return Membership{}, ErrNoMembership
	case 1:
		return list[0], nil
	default:
		return Membership{}, ErrChooseOrg
	}
}

// DBDeviceLookup implementeert DeviceLookup met de databasefunctie slingbag_device_lookup.
type DBDeviceLookup struct{ Pool db.Querier }

// DeviceStatus implementeert DeviceLookup.
func (l DBDeviceLookup) DeviceStatus(ctx context.Context, deviceID string) (string, bool, error) {
	var org string
	var revoked bool
	err := l.Pool.QueryRow(ctx, `SELECT org_id::text, revoked FROM slingbag_device_lookup($1::uuid)`, deviceID).Scan(&org, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, ErrUnknownDevice
	}
	return org, revoked, err
}

// StaticKeys maakt van een vaste KeySet een functie voor RequireDevice.
func StaticKeys(ks signing.KeySet) func() signing.KeySet { return func() signing.KeySet { return ks } }
