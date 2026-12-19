package clients

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Client is een cliënt (openapi: Client). DisplayName gaat alleen naar medewerkers in het
// antwoord en komt nooit in logs of het auditlog.
type Client struct {
	ID              string          `json:"id"`
	Code            string          `json:"code"`
	DisplayName     string          `json:"display_name"`
	LocationID      *string         `json:"location_id"`
	Language        string          `json:"language"`
	ActiveProfileID *string         `json:"active_profile_id"`
	Volume          int             `json:"volume"`
	LedMode         string          `json:"led_mode"`
	Timing          json.RawMessage `json:"timing"`
	HelpProfile     json.RawMessage `json:"help_profile"`
	Caretaker       json.RawMessage `json:"caretaker"`
	HelpSettings    json.RawMessage `json:"help_settings"`
	// TranscriptenDelen: de slingbag mag transcripties van hulpknopgesprekken naar de cloud
	// sturen (standaard uit; alleen een admin kan het aanzetten, met een auditregel).
	TranscriptenDelen bool       `json:"transcripten_delen"`
	Devices           []string   `json:"devices"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	ArchivedAt        *time.Time `json:"archived_at"`
}

const (
	msgClientNotFound = "Deze cliënt bestaat niet."
	msgClientArchived = "Deze cliënt is gearchiveerd en kan niet meer worden gewijzigd."
)

var codePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

// --- wijzigingen doorgeven aan internal/sync ---------------------------------------------------

var (
	hooksMu sync.RWMutex
	hooks   []func(ctx context.Context, orgID, clientID string)
)

// OnChange registreert een functie die na elke vastgelegde wijziging wordt aangeroepen die de
// instellingen op de Pi van een cliënt raakt (cliënt, activiteiten, profielen, planning).
// internal/sync gebruikt dit voor MarkDirty, zodat er een nieuw instellingenpakket komt.
// Zo hoeft dit pakket internal/sync niet te importeren (geen importcyclus).
func OnChange(fn func(ctx context.Context, orgID, clientID string)) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	hooks = append(hooks, fn)
}

func notifyChange(ctx context.Context, orgID, clientID string) {
	hooksMu.RLock()
	list := slices.Clone(hooks)
	hooksMu.RUnlock()
	for _, fn := range list {
		fn(context.WithoutCancel(ctx), orgID, clientID)
	}
}

// --- lezen ---------------------------------------------------------------------------------------

const clientColumns = `c.id::text, c.code, c.display_name, c.location_id::text, c.language, c.active_profile_id::text,
	c.volume, c.led_mode, c.timing, c.help_profile, c.caretaker, c.help_settings, c.transcripten_delen,
	coalesce((SELECT array_agg(d.id::text ORDER BY d.paired_at) FROM devices d WHERE d.client_id = c.id AND d.revoked_at IS NULL), '{}'),
	c.created_at, c.updated_at, c.archived_at`

func scanClient(row pgx.Row) (Client, error) {
	var c Client
	err := row.Scan(&c.ID, &c.Code, &c.DisplayName, &c.LocationID, &c.Language, &c.ActiveProfileID,
		&c.Volume, &c.LedMode, &c.Timing, &c.HelpProfile, &c.Caretaker, &c.HelpSettings, &c.TranscriptenDelen,
		&c.Devices, &c.CreatedAt, &c.UpdatedAt, &c.ArchivedAt)
	return c, err
}

func getClientRow(ctx context.Context, tx pgx.Tx, id string) (Client, error) {
	c, err := scanClient(tx.QueryRow(ctx, `SELECT `+clientColumns+` FROM clients c WHERE c.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return c, httpx.NotFound(msgClientNotFound)
	}
	return c, err
}

// lockClient controleert dat de cliënt bestaat in de organisatie en (voor een wijziging) niet is
// gearchiveerd, en vergrendelt de rij zodat gelijktijdige wijzigingen elkaar niet kruisen.
func lockClient(ctx context.Context, tx pgx.Tx, id string, write bool) error {
	q := `SELECT archived_at IS NOT NULL FROM clients WHERE id = $1`
	if write {
		q += ` FOR UPDATE`
	}
	var archived bool
	err := tx.QueryRow(ctx, q, id).Scan(&archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound(msgClientNotFound)
	}
	if err != nil {
		return err
	}
	if write && archived {
		return httpx.Conflict(msgClientArchived)
	}
	return nil
}

func clientID(r *http.Request) (string, error) {
	return req.PathUUID(r, "clientId", msgClientNotFound)
}

func listClients(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		q := r.URL.Query()
		archived := req.QueryBool(r, "include_archived", false)
		var location, search *string
		if v := q.Get("location_id"); v != "" {
			if !req.IsUUID(v) {
				return httpx.Validation(req.Fields{"location_id": "Geen geldige locatie."})
			}
			location = &v
		}
		if v := strings.TrimSpace(q.Get("q")); v != "" {
			if utf8.RuneCountInString(v) > 60 {
				return httpx.Validation(req.Fields{"q": "Zoek met hooguit 60 tekens."})
			}
			pattern := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(v) + "%"
			search = &pattern
		}
		items := []Client{}
		err := db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			rows, err := tx.Query(r.Context(), `SELECT `+clientColumns+` FROM clients c
				WHERE ($1 OR c.archived_at IS NULL)
				  AND ($2::uuid IS NULL OR c.location_id = $2)
				  AND ($3::text IS NULL OR c.code ILIKE $3 OR c.display_name ILIKE $3)
				ORDER BY c.archived_at NULLS FIRST, c.code, c.id`, archived, location, search)
			if err != nil {
				return err
			}
			items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Client, error) { return scanClient(row) })
			if err != nil {
				return err
			}
			// Geen zoekterm in het auditlog: die kan een naam bevatten.
			return org.Audit(r.Context(), tx, "client.listed", "client", "", map[string]any{"count": len(items), "search": search != nil})
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	}
}

func getClient(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := clientID(r)
		if err != nil {
			return err
		}
		var c Client
		err = db.WithOrgTx(r.Context(), d.DB, req.Scope(r), func(tx pgx.Tx) error {
			if c, err = getClientRow(r.Context(), tx, id); err != nil {
				return err
			}
			return org.Audit(r.Context(), tx, "client.viewed", "client", id, nil)
		})
		if err != nil {
			return err
		}
		httpx.WriteJSON(w, http.StatusOK, c)
		return nil
	}
}

// --- aanmaken en wijzigen ------------------------------------------------------------------------

func checkDisplayName(name *string, f req.Fields) {
	*name = strings.TrimSpace(*name)
	if n := utf8.RuneCountInString(*name); n < 1 || n > 120 {
		f.Add("display_name", "Geef een naam van 1 tot 120 tekens.")
	}
}

func checkLanguage(lang string, f req.Fields) {
	if lang != "nl" && lang != "en" {
		f.Add("language", "Kies nl of en.")
	}
}

func checkLocation(ctx context.Context, tx pgx.Tx, id *string) error {
	if id == nil {
		return nil
	}
	ok, err := org.CheckLocation(ctx, tx, *id)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.Validation(req.Fields{"location_id": "Kies een bestaande, actieve locatie."})
	}
	return nil
}

func createClient(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var in struct {
			Code        string               `json:"code"`
			DisplayName string               `json:"display_name"`
			LocationID  req.Optional[string] `json:"location_id"`
			Language    *string              `json:"language"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		f := req.Fields{}
		in.Code = strings.TrimSpace(in.Code)
		if !codePattern.MatchString(in.Code) {
			f.Add("code", "Gebruik 1-32 letters, cijfers, - of _ (bijvoorbeeld C-0042).")
		}
		checkDisplayName(&in.DisplayName, f)
		lang := "nl"
		if in.Language != nil {
			lang = *in.Language
			checkLanguage(lang, f)
		}
		if err := f.Err(); err != nil {
			return err
		}
		var location *string
		if in.LocationID.Set {
			location = in.LocationID.Ptr()
		}
		scope := req.Scope(r)
		var c Client
		err := db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := checkLocation(r.Context(), tx, location); err != nil {
				return err
			}
			var profileID string
			if err := tx.QueryRow(r.Context(), `SELECT gen_random_uuid()::text`).Scan(&profileID); err != nil {
				return err
			}
			var id string
			err := tx.QueryRow(r.Context(), `INSERT INTO clients (org_id, code, display_name, location_id, language, active_profile_id)
				VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`,
				scope.OrgID, in.Code, in.DisplayName, location, lang, profileID).Scan(&id)
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Er is al een cliënt met deze code.")
			}
			if err != nil {
				return err
			}
			// Elke cliënt begint met het profiel "standaard" (zoals config.json op de Pi).
			if _, err := tx.Exec(r.Context(), `INSERT INTO profiles (id, org_id, client_id, key, name) VALUES ($1, $2, $3, 'standaard', 'Standaard')`,
				profileID, scope.OrgID, id); err != nil {
				return err
			}
			if err := org.Audit(r.Context(), tx, "client.created", "client", id, map[string]any{"code": in.Code}); err != nil {
				return err
			}
			c, err = getClientRow(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, c.ID)
		httpx.WriteJSON(w, http.StatusCreated, c)
		return nil
	}
}

func updateClient(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := clientID(r)
		if err != nil {
			return err
		}
		var in struct {
			Code            *string                    `json:"code"`
			DisplayName     *string                    `json:"display_name"`
			LocationID      req.Optional[string]       `json:"location_id"`
			Language        *string                    `json:"language"`
			ActiveProfileID *string                    `json:"active_profile_id"`
			Volume          *int                       `json:"volume"`
			LedMode         *string                    `json:"led_mode"`
			Timing          req.Optional[Timing]       `json:"timing"`
			HelpProfile     req.Optional[HelpProfile]  `json:"help_profile"`
			Caretaker       req.Optional[Caretaker]    `json:"caretaker"`
			HelpSettings    req.Optional[HelpSettings] `json:"help_settings"`
			// Alleen een admin mag dit wijzigen (opt-in transcripties).
			TranscriptenDelen *bool `json:"transcripten_delen"`
		}
		if err := httpx.DecodeJSON(w, r, &in); err != nil {
			return err
		}
		if in.TranscriptenDelen != nil {
			if err := auth.RequireRole(r.Context(), auth.RoleAdmin); err != nil {
				return httpx.Forbidden("Alleen een beheerder kan transcripties delen aan- of uitzetten.")
			}
		}
		f := req.Fields{}
		if in.Code != nil {
			*in.Code = strings.TrimSpace(*in.Code)
			if !codePattern.MatchString(*in.Code) {
				f.Add("code", "Gebruik 1-32 letters, cijfers, - of _ (bijvoorbeeld C-0042).")
			}
		}
		if in.DisplayName != nil {
			checkDisplayName(in.DisplayName, f)
		}
		if in.Language != nil {
			checkLanguage(*in.Language, f)
		}
		if in.ActiveProfileID != nil && !req.IsUUID(*in.ActiveProfileID) {
			f.Add("active_profile_id", "Kies een bestaand profiel van deze cliënt.")
		}
		if in.Volume != nil && (*in.Volume < 0 || *in.Volume > 100) {
			f.Add("volume", "Kies een volume van 0 tot en met 100.")
		}
		if in.LedMode != nil && *in.LedMode != "normaal" && *in.LedMode != "discreet" && *in.LedMode != "uit" {
			f.Add("led_mode", "Kies normaal, discreet of uit.")
		}
		var timing, helpProfile, caretaker, helpSettings []byte
		if in.Timing.Set {
			if in.Timing.Null {
				f.Add("timing", "De tijden kunnen niet leeg zijn.")
			} else {
				in.Timing.Value.validate(f)
				timing = mustJSON(in.Timing.Value)
			}
		}
		if in.HelpProfile.Set {
			in.HelpProfile.Value.validate(f)
			helpProfile = mustJSON(in.HelpProfile.Value) // null = leeg object
		}
		if in.Caretaker.Set {
			in.Caretaker.Value.validate(f)
			caretaker = mustJSON(in.Caretaker.Value)
		}
		if in.HelpSettings.Set {
			in.HelpSettings.Value.validate(f)
			helpSettings = mustJSON(in.HelpSettings.Value)
		}
		if err := f.Err(); err != nil {
			return err
		}
		var location *string
		if in.LocationID.Set {
			location = in.LocationID.Ptr()
		}
		scope := req.Scope(r)
		var c Client
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			if err := lockClient(r.Context(), tx, id, true); err != nil {
				return err
			}
			if in.TranscriptenDelen != nil {
				if err := setTranscripts(r.Context(), tx, id, *in.TranscriptenDelen); err != nil {
					return err
				}
			}
			if err := checkLocation(r.Context(), tx, location); err != nil {
				return err
			}
			if in.ActiveProfileID != nil {
				var ok bool
				if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM profiles WHERE id = $1 AND client_id = $2)`,
					*in.ActiveProfileID, id).Scan(&ok); err != nil {
					return err
				}
				if !ok {
					return httpx.Validation(req.Fields{"active_profile_id": "Kies een bestaand profiel van deze cliënt."})
				}
			}
			_, err := tx.Exec(r.Context(), `UPDATE clients SET
					code = coalesce($2, code),
					display_name = coalesce($3, display_name),
					location_id = CASE WHEN $4 THEN $5::uuid ELSE location_id END,
					language = coalesce($6, language),
					active_profile_id = coalesce($7::uuid, active_profile_id),
					volume = coalesce($8, volume),
					led_mode = coalesce($9, led_mode),
					timing = coalesce($10, timing),
					help_profile = coalesce($11, help_profile),
					caretaker = coalesce($12, caretaker),
					help_settings = coalesce($13, help_settings)
				WHERE id = $1`,
				id, in.Code, in.DisplayName, in.LocationID.Set, location, in.Language, in.ActiveProfileID,
				in.Volume, in.LedMode, timing, helpProfile, caretaker, helpSettings)
			if db.IsUniqueViolation(err) {
				return httpx.Conflict("Er is al een cliënt met deze code.")
			}
			if err != nil {
				return err
			}
			// Alleen welke velden zijn gewijzigd, nooit de waarden (privacy).
			changed := []string{}
			for name, set := range map[string]bool{"code": in.Code != nil, "display_name": in.DisplayName != nil,
				"location_id": in.LocationID.Set, "language": in.Language != nil, "active_profile_id": in.ActiveProfileID != nil,
				"volume": in.Volume != nil, "led_mode": in.LedMode != nil, "timing": in.Timing.Set,
				"help_profile": in.HelpProfile.Set, "caretaker": in.Caretaker.Set, "help_settings": in.HelpSettings.Set,
				"transcripten_delen": in.TranscriptenDelen != nil} {
				if set {
					changed = append(changed, name)
				}
			}
			slices.Sort(changed)
			if err := org.Audit(r.Context(), tx, "client.updated", "client", id, map[string]any{"fields": changed}); err != nil {
				return err
			}
			c, err = getClientRow(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, id)
		httpx.WriteJSON(w, http.StatusOK, c)
		return nil
	}
}

// setTranscripts zet transcripten_delen en schrijft bij een wijziging een eigen auditregel.
func setTranscripts(ctx context.Context, tx pgx.Tx, id string, on bool) error {
	var old bool
	if err := tx.QueryRow(ctx, `SELECT transcripten_delen FROM clients WHERE id = $1`, id).Scan(&old); err != nil {
		return err
	}
	if old == on {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE clients SET transcripten_delen = $2 WHERE id = $1`, id, on); err != nil {
		return err
	}
	action := "client.transcripten_delen_uit"
	if on {
		action = "client.transcripten_delen_aan"
	}
	if err := org.Audit(ctx, tx, action, "client", id, map[string]any{"transcripten_delen": on}); err != nil {
		return err
	}
	if on {
		return nil
	}
	// Toestemming ingetrokken: ook wat al in de cloud staat verdwijnt, met een eigen auditregel
	// (alleen het aantal, nooit inhoud). De functie controleert zelf organisatie en rol admin.
	var removed int
	if err := tx.QueryRow(ctx, `SELECT slingbag_delete_client_transcripts($1)`, id).Scan(&removed); err != nil {
		return err
	}
	return org.Audit(ctx, tx, "client.transcripten_verwijderd", "client", id, map[string]any{"verwijderd": removed})
}

func archiveClient(d *app.Deps) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		id, err := clientID(r)
		if err != nil {
			return err
		}
		scope := req.Scope(r)
		var c Client
		err = db.WithOrgTx(r.Context(), d.DB, scope, func(tx pgx.Tx) error {
			tag, err := tx.Exec(r.Context(), `UPDATE clients SET archived_at = coalesce(archived_at, now()) WHERE id = $1`, id)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return httpx.NotFound(msgClientNotFound)
			}
			if err := org.Audit(r.Context(), tx, "client.archived", "client", id, nil); err != nil {
				return err
			}
			c, err = getClientRow(r.Context(), tx, id)
			return err
		})
		if err != nil {
			return err
		}
		notifyChange(r.Context(), scope.OrgID, id)
		httpx.WriteJSON(w, http.StatusOK, c)
		return nil
	}
}
