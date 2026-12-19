package devices

import (
	"crypto/ed25519"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/sync"
)

// Device is een apparaat zoals medewerkers het zien (Device in het contract).
type Device struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	ClientID        *string    `json:"client_id"`
	KeyFingerprint  string     `json:"key_fingerprint"`
	SoftwareVersion *string    `json:"software_version"`
	LastSeenAt      *time.Time `json:"last_seen_at"`
	LastSeenVia     *string    `json:"last_seen_via"`
	Online          bool       `json:"online"`
	SettingsVersion int64      `json:"settings_version"`
	AppliedVersion  int64      `json:"applied_version"`
	PairedAt        time.Time  `json:"paired_at"`
	RevokedAt       *time.Time `json:"revoked_at"`
}

const deviceColumns = `id::text, name, client_id::text, key_fingerprint, software_version, last_seen_at, last_seen_via,
	settings_version, applied_version, paired_at, revoked_at`

func (a *api) scanDevice(row pgx.Row) (Device, error) {
	var d Device
	err := row.Scan(&d.ID, &d.Name, &d.ClientID, &d.KeyFingerprint, &d.SoftwareVersion, &d.LastSeenAt, &d.LastSeenVia,
		&d.SettingsVersion, &d.AppliedVersion, &d.PairedAt, &d.RevokedAt)
	if err == nil && d.RevokedAt == nil {
		d.Online = a.hub.Online(d.ID)
	}
	return d, err
}

func (a *api) loadDevice(r *http.Request, tx pgx.Tx, id string, lock bool) (Device, error) {
	q := `SELECT ` + deviceColumns + ` FROM devices WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	d, err := a.scanDevice(tx.QueryRow(r.Context(), q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return d, errDeviceNotFound
	}
	return d, err
}

func deviceParam(r *http.Request) (string, error) {
	id := r.PathValue("deviceId")
	if !uuidPattern.MatchString(id) {
		return "", errDeviceNotFound
	}
	return id, nil
}

func (a *api) list(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var clientID *string
	if c := q.Get("client_id"); c != "" {
		if !uuidPattern.MatchString(c) {
			return httpx.Validation(map[string]string{"client_id": "Ongeldig cliënt-id."})
		}
		clientID = &c
	}
	includeRevoked := false
	switch q.Get("include_revoked") {
	case "", "false", "0":
	case "true", "1":
		includeRevoked = true
	default:
		return httpx.Validation(map[string]string{"include_revoked": "Kies true of false."})
	}
	items := []Device{}
	err := a.staffTx(r, func(tx pgx.Tx) error {
		rows, err := tx.Query(r.Context(), `SELECT `+deviceColumns+` FROM devices
			WHERE ($1::uuid IS NULL OR client_id = $1) AND ($2 OR revoked_at IS NULL)
			ORDER BY paired_at DESC, id`, clientID, includeRevoked)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := a.scanDevice(rows)
			if err != nil {
				return err
			}
			items = append(items, d)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func (a *api) get(w http.ResponseWriter, r *http.Request) error {
	id, err := deviceParam(r)
	if err != nil {
		return err
	}
	var d Device
	err = a.staffTx(r, func(tx pgx.Tx) error {
		var err error
		d, err = a.loadDevice(r, tx, id, false)
		return err
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

type deviceUpdate struct {
	Name     *string `json:"name"`
	ClientID *string `json:"client_id"`
}

func (a *api) update(w http.ResponseWriter, r *http.Request) error {
	id, err := deviceParam(r)
	if err != nil {
		return err
	}
	var req deviceUpdate
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	fields := map[string]string{}
	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" || len([]rune(n)) > 60 {
			fields["name"] = "Geef een naam van 1 tot 60 tekens."
		}
		req.Name = &n
	}
	if req.ClientID != nil && !uuidPattern.MatchString(*req.ClientID) {
		fields["client_id"] = "Kies een bestaande cliënt."
	}
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	ident := auth.MustFromContext(r.Context())
	var d Device
	clientChanged := false
	err = a.staffTx(r, func(tx pgx.Tx) error {
		cur, err := a.loadDevice(r, tx, id, true)
		if err != nil {
			return err
		}
		if req.ClientID != nil && (cur.ClientID == nil || *cur.ClientID != *req.ClientID) {
			if cur.RevokedAt != nil {
				return httpx.Conflict("Dit apparaat is ontkoppeld; koppel het opnieuw met een koppelcode.")
			}
			var archived bool
			err := tx.QueryRow(r.Context(), `SELECT archived_at IS NOT NULL FROM clients WHERE id = $1`, *req.ClientID).Scan(&archived)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && archived) {
				return httpx.Validation(map[string]string{"client_id": "Kies een bestaande cliënt."})
			}
			if err != nil {
				return err
			}
			clientChanged = true
		}
		if _, err := tx.Exec(r.Context(), `UPDATE devices SET name = coalesce($2, name), client_id = coalesce($3::uuid, client_id) WHERE id = $1`,
			id, req.Name, req.ClientID); err != nil {
			return err
		}
		details := map[string]any{}
		if req.Name != nil {
			details["name"] = true
		}
		if clientChanged {
			details["client_id"] = *req.ClientID
		}
		if err := audit(r, tx, ident.OrgID, userPtr(ident), nil, "device.updated", id, details); err != nil {
			return err
		}
		d, err = a.loadDevice(r, tx, id, false)
		return err
	})
	if err != nil {
		return err
	}
	if clientChanged {
		// Andere cliënt: meteen een pakket met diens instellingen (als die compleet zijn).
		if _, _, err := a.sync.Refresh(r.Context(), ident.Scope(), id, userPtr(ident)); err != nil && !errors.Is(err, sync.ErrInvalidPayload) {
			httpx.Logger(r.Context()).Warn("pakket na cliëntwissel niet gemaakt", "device_id", id, "fout", err)
		}
		_ = a.staffTx(r, func(tx pgx.Tx) error {
			var err error
			d, err = a.loadDevice(r, tx, id, false)
			return err
		})
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

func (a *api) revoke(w http.ResponseWriter, r *http.Request) error {
	id, err := deviceParam(r)
	if err != nil {
		return err
	}
	ident := auth.MustFromContext(r.Context())
	var d Device
	changed := false
	err = a.staffTx(r, func(tx pgx.Tx) error {
		var err error
		if changed, err = revokeDevice(r, tx, ident, id, "device.revoked"); err != nil {
			return err
		}
		d, err = a.loadDevice(r, tx, id, false)
		return err
	})
	if err != nil {
		return err
	}
	if changed {
		a.hub.Kick(r.Context(), ident.OrgID, id)
		d.Online = false
	}
	httpx.WriteJSON(w, http.StatusOK, d)
	return nil
}

// revokeDevice ontkoppelt een apparaat binnen tx: revoked_at zetten, de publieke sleutel
// onbruikbaar maken en een auditregel schrijven (actor: de medewerker of het apparaat zelf).
// changed is false als het apparaat al ontkoppeld was.
func revokeDevice(r *http.Request, tx pgx.Tx, actor auth.Identity, id, action string) (bool, error) {
	var pub []byte
	var revoked bool
	err := tx.QueryRow(r.Context(), `SELECT public_key, revoked_at IS NOT NULL FROM devices WHERE id = $1 FOR UPDATE`, id).
		Scan(&pub, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, errDeviceNotFound
	}
	if err != nil || revoked {
		return false, err
	}
	if _, err := tx.Exec(r.Context(), `UPDATE devices SET revoked_at = now() WHERE id = $1`, id); err != nil {
		return false, err
	}
	if err := tombstoneKey(r, tx, id, ed25519.PublicKey(pub)); err != nil {
		return false, err
	}
	var device *string
	if actor.Kind == auth.KindDevice {
		device = &actor.DeviceID
	}
	return true, audit(r, tx, actor.OrgID, userPtr(actor), device, action, id, nil)
}

// unpair is POST /v1/device/unpair: de slingbag ontkoppelt zichzelf (bijvoorbeeld na het
// wissen van de koppeling op het apparaat). Daarna werkt het apparaattoken meteen niet meer.
func (a *api) unpair(w http.ResponseWriter, r *http.Request) error {
	if a.d.DB == nil {
		return errNoDB
	}
	ident := auth.MustFromContext(r.Context())
	var changed bool
	err := db.WithDeviceTx(r.Context(), a.d.DB, ident.OrgID, func(tx pgx.Tx) error {
		var err error
		changed, err = revokeDevice(r, tx, ident, ident.DeviceID, "device.unpaired")
		return err
	})
	if err != nil {
		return err
	}
	if changed {
		a.hub.Kick(r.Context(), ident.OrgID, ident.DeviceID)
		httpx.Logger(r.Context()).Info("slingbag heeft zichzelf ontkoppeld")
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
