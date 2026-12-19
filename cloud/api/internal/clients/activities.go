package clients

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/templates"
)

// Activity is een activiteit van een cliënt (openapi: ClientActivity).
type Activity struct {
	ID              string          `json:"id"`
	ClientID        string          `json:"client_id"`
	Key             string          `json:"key"`
	TemplateID      string          `json:"template_id"`
	TemplateTitle   string          `json:"template_title"`
	TemplateVersion int             `json:"template_version"`
	LatestVersion   int             `json:"latest_version"`
	UpdateAvailable bool            `json:"update_available"`
	Enabled         bool            `json:"enabled"`
	Overrides       json.RawMessage `json:"overrides"`
	Content         json.RawMessage `json:"content"`
	UpdatedAt       time.Time       `json:"updated_at"`

	baseContent []byte // inhoud van de vastgepinde versie (zonder aanpassingen)
}

// UpgradePreview is het resultaat van samenvoegen zonder op te slaan (openapi: ActivityUpgradePreview).
type UpgradePreview struct {
	FromVersion int             `json:"from_version"`
	ToVersion   int             `json:"to_version"`
	Overrides   json.RawMessage `json:"overrides"`
	Content     json.RawMessage `json:"content"`
	Conflicts   []Conflict      `json:"conflicts"`
}

const msgActivityNotFound = "Deze activiteit hoort niet bij deze cliënt."

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)

// update_available komt uit de view client_activity_status.
const activityQuery = `SELECT ca.id::text, ca.client_id::text, ca.key, ca.template_id::text, t.title, s.pinned_version,
		s.latest_version, s.update_available, ca.enabled, ca.overrides, tv.content, ca.updated_at
	FROM client_activities ca
	JOIN client_activity_status s ON s.client_activity_id = ca.id
	JOIN template_versions tv ON tv.id = ca.template_version_id
	JOIN activity_templates t ON t.id = ca.template_id`

func scanActivity(row pgx.Row) (Activity, error) {
	var a Activity
	err := row.Scan(&a.ID, &a.ClientID, &a.Key, &a.TemplateID, &a.TemplateTitle, &a.TemplateVersion,
		&a.LatestVersion, &a.UpdateAvailable, &a.Enabled, &a.Overrides, &a.baseContent, &a.UpdatedAt)
	if err != nil {
		return a, err
	}
	a.Content, err = ResolveContent(a.baseContent, a.Overrides)
	return a, err
}

func loadActivity(ctx context.Context, tx pgx.Tx, clientID, id string) (Activity, error) {
	a, err := scanActivity(tx.QueryRow(ctx, activityQuery+` WHERE ca.id = $1 AND ca.client_id = $2`, id, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return a, httpx.NotFound(msgActivityNotFound)
	}
	return a, err
}

func activityIDs(r *http.Request) (string, string, error) {
	cid, err := clientID(r)
	if err != nil {
		return "", "", err
	}
	aid, err := req.PathUUID(r, "activityId", msgActivityNotFound)
	return cid, aid, err
}

func listActivities(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		items := []Activity{}
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, false); err != nil {
				return err
			}
			rows, err := tx.Query(r.Context(), activityQuery+` WHERE ca.client_id = $1 ORDER BY ca.created_at, ca.key`, cid)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Activity, error) { return scanActivity(row) })
			if err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client.activities_viewed", "client", cid, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

func getActivity(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, aid, err := activityIDs(r)
		if err != nil {
			return err
		}
		var a Activity
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, false); err != nil {
				return err
			}
			if a, err = loadActivity(r.Context(), tx, cid, aid); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client_activity.viewed", "client_activity", aid, map[string]any{"client_id": cid})
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, a)
		return nil
	}
}

// overridesInput valideert aanpassingen tegen de inhoud van een sjabloonversie.
func overridesInput(base []byte, raw json.RawMessage) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	m, err := decodeObject(raw)
	if err != nil {
		return nil, httpx.Validation(req.Fields{"overrides": "De aanpassingen moeten een object zijn."})
	}
	for k := range m {
		if !isOverrideField(k) {
			return nil, httpx.Validation(req.Fields{"overrides." + k: "Dit onderdeel kan niet worden aangepast."})
		}
	}
	normalized, _, fieldErrs, err := NormalizeOverrides(base, raw)
	if err != nil {
		return nil, httpx.Validation(req.Fields{"overrides": "De aanpassingen hebben niet de vorm van een activiteit: " + err.Error()})
	}
	if len(fieldErrs) > 0 {
		return nil, httpx.Validation(fieldErrs)
	}
	return normalized, nil
}

// uniqueKey kiest een vrije sleutel op basis van base (base, base-2, base-3, …) binnen de cliënt.
func uniqueKey(ctx context.Context, tx pgx.Tx, table, clientID, base string) (string, error) {
	base = toKey(base, "item")
	for n := 1; n < 1000; n++ {
		key := base
		if n > 1 {
			suffix := "-" + strconv.Itoa(n)
			if len(key)+len(suffix) > 40 {
				key = key[:40-len(suffix)]
			}
			key += suffix
		}
		var taken bool
		// table is altijd een vaste naam uit deze code, nooit invoer.
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE client_id = $1 AND key = $2)`, clientID, key).Scan(&taken); err != nil {
			return "", err
		}
		if !taken {
			return key, nil
		}
	}
	return "", fmt.Errorf("geen vrije sleutel voor %s", base)
}

// toKey maakt van tekst een geldige sleutel voor de Pi (^[a-z0-9][a-z0-9_-]{0,39}$).
func toKey(s, fallback string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	repl := strings.NewReplacer("á", "a", "à", "a", "ä", "a", "â", "a", "é", "e", "è", "e", "ë", "e", "ê", "e",
		"í", "i", "ï", "i", "ó", "o", "ö", "o", "ô", "o", "ú", "u", "ü", "u", "ç", "c", "ñ", "n")
	s = repl.Replace(s)
	var b strings.Builder
	dash := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-_")
	}
	if out == "" {
		return fallback
	}
	return out
}

func addActivity(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, err := clientID(r)
		if err != nil {
			return err
		}
		var in struct {
			TemplateID string          `json:"template_id"`
			Version    *int            `json:"version"`
			Key        *string         `json:"key"`
			Overrides  json.RawMessage `json:"overrides"`
			Enabled    *bool           `json:"enabled"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		if !req.IsUUID(in.TemplateID) {
			f.Add("template_id", "Kies een bestaand sjabloon.")
		}
		if in.Version != nil && *in.Version < 1 {
			f.Add("version", "Kies een bestaande versie.")
		}
		if in.Key != nil && !keyPattern.MatchString(*in.Key) {
			f.Add("key", "Gebruik 1-40 kleine letters, cijfers, - of _.")
		}
		if err := f.Err(); err != nil {
			return err
		}
		enabled := true
		if in.Enabled != nil {
			enabled = *in.Enabled
		}
		scope := req.Scope(r)
		var a Activity
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			var slug string
			var latest int
			var archived bool
			err := tx.QueryRow(r.Context(), `SELECT slug, latest_version, archived_at IS NOT NULL FROM activity_templates WHERE id = $1`,
				in.TemplateID).Scan(&slug, &latest, &archived)
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.Validation(req.Fields{"template_id": "Kies een bestaand sjabloon."})
			}
			if err != nil {
				return err
			}
			if archived {
				return httpx.Validation(req.Fields{"template_id": "Dit sjabloon is gearchiveerd."})
			}
			version := latest
			if in.Version != nil {
				version = *in.Version
			}
			v, err := templates.GetVersion(r.Context(), tx, in.TemplateID, version)
			if err != nil {
				return httpx.Validation(req.Fields{"version": "Deze versie van het sjabloon bestaat niet."})
			}
			overrides, err := overridesInput(v.Content, in.Overrides)
			if err != nil {
				return err
			}
			key := ""
			if in.Key != nil {
				key = *in.Key
			} else if key, err = uniqueKey(r.Context(), tx, "client_activities", cid, slug); err != nil {
				return err
			}
			var id string
			err = tx.QueryRow(r.Context(), `INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key, overrides, enabled)
				VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				scope.OrgID, cid, in.TemplateID, v.ID, key, overrides, enabled).Scan(&id)
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Deze cliënt heeft al een activiteit met deze sleutel.")
			}
			if err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "client_activity.created", "client_activity", id,
				map[string]any{"client_id": cid, "template_id": in.TemplateID, "version": version}); err != nil {
				return err
			}
			a, err = loadActivity(r.Context(), tx, cid, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusCreated, a)
		return nil
	}
}

func updateActivity(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, aid, err := activityIDs(r)
		if err != nil {
			return err
		}
		var in struct {
			Overrides json.RawMessage `json:"overrides"`
			Enabled   *bool           `json:"enabled"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		scope := req.Scope(r)
		var a Activity
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			cur, err := loadActivity(r.Context(), tx, cid, aid)
			if err != nil {
				return err
			}
			var overrides json.RawMessage
			if in.Overrides != nil {
				if overrides, err = overridesInput(cur.baseContent, in.Overrides); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(r.Context(), `UPDATE client_activities SET overrides = coalesce($2, overrides), enabled = coalesce($3, enabled)
				WHERE id = $1`, aid, overrides, in.Enabled); err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "client_activity.updated", "client_activity", aid,
				map[string]any{"client_id": cid, "overrides": in.Overrides != nil, "enabled": in.Enabled}); err != nil {
				return err
			}
			a, err = loadActivity(r.Context(), tx, cid, aid)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusOK, a)
		return nil
	}
}

func removeActivity(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, aid, err := activityIDs(r)
		if err != nil {
			return err
		}
		scope := req.Scope(r)
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			// Planningsmomenten van deze activiteit verdwijnen mee (ON DELETE CASCADE).
			tag, err := tx.Exec(r.Context(), `DELETE FROM client_activities WHERE id = $1 AND client_id = $2`, aid, cid)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgActivityNotFound)
			}
			return org.Audit(r.Context(), tx, "client_activity.deleted", "client_activity", aid, map[string]any{"client_id": cid})
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
}

// planUpgrade voegt de aanpassingen samen met de doelversie. version 0 = nieuwste versie.
func planUpgrade(ctx context.Context, tx pgx.Tx, a Activity, version int, keep, preferTemplate bool) (templates.Version, UpgradePreview, error) {
	if version == 0 {
		version = a.LatestVersion
	}
	target, err := templates.GetVersion(ctx, tx, a.TemplateID, version)
	if err != nil {
		return target, UpgradePreview{}, httpx.Validation(req.Fields{"version": "Deze versie van het sjabloon bestaat niet."})
	}
	p := UpgradePreview{FromVersion: a.TemplateVersion, ToVersion: version, Conflicts: []Conflict{}}
	merged := json.RawMessage("{}")
	if keep {
		if merged, p.Conflicts, err = MergeUpgrade(a.baseContent, target.Content, a.Overrides, preferTemplate); err != nil {
			return target, p, err
		}
	}
	normalized, effective, fieldErrs, err := NormalizeOverrides(target.Content, merged)
	if err != nil {
		return target, p, err
	}
	if len(fieldErrs) > 0 {
		e := httpx.Validation(fieldErrs)
		e.Message = "Na samenvoegen klopt de activiteit niet meer; pas de aanpassingen eerst aan."
		return target, p, e
	}
	p.Overrides, p.Content = normalized, effective.JSON()
	return target, p, nil
}

func previewUpgrade(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, aid, err := activityIDs(r)
		if err != nil {
			return err
		}
		version := 0
		if v := r.URL.Query().Get("version"); v != "" {
			if version, err = strconv.Atoi(v); err != nil || version < 1 {
				return httpx.Validation(req.Fields{"version": "Kies een bestaande versie."})
			}
		}
		var p UpgradePreview
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, false); err != nil {
				return err
			}
			a, err := loadActivity(r.Context(), tx, cid, aid)
			if err != nil {
				return err
			}
			if _, p, err = planUpgrade(r.Context(), tx, a, version, true, false); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client_activity.upgrade_previewed", "client_activity", aid,
				map[string]any{"client_id": cid, "to_version": p.ToVersion})
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, p)
		return nil
	}
}

func upgradeActivity(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		cid, aid, err := activityIDs(r)
		if err != nil {
			return err
		}
		var in struct {
			Version       *int    `json:"version"`
			KeepOverrides *bool   `json:"keep_overrides"`
			OnConflict    *string `json:"on_conflict"`
		}
		// De body is optioneel.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, httpx.MaxBodyBytes))
		if err != nil {
			return httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "Het verzoek is te groot.")
		}
		if len(bytes.TrimSpace(body)) > 0 {
			dec := json.NewDecoder(bytes.NewReader(body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&in); err != nil {
				return httpx.BadRequest("Het verzoek is geen geldige JSON: " + err.Error())
			}
		}
		f := req.Fields{}
		version := 0
		if in.Version != nil {
			if *in.Version < 1 {
				f.Add("version", "Kies een bestaande versie.")
			}
			version = *in.Version
		}
		keep := in.KeepOverrides == nil || *in.KeepOverrides
		strategy := ConflictRefuse
		if in.OnConflict != nil {
			strategy = *in.OnConflict
			if strategy != ConflictRefuse && strategy != ConflictOverride && strategy != ConflictTemplate {
				f.Add("on_conflict", "Kies weigeren, aanpassing of sjabloon.")
			}
		}
		if err := f.Err(); err != nil {
			return err
		}
		scope := req.Scope(r)
		var a Activity
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, cid, true); err != nil {
				return err
			}
			cur, err := loadActivity(r.Context(), tx, cid, aid)
			if err != nil {
				return err
			}
			target := version
			if target == 0 {
				target = cur.LatestVersion
			}
			if target == cur.TemplateVersion {
				return httpx.Conflict("Deze activiteit gebruikt deze versie van het sjabloon al.")
			}
			tv, p, err := planUpgrade(r.Context(), tx, cur, target, keep, strategy == ConflictTemplate)
			if err != nil {
				return err
			}
			if len(p.Conflicts) > 0 && strategy == ConflictRefuse {
				e := httpx.Conflict("De nieuwe versie van het sjabloon botst met aanpassingen voor deze cliënt. Kies welke tekst je wilt houden.")
				e.Details = map[string]any{"conflicts": p.Conflicts, "from_version": p.FromVersion, "to_version": p.ToVersion}
				return e
			}
			if _, err := tx.Exec(r.Context(), `UPDATE client_activities SET template_version_id = $2, overrides = $3 WHERE id = $1`,
				aid, tv.ID, p.Overrides); err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "client_activity.upgraded", "client_activity", aid, map[string]any{
				"client_id": cid, "from_version": p.FromVersion, "to_version": p.ToVersion,
				"keep_overrides": keep, "conflicts": len(p.Conflicts), "on_conflict": strategy}); err != nil {
				return err
			}
			a, err = loadActivity(r.Context(), tx, cid, aid)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, cid)
		httpx.WriteJSON(w, http.StatusOK, a)
		return nil
	}
}
