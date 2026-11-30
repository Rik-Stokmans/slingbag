package clients

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Profile is een gebruikersprofiel (openapi: Profile; config.json profielen[]).
type Profile struct {
	ID                string   `json:"id"`
	ClientID          string   `json:"client_id"`
	Key               string   `json:"key"`
	Name              string   `json:"name"`
	SpeechRate        float64  `json:"speech_rate"`
	AnswerWaitS       int      `json:"answer_wait_s"`
	ButtonExplanation bool     `json:"button_explanation"`
	ShortSteps        bool     `json:"short_steps"`
	SpeechPauseS      *float64 `json:"speech_pause_s"`
	Active            bool     `json:"active"`
}

const msgProfileNotFound = "Dit profiel hoort niet bij deze cliënt."

// Grenzen gelijk aan slingbag/config.py (SPREEKSNELHEID, ANTWOORD_WACHTTIJD) en hulpknop.spreekpauze_s.
const (
	speechRateMin, speechRateMax   = 0.7, 1.3
	answerWaitMin, answerWaitMax   = 10, 600
	speechPauseMin, speechPauseMax = 0.6, 5.0
)

const profileQuery = `SELECT p.id::text, p.client_id::text, p.key, p.name, p.speech_rate::float8, p.answer_wait_s,
		p.button_explanation, p.short_steps, p.speech_pause_s::float8, c.active_profile_id IS NOT DISTINCT FROM p.id
	FROM profiles p JOIN clients c ON c.id = p.client_id`

func scanProfile(row pgx.Row) (Profile, error) {
	var p Profile
	err := row.Scan(&p.ID, &p.ClientID, &p.Key, &p.Name, &p.SpeechRate, &p.AnswerWaitS,
		&p.ButtonExplanation, &p.ShortSteps, &p.SpeechPauseS, &p.Active)
	return p, err
}

func loadProfile(ctx context.Context, tx pgx.Tx, clientID, id string) (Profile, error) {
	p, err := scanProfile(tx.QueryRow(ctx, profileQuery+` WHERE p.id = $1 AND p.client_id = $2`, id, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.NotFound(msgProfileNotFound)
	}
	return p, err
}

func round(v float64, decimals int) float64 {
	p := math.Pow10(decimals)
	return math.Round(v*p) / p
}

func checkProfileValues(name *string, rate *float64, wait *int, pause *float64, f req.Fields) {
	if name != nil {
		*name = strings.TrimSpace(*name)
		if n := utf8.RuneCountInString(*name); n < 1 || n > 40 {
			f.Add("name", "Geef een naam van 1 tot 40 tekens.")
		}
	}
	if rate != nil {
		*rate = round(*rate, 2)
		if *rate < speechRateMin || *rate > speechRateMax {
			f.Add("speech_rate", "Kies een spreeksnelheid van 0,7 tot en met 1,3.")
		}
	}
	if wait != nil && (*wait < answerWaitMin || *wait > answerWaitMax) {
		f.Add("answer_wait_s", "Kies een wachttijd van 10 tot en met 600 seconden.")
	}
	if pause != nil {
		*pause = round(*pause, 1)
		if *pause < speechPauseMin || *pause > speechPauseMax {
			f.Add("speech_pause_s", "Kies een spreekpauze van 0,6 tot en met 5 seconden.")
		}
	}
}

func listProfiles(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		items := []Profile{}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, false); err != nil {
				return err
			}
			rows, err := tx.Query(r.Context(), profileQuery+` WHERE p.client_id = $1 ORDER BY p.created_at, p.key`, cid)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Profile, error) { return scanProfile(row) })
			if err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client.profiles_viewed", "client", cid, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

func createProfile(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		var in struct {
			Key               *string  `json:"key"`
			Name              string   `json:"name"`
			SpeechRate        *float64 `json:"speech_rate"`
			AnswerWaitS       *int     `json:"answer_wait_s"`
			ButtonExplanation *bool    `json:"button_explanation"`
			ShortSteps        *bool    `json:"short_steps"`
			SpeechPauseS      *float64 `json:"speech_pause_s"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		rate, wait, explain, short := 1.0, 60, true, false
		if in.SpeechRate != nil {
			rate = *in.SpeechRate
		}
		if in.AnswerWaitS != nil {
			wait = *in.AnswerWaitS
		}
		if in.ButtonExplanation != nil {
			explain = *in.ButtonExplanation
		}
		if in.ShortSteps != nil {
			short = *in.ShortSteps
		}
		f := req.Fields{}
		checkProfileValues(&in.Name, &rate, &wait, in.SpeechPauseS, f)
		if in.Key != nil && !keyPattern.MatchString(*in.Key) {
			f.Add("key", "Gebruik 1-40 kleine letters, cijfers, - of _.")
		}
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var p Profile
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			key := ""
			if in.Key != nil {
				key = *in.Key
			} else if key, err = uniqueKey(r.Context(), tx, "profiles", cid, toKey(in.Name, "profiel")); err != nil {
				return err
			}
			var id string
			err := tx.QueryRow(r.Context(), `INSERT INTO profiles (org_id, client_id, key, name, speech_rate, answer_wait_s,
					button_explanation, short_steps, speech_pause_s)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
				scope.OrgID, cid, key, in.Name, rate, wait, explain, short, in.SpeechPauseS).Scan(&id)
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Deze cliënt heeft al een profiel met deze sleutel.")
			}
			if err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "profile.created", "profile", id, map[string]any{"client_id": cid, "key": key}); err != nil {
				return err
			}
			p, err = loadProfile(r.Context(), tx, cid, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusCreated, p)
		return nil
	}
}

func profileIDs(r *http.Request) (string, string, error) {
	cid, err := clientID(r)
	if err != nil {
		return "", "", err
	}
	pid, err := req.PathUUID(r, "profileId", msgProfileNotFound)
	return cid, pid, err
}

func updateProfile(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, pid, err := profileIDs(r)
		if err != nil {
			return err
		}
		var in struct {
			Name              *string               `json:"name"`
			SpeechRate        *float64              `json:"speech_rate"`
			AnswerWaitS       *int                  `json:"answer_wait_s"`
			ButtonExplanation *bool                 `json:"button_explanation"`
			ShortSteps        *bool                 `json:"short_steps"`
			SpeechPauseS      req.Optional[float64] `json:"speech_pause_s"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		var pause *float64
		if in.SpeechPauseS.Set {
			pause = in.SpeechPauseS.Ptr()
		}
		f := req.Fields{}
		checkProfileValues(in.Name, in.SpeechRate, in.AnswerWaitS, pause, f)
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var p Profile
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			tag, err := tx.Exec(r.Context(), `UPDATE profiles SET name = coalesce($3, name), speech_rate = coalesce($4, speech_rate),
					answer_wait_s = coalesce($5, answer_wait_s), button_explanation = coalesce($6, button_explanation),
					short_steps = coalesce($7, short_steps),
					speech_pause_s = CASE WHEN $8 THEN $9::numeric ELSE speech_pause_s END
				WHERE id = $1 AND client_id = $2`,
				pid, cid, in.Name, in.SpeechRate, in.AnswerWaitS, in.ButtonExplanation, in.ShortSteps, in.SpeechPauseS.Set, pause)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgProfileNotFound)
			}
			if err := org.Audit(r.Context(), tx, "profile.updated", "profile", pid, map[string]any{"client_id": cid}); err != nil {
				return err
			}
			p, err = loadProfile(r.Context(), tx, cid, pid)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusOK, p)
		return nil
	}
}

func deleteProfile(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, pid, err := profileIDs(r)
		if err != nil {
			return err
		}
		scope := req.Scope(r)
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			p, err := loadProfile(r.Context(), tx, cid, pid)
			if err != nil {
				return err
			}
			if p.Active {
				return httpx.Conflict("Dit is het actieve profiel. Kies eerst een ander profiel.")
			}
			var n int
			if err := tx.QueryRow(r.Context(), `SELECT count(*) FROM profiles WHERE client_id = $1`, cid).Scan(&n); err != nil {
				return err
			}
			if n <= 1 {
				return httpx.Conflict("Een cliënt heeft minstens één profiel nodig.")
			}
			if _, err := tx.Exec(r.Context(), `DELETE FROM profiles WHERE id = $1 AND client_id = $2`, pid, cid); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "profile.deleted", "profile", pid, map[string]any{"client_id": cid, "key": p.Key})
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}
