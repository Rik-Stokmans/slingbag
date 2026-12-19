package clients

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Schedule is een planningsmoment (openapi: Schedule; config.json planning[]).
type Schedule struct {
	ID               string `json:"id"`
	ClientID         string `json:"client_id"`
	ClientActivityID string `json:"client_activity_id"`
	Key              string `json:"key"`
	Time             string `json:"time"`
	Days             []int  `json:"days"`
	Active           bool   `json:"active"`
}

const msgScheduleNotFound = "Dit planningsmoment hoort niet bij deze cliënt."

const scheduleQuery = `SELECT id::text, client_id::text, client_activity_id::text, key, time_of_day, days::int[], active FROM schedules`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var s Schedule
	err := row.Scan(&s.ID, &s.ClientID, &s.ClientActivityID, &s.Key, &s.Time, &s.Days, &s.Active)
	return s, err
}

func loadSchedule(ctx context.Context, tx pgx.Tx, clientID, id string) (Schedule, error) {
	s, err := scanSchedule(tx.QueryRow(ctx, scheduleQuery+` WHERE id = $1 AND client_id = $2`, id, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, httpx.NotFound(msgScheduleNotFound)
	}
	return s, err
}

// activityKey geeft de sleutel van een activiteit van deze cliënt, of een validatiefout.
func activityKey(ctx context.Context, tx pgx.Tx, clientID, activityID string) (string, error) {
	var key string
	err := tx.QueryRow(ctx, `SELECT key FROM client_activities WHERE id = $1 AND client_id = $2`, activityID, clientID).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", httpx.Validation(req.Fields{"client_activity_id": "Kies een activiteit van deze cliënt."})
	}
	return key, err
}

func toInt16(days []int) []int16 {
	out := make([]int16, len(days))
	for i, d := range days {
		out[i] = int16(d)
	}
	return out
}

func listSchedules(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		items := []Schedule{}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, false); err != nil {
				return err
			}
			rows, err := tx.Query(r.Context(), scheduleQuery+` WHERE client_id = $1 ORDER BY time_of_day, key`, cid)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Schedule, error) { return scanSchedule(row) })
			if err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client.schedules_viewed", "client", cid, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

func createSchedule(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		var in struct {
			ClientActivityID string  `json:"client_activity_id"`
			Key              *string `json:"key"`
			Time             string  `json:"time"`
			Days             []int   `json:"days"`
			Active           *bool   `json:"active"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		if !req.IsUUID(in.ClientActivityID) {
			f.Add("client_activity_id", "Kies een activiteit van deze cliënt.")
		}
		if in.Key != nil && !keyPattern.MatchString(*in.Key) {
			f.Add("key", "Gebruik 1-40 kleine letters, cijfers, - of _.")
		}
		if !timePattern.MatchString(in.Time) {
			f.Add("time", "Gebruik de vorm UU:MM, bijvoorbeeld 10:30.")
		}
		days, ok := normalizeDays(in.Days)
		if !ok {
			f.Add("days", "Kies minstens één dag (1 = maandag … 7 = zondag), zonder dubbele.")
		}
		if err := f.Err(); err != nil {
			return err
		}
		active := in.Active == nil || *in.Active
		scope := req.Scope(r)
		var s Schedule
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			actKey, err := activityKey(r.Context(), tx, cid, in.ClientActivityID)
			if err != nil {
				return err
			}
			key := ""
			if in.Key != nil {
				key = *in.Key
			} else if key, err = uniqueKey(r.Context(), tx, "schedules", cid, actKey+"-"+strings.ReplaceAll(in.Time, ":", "")); err != nil {
				return err
			}
			var id string
			err = tx.QueryRow(r.Context(), `INSERT INTO schedules (org_id, client_id, client_activity_id, key, time_of_day, days, active)
				VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				scope.OrgID, cid, in.ClientActivityID, key, in.Time, toInt16(days), active).Scan(&id)
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Deze cliënt heeft al een planningsmoment met deze sleutel.")
			}
			if err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "schedule.created", "schedule", id, map[string]any{"client_id": cid}); err != nil {
				return err
			}
			s, err = loadSchedule(r.Context(), tx, cid, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusCreated, s)
		return nil
	}
}

func scheduleIDs(r *http.Request) (string, string, error) {
	cid, err := clientID(r)
	if err != nil {
		return "", "", err
	}
	sid, err := req.PathUUID(r, "scheduleId", msgScheduleNotFound)
	return cid, sid, err
}

func updateSchedule(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, sid, err := scheduleIDs(r)
		if err != nil {
			return err
		}
		var in struct {
			ClientActivityID *string `json:"client_activity_id"`
			Time             *string `json:"time"`
			Days             []int   `json:"days"`
			Active           *bool   `json:"active"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		if in.ClientActivityID != nil && !req.IsUUID(*in.ClientActivityID) {
			f.Add("client_activity_id", "Kies een activiteit van deze cliënt.")
		}
		if in.Time != nil && !timePattern.MatchString(*in.Time) {
			f.Add("time", "Gebruik de vorm UU:MM, bijvoorbeeld 10:30.")
		}
		var days []int16
		if in.Days != nil {
			norm, ok := normalizeDays(in.Days)
			if !ok {
				f.Add("days", "Kies minstens één dag (1 = maandag … 7 = zondag), zonder dubbele.")
			}
			days = toInt16(norm)
		}
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var s Schedule
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			if in.ClientActivityID != nil {
				if _, err := activityKey(r.Context(), tx, cid, *in.ClientActivityID); err != nil {
					return err
				}
			}
			tag, err := tx.Exec(r.Context(), `UPDATE schedules SET client_activity_id = coalesce($3::uuid, client_activity_id),
					time_of_day = coalesce($4, time_of_day), days = coalesce($5, days), active = coalesce($6, active)
				WHERE id = $1 AND client_id = $2`, sid, cid, in.ClientActivityID, in.Time, days, in.Active)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgScheduleNotFound)
			}
			if err := org.Audit(r.Context(), tx, "schedule.updated", "schedule", sid, map[string]any{"client_id": cid}); err != nil {
				return err
			}
			s, err = loadSchedule(r.Context(), tx, cid, sid)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusOK, s)
		return nil
	}
}

func deleteSchedule(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, sid, err := scheduleIDs(r)
		if err != nil {
			return err
		}
		scope := req.Scope(r)
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			tag, err := tx.Exec(r.Context(), `DELETE FROM schedules WHERE id = $1 AND client_id = $2`, sid, cid)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgScheduleNotFound)
			}
			return org.Audit(r.Context(), tx, "schedule.deleted", "schedule", sid, map[string]any{"client_id": cid})
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}
