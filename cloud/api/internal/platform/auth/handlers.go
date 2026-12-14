package auth

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Register zet de auth-routes op de mux:
//
//	GET  /v1/auth/me         wie ben ik (medewerker)
//	POST /v1/auth/dev/login  alleen als dev niet nil is (API_ENV=dev of test)
func Register(mux *http.ServeMux, pool *pgxpool.Pool, authn Authenticator, dev *DevIssuer) {
	mux.Handle("GET /v1/auth/me", httpx.Chain(httpx.Handle(me), RequireStaff(authn)))
	if dev != nil && pool != nil {
		mux.Handle("POST /v1/auth/dev/login", httpx.Handle(devLogin(pool, dev)))
	}
}

func me(w http.ResponseWriter, r *http.Request) error {
	httpx.WriteJSON(w, http.StatusOK, MustFromContext(r.Context()))
	return nil
}

// DevLoginRequest is de body van POST /v1/auth/dev/login.
type DevLoginRequest struct {
	Email   string `json:"email"`
	Name    string `json:"name,omitempty"`
	OrgSlug string `json:"org_slug"`
	OrgName string `json:"org_name,omitempty"`
	Role    string `json:"role"`

	// Password is alleen nodig in een demo-omgeving (DEMO_PASSWORD); anders wordt het genegeerd.
	Password string `json:"password,omitempty"`
}

// DevLoginResponse is het antwoord van POST /v1/auth/dev/login.
type DevLoginResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	Identity  Identity  `json:"identity"`
}

var (
	slugPattern  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)
	emailPattern = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,190}$`)
)

func devLogin(pool *pgxpool.Pool, dev *DevIssuer) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var req DevLoginRequest
		if err := httpx.DecodeJSON(w, r, &req); err != nil {
			return err
		}
		req.Email = strings.ToLower(strings.TrimSpace(req.Email))
		fields := map[string]string{}
		if !emailPattern.MatchString(req.Email) {
			fields["email"] = "Vul een geldig e-mailadres in."
		}
		if !slugPattern.MatchString(req.OrgSlug) {
			fields["org_slug"] = "Gebruik 2-63 kleine letters, cijfers of streepjes."
		}
		if !ValidRole(req.Role) {
			fields["role"] = "Kies admin, begeleider of alleen_lezen."
		}
		if len(fields) > 0 {
			return httpx.Validation(fields)
		}
		var id Identity
		var err error
		if dev.DemoEnabled() {
			// Demo: alleen bestaande medewerkers, met het demowachtwoord; de rol komt uit de database.
			id, err = DemoLogin(r.Context(), pool, dev, req.Email, req.OrgSlug, req.Password)
		} else {
			id, err = DevLogin(r.Context(), pool, req, httpx.RequestID(r.Context()))
		}
		if err != nil {
			return err
		}
		token, exp, err := dev.Issue(id)
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, DevLoginResponse{Token: token, ExpiresAt: exp, Identity: id})
		return nil
	}
}

// DevLogin zoekt of maakt (onder RLS) de organisatie, de medewerker en het lidmaatschap
// voor een ontwikkel-login en geeft de identiteit terug.
func DevLogin(ctx context.Context, pool *pgxpool.Pool, req DevLoginRequest, requestID string) (Identity, error) {
	var orgID *string
	if err := pool.QueryRow(ctx, `SELECT slingbag_org_id_by_slug($1)::text`, req.OrgSlug).Scan(&orgID); err != nil {
		return Identity{}, err
	}
	if orgID == nil {
		var newID string
		if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&newID); err != nil {
			return Identity{}, err
		}
		name := req.OrgName
		if name == "" {
			name = req.OrgSlug
		}
		err := db.WithOrgTx(ctx, pool, db.Scope{OrgID: newID, Role: RoleAdmin}, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO organisations (id, name, slug) VALUES ($1, $2, $3)`, newID, name, req.OrgSlug); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO org_ai_settings (org_id) VALUES ($1)`, newID)
			return err
		})
		if err != nil {
			return Identity{}, err
		}
		orgID = &newID
	}

	subject := req.Email
	// Openstaande uitnodigingen voor dit e-mailadres eerst koppelen, net als bij een OIDC-login.
	if _, err := ClaimInvitations(ctx, pool, DevIssuerName, subject, req.Email); err != nil {
		return Identity{}, err
	}
	var userID string
	// Bestaat de medewerker al (in welke organisatie dan ook)?
	if err := pool.QueryRow(ctx, `SELECT user_id::text FROM slingbag_find_memberships($1, $2) LIMIT 1`,
		DevIssuerName, subject).Scan(&userID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Identity{}, err
	}
	isNew := userID == ""
	if isNew {
		// Het nieuwe id staat meteen in de scope, zodat de RLS-regels voor users de rij toelaten.
		if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&userID); err != nil {
			return Identity{}, err
		}
	}
	err := db.WithOrgTx(ctx, pool, db.Scope{OrgID: *orgID, UserID: userID, Role: RoleAdmin}, func(tx pgx.Tx) error {
		if isNew {
			tag, err := tx.Exec(ctx, `INSERT INTO users (id, oidc_issuer, oidc_subject, email, display_name)
				VALUES ($1, $2, $3, $4, $5) ON CONFLICT (oidc_issuer, oidc_subject) DO NOTHING`,
				userID, DevIssuerName, subject, req.Email, req.Name)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.Conflict("Deze ontwikkelgebruiker bestaat al zonder lidmaatschap.")
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memberships (org_id, user_id, role) VALUES ($1, $2, $3)
			ON CONFLICT (org_id, user_id) DO UPDATE SET role = EXCLUDED.role`, *orgID, userID, req.Role); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id, details, request_id)
			VALUES ($1, $2, 'auth.dev_login', 'user', $5, jsonb_build_object('role', $3::text), $4)`,
			*orgID, userID, req.Role, requestID, userID)
		return err
	})
	if err != nil {
		return Identity{}, err
	}
	return Identity{Kind: KindStaff, UserID: userID, OrgID: *orgID, Role: req.Role, Email: req.Email, Name: req.Name}, nil
}
