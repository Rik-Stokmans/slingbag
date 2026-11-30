package org

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// StaffMember is een medewerker met zijn rol in deze organisatie (openapi: StaffMember).
type StaffMember struct {
	UserID      string  `json:"user_id"`
	Email       *string `json:"email"`
	DisplayName string  `json:"display_name"`
	Role        string  `json:"role"`
	LocationID  *string `json:"location_id"`
	Invited     bool    `json:"invited"`
}

const msgStaffNotFound = "Deze medewerker hoort niet bij de organisatie."

var emailPattern = regexp.MustCompile(`^[^@\s]{1,64}@[^@\s]{1,190}$`)

// staffQuery geeft medewerkers van de huidige organisatie; users is zichtbaar via de RLS-regel
// "leden van de huidige organisatie".
const staffQuery = `SELECT u.id::text, u.email, u.display_name, m.role, m.location_id::text, u.oidc_issuer = '` + auth.InviteIssuer + `'
	FROM memberships m JOIN users u ON u.id = m.user_id`

func scanStaff(row pgx.Row) (StaffMember, error) {
	var s StaffMember
	err := row.Scan(&s.UserID, &s.Email, &s.DisplayName, &s.Role, &s.LocationID, &s.Invited)
	return s, err
}

func getStaff(ctx context.Context, tx pgx.Tx, userID string) (StaffMember, error) {
	s, err := scanStaff(tx.QueryRow(ctx, staffQuery+` WHERE m.user_id = $1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, httpx.NotFound(msgStaffNotFound)
	}
	return s, err
}

func listStaff(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		items := []StaffMember{}
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), staffQuery+` ORDER BY lower(coalesce(nullif(u.display_name, ''), u.email)), u.id`)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (StaffMember, error) { return scanStaff(row) })
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

// addStaff nodigt een medewerker uit op e-mailadres. Er komt een rij in users met
// oidc_issuer 'uitnodiging' en een lidmaatschap met de gekozen rol. Bij de eerste login met dit
// (geverifieerde) e-mailadres koppelt slingbag_claim_invitations de uitnodiging aan de echte
// identiteit; bestaat die al (lid van een andere organisatie), dan verhuist het lidmaatschap.
func addStaff(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Email       string               `json:"email"`
			DisplayName string               `json:"display_name"`
			Role        string               `json:"role"`
			LocationID  req.Optional[string] `json:"location_id"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		in.Email = strings.ToLower(strings.TrimSpace(in.Email))
		in.DisplayName = strings.TrimSpace(in.DisplayName)
		f := req.Fields{}
		if !emailPattern.MatchString(in.Email) || len(in.Email) > 254 {
			f.Add("email", "Vul een geldig e-mailadres in.")
		}
		if utf8.RuneCountInString(in.DisplayName) > 120 {
			f.Add("display_name", "De naam mag hooguit 120 tekens hebben.")
		}
		if !auth.ValidRole(in.Role) {
			f.Add("role", "Kies admin, begeleider of alleen_lezen.")
		}
		if err := f.Err(); err != nil {
			return err
		}
		var location *string
		if in.LocationID.Set {
			location = in.LocationID.Ptr()
		}
		scope := req.Scope(r)
		var s StaffMember
		err := db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if location != nil {
				ok, err := CheckLocation(r.Context(), tx, *location)
				if err != nil {
					return err
				}
				if !ok {
					return httpx.Validation(req.Fields{"location_id": "Kies een bestaande, actieve locatie."})
				}
			}
			var exists bool
			if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE lower(u.email) = $1)`, in.Email).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return httpx.Conflict("Deze medewerker is al lid of uitgenodigd.")
			}
			var userID string
			if err := tx.QueryRow(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&userID); err != nil {
				return err
			}
			// Zonder RETURNING: de nieuwe rij is pas zichtbaar (RLS) als het lidmaatschap bestaat.
			if _, err := tx.Exec(r.Context(), `INSERT INTO users (id, oidc_issuer, oidc_subject, email, display_name)
				VALUES ($1::uuid, $2, $3, $4, $5)`, userID, auth.InviteIssuer, userID, in.Email, in.DisplayName); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `INSERT INTO memberships (org_id, user_id, role, location_id) VALUES ($1, $2, $3, $4)`,
				scope.OrgID, userID, in.Role, location); err != nil {
				return err
			}
			if err := Audit(r.Context(), tx, "staff.invited", "user", userID, map[string]any{"role": in.Role}); err != nil {
				return err
			}
			var err error
			s, err = getStaff(r.Context(), tx, userID)
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, s)
		return nil
	}
}

// lockAdmins vergrendelt de admin-lidmaatschappen van de organisatie en geeft het aantal admins
// dat al heeft ingelogd (uitnodigingen tellen niet mee), zonder exclude.
func lockAdmins(ctx context.Context, tx pgx.Tx, exclude string) (int, error) {
	rows, err := tx.Query(ctx, `SELECT m.user_id::text, u.oidc_issuer = '`+auth.InviteIssuer+`'
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.role = 'admin' FOR UPDATE OF m`)
	if err != nil {
		return 0, err
	}
	n := 0
	for rows.Next() {
		var id string
		var invited bool
		if err := rows.Scan(&id, &invited); err != nil {
			rows.Close()
			return 0, err
		}
		if id != exclude && !invited {
			n++
		}
	}
	rows.Close()
	return n, rows.Err()
}

var errLastAdmin = httpx.Conflict("De organisatie heeft minstens één beheerder nodig die al heeft ingelogd.")

func updateStaff(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := req.PathUUID(r, "userId", msgStaffNotFound)
		if err != nil {
			return err
		}
		var in struct {
			Role       *string              `json:"role"`
			LocationID req.Optional[string] `json:"location_id"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		if in.Role != nil && !auth.ValidRole(*in.Role) {
			return httpx.Validation(req.Fields{"role": "Kies admin, begeleider of alleen_lezen."})
		}
		var s StaffMember
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			cur, err := getStaff(r.Context(), tx, userID)
			if err != nil {
				return err
			}
			if in.Role != nil && cur.Role == auth.RoleAdmin && *in.Role != auth.RoleAdmin && !cur.Invited {
				n, err := lockAdmins(r.Context(), tx, userID)
				if err != nil {
					return err
				}
				if n == 0 {
					return errLastAdmin
				}
			}
			if in.LocationID.Set && !in.LocationID.Null {
				ok, err := CheckLocation(r.Context(), tx, in.LocationID.Value)
				if err != nil {
					return err
				}
				if !ok {
					return httpx.Validation(req.Fields{"location_id": "Kies een bestaande, actieve locatie."})
				}
			}
			var location *string
			if in.LocationID.Set {
				location = in.LocationID.Ptr()
			}
			if _, err := tx.Exec(r.Context(), `UPDATE memberships SET role = coalesce($2, role),
					location_id = CASE WHEN $3 THEN $4::uuid ELSE location_id END
				WHERE user_id = $1`, userID, in.Role, in.LocationID.Set, location); err != nil {
				return err
			}
			details := map[string]any{}
			if in.Role != nil && *in.Role != cur.Role {
				details["role_from"], details["role_to"] = cur.Role, *in.Role
			}
			if in.LocationID.Set {
				details["location_changed"] = true
			}
			if err := Audit(r.Context(), tx, "staff.updated", "user", userID, details); err != nil {
				return err
			}
			s, err = getStaff(r.Context(), tx, userID)
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, s)
		return nil
	}
}

func removeStaff(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		userID, err := req.PathUUID(r, "userId", msgStaffNotFound)
		if err != nil {
			return err
		}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			cur, err := getStaff(r.Context(), tx, userID)
			if err != nil {
				return err
			}
			if cur.Role == auth.RoleAdmin && !cur.Invited {
				n, err := lockAdmins(r.Context(), tx, userID)
				if err != nil {
					return err
				}
				if n == 0 {
					return errLastAdmin
				}
			}
			if _, err := tx.Exec(r.Context(), `DELETE FROM memberships WHERE user_id = $1`, userID); err != nil {
				return err
			}
			return Audit(r.Context(), tx, "staff.removed", "user", userID, map[string]any{"role": cur.Role, "invited": cur.Invited})
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}
