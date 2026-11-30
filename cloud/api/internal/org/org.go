package org

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Organisation is de eigen organisatie (openapi: Organisation).
type Organisation struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	CreatedAt time.Time `json:"created_at"`
	// TranscriptRetentionDays: zoveel dagen blijven opt-in transcripties bewaard (1 tot 90).
	TranscriptRetentionDays int `json:"transcript_bewaartermijn_dagen"`
}

const orgColumns = `id::text, name, slug, created_at, transcript_bewaartermijn_dagen`

func scanOrganisation(row pgx.Row, o *Organisation) error {
	return row.Scan(&o.ID, &o.Name, &o.Slug, &o.CreatedAt, &o.TranscriptRetentionDays)
}

// MaxTranscriptRetentionDays is de langste bewaartermijn voor transcripties.
const MaxTranscriptRetentionDays = 90

// Location is een locatie van de organisatie (openapi: Location).
type Location struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Address    *string    `json:"address"`
	CreatedAt  time.Time  `json:"created_at"`
	ArchivedAt *time.Time `json:"archived_at"`
}

const msgLocationNotFound = "Deze locatie bestaat niet."

func getOrganisation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var o Organisation
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			return scanOrganisation(tx.QueryRow(r.Context(), `SELECT `+orgColumns+` FROM organisations`), &o)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Deze organisatie bestaat niet (meer).")
		}
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, o)
		return nil
	}
}

func updateOrganisation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Name                    *string `json:"name"`
			TranscriptRetentionDays *int    `json:"transcript_bewaartermijn_dagen"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		if in.Name != nil {
			*in.Name = strings.TrimSpace(*in.Name)
			if n := utf8.RuneCountInString(*in.Name); n < 1 || n > 120 {
				f.Add("name", "Geef een naam van 1 tot 120 tekens.")
			}
		}
		if v := in.TranscriptRetentionDays; v != nil && (*v < 1 || *v > MaxTranscriptRetentionDays) {
			f.Add("transcript_bewaartermijn_dagen", "Kies een bewaartermijn van 1 tot en met 90 dagen.")
		}
		if err := f.Err(); err != nil {
			return err
		}
		var o Organisation
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			var oldDays int
			if err := tx.QueryRow(r.Context(), `SELECT transcript_bewaartermijn_dagen FROM organisations`).Scan(&oldDays); err != nil {
				return err
			}
			if err := scanOrganisation(tx.QueryRow(r.Context(), `UPDATE organisations SET name = coalesce($1, name),
				transcript_bewaartermijn_dagen = coalesce($2, transcript_bewaartermijn_dagen)
				RETURNING `+orgColumns, in.Name, in.TranscriptRetentionDays), &o); err != nil {
				return err
			}
			var details map[string]any
			if oldDays != o.TranscriptRetentionDays {
				details = map[string]any{"transcript_bewaartermijn_dagen": [2]int{oldDays, o.TranscriptRetentionDays}}
			}
			return Audit(r.Context(), tx, "org.updated", "organisation", o.ID, details)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Deze organisatie bestaat niet (meer).")
		}
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, o)
		return nil
	}
}

const locationColumns = `id::text, name, address, created_at, archived_at`

func scanLocation(row pgx.Row) (Location, error) {
	var l Location
	err := row.Scan(&l.ID, &l.Name, &l.Address, &l.CreatedAt, &l.ArchivedAt)
	return l, err
}

func listLocations(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		archived := req.QueryBool(r, "include_archived", false)
		items := []Location{}
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), `SELECT `+locationColumns+` FROM locations
				WHERE $1 OR archived_at IS NULL ORDER BY archived_at NULLS FIRST, lower(name), id`, archived)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Location, error) { return scanLocation(row) })
			return err
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

type locationInput struct {
	Name    string  `json:"name"`
	Address *string `json:"address"`
}

func (in *locationInput) validate() error {
	f := req.Fields{}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > 120 {
		f.Add("name", "Geef een naam van 1 tot 120 tekens.")
	}
	if in.Address != nil {
		a := strings.TrimSpace(*in.Address)
		if a == "" {
			in.Address = nil
		} else if utf8.RuneCountInString(a) > 300 {
			f.Add("address", "Het adres mag hooguit 300 tekens hebben.")
		} else {
			in.Address = &a
		}
	}
	return f.Err()
}

func createLocation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in locationInput
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		if err := in.validate(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var l Location
		err := db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			var err error
			l, err = scanLocation(tx.QueryRow(r.Context(), `INSERT INTO locations (org_id, name, address) VALUES ($1, $2, $3)
				RETURNING `+locationColumns, scope.OrgID, in.Name, in.Address))
			if err != nil {
				return err
			}
			return Audit(r.Context(), tx, "location.created", "location", l.ID, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusCreated, l)
		return nil
	}
}

func getLocation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "locationId", msgLocationNotFound)
		if err != nil {
			return err
		}
		var l Location
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			l, err = scanLocation(tx.QueryRow(r.Context(), `SELECT `+locationColumns+` FROM locations WHERE id = $1`, id))
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound(msgLocationNotFound)
		}
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, l)
		return nil
	}
}

func updateLocation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "locationId", msgLocationNotFound)
		if err != nil {
			return err
		}
		var in locationInput
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		if err := in.validate(); err != nil {
			return err
		}
		var l Location
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			l, err = scanLocation(tx.QueryRow(r.Context(), `UPDATE locations SET name = $2, address = $3 WHERE id = $1
				RETURNING `+locationColumns, id, in.Name, in.Address))
			if err != nil {
				return err
			}
			return Audit(r.Context(), tx, "location.updated", "location", l.ID, nil)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound(msgLocationNotFound)
		}
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, l)
		return nil
	}
}

// archiveLocation archiveert een locatie. Cliënten en medewerkers houden hun verwijzing; een
// gearchiveerde locatie kan alleen niet meer worden gekozen voor nieuwe toewijzingen.
func archiveLocation(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := req.PathUUID(r, "locationId", msgLocationNotFound)
		if err != nil {
			return err
		}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `UPDATE locations SET archived_at = coalesce(archived_at, now()) WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgLocationNotFound)
			}
			return Audit(r.Context(), tx, "location.archived", "location", id, nil)
		})
		if err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// CheckLocation controleert binnen een transactie dat een locatie bestaat in de organisatie en
// niet is gearchiveerd. Voor andere pakketten (bijv. clients) die een location_id accepteren.
func CheckLocation(ctx context.Context, tx pgx.Tx, locationID string) (bool, error) {
	if !req.IsUUID(locationID) {
		return false, nil
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM locations WHERE id = $1 AND archived_at IS NULL)`, locationID).Scan(&ok)
	return ok, err
}
