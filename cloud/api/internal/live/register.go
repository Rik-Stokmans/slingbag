package live

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// Register zet de routes van dit pakket op mux.
func Register(mux *http.ServeMux, d *app.Deps) {
	h := HubFor(d)
	a := &api{d: d, hub: h}
	mux.Handle("GET /v1/device/ws", d.Device(h.serveDevice))
	mux.Handle("GET /v1/live/ws", httpx.Handle(h.serveStaff(d.Auth)))
	mux.Handle("GET /v1/devices/{deviceId}/commands", d.Staff(a.listCommands))
	mux.Handle("POST /v1/devices/{deviceId}/commands", d.Writer(a.sendCommand))
	mux.Handle("GET /v1/devices/{deviceId}/status", d.Staff(a.getStatus))
	// Doorgeven via bluetooth mag alleen een admin of begeleider; het rapport zelf moet door
	// het apparaat ondertekend zijn.
	mux.Handle("POST /v1/relay/devices/{deviceId}/status", d.Writer(a.relayStatus))
	mux.Handle("POST /v1/relay/devices/{deviceId}/command-acks", d.Writer(a.relayAck))
}

type api struct {
	d   *app.Deps
	hub *Hub
}

func (a *api) requireDB() error {
	if a.d.DB == nil {
		return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
	}
	return nil
}

func deviceParam(r *http.Request) (string, error) {
	id := r.PathValue("deviceId")
	if !uuidPattern.MatchString(id) {
		return "", httpx.NotFound("Dit apparaat bestaat niet.")
	}
	return id, nil
}

var errNotFound = httpx.NotFound("Dit apparaat bestaat niet.")

// staffTx voert fn uit in de organisatie van de ingelogde medewerker.
func (a *api) staffTx(r *http.Request, fn func(pgx.Tx) error) error {
	return db.WithOrgTx(r.Context(), a.d.DB, auth.MustFromContext(r.Context()).Scope(), fn)
}

func (a *api) sendCommand(w http.ResponseWriter, r *http.Request) error {
	if err := a.requireDB(); err != nil {
		return err
	}
	deviceID, err := deviceParam(r)
	if err != nil {
		return err
	}
	var req CommandRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	args, fields := ValidateCommand(req)
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	id := auth.MustFromContext(r.Context())
	out, err := a.hub.issue(r.Context(), func(fn func(pgx.Tx) error) error {
		return a.staffTx(r, func(tx pgx.Tx) error {
			if err := fn(tx); err != nil {
				return err
			}
			if req.Command == "volume" {
				// Ook bij de cliënt bewaren, zodat het volgende pakket dit volume houdt.
				if err := storeClientVolume(r.Context(), tx, deviceID, args); err != nil {
					return err
				}
			}
			return audit(r, tx, id, "device.command", deviceID, map[string]any{"command": req.Command})
		})
	}, id.OrgID, deviceID, id.UserID, req.Command, args, a.d.Config.CommandTokenTTL)
	switch {
	case errors.Is(err, ErrDeviceNotFound):
		return errNotFound
	case errors.Is(err, ErrDeviceRevoked):
		return httpx.Conflict("Dit apparaat is ontkoppeld en kan geen opdrachten meer krijgen.")
	case err != nil:
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

func limitParam(r *http.Request) (int, error) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return 0, httpx.Validation(map[string]string{"limit": "Kies een getal van 1 tot en met 200."})
		}
		limit = n
	}
	return limit, nil
}

func (a *api) listCommands(w http.ResponseWriter, r *http.Request) error {
	if err := a.requireDB(); err != nil {
		return err
	}
	deviceID, err := deviceParam(r)
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	items := []CommandRecord{}
	err = a.staffTx(r, func(tx pgx.Tx) error {
		if err := deviceExists(r, tx, deviceID); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT `+commandColumns+` FROM device_commands WHERE device_id = $1
			ORDER BY issued_at DESC, id DESC LIMIT $2`, deviceID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			c, err := scanCommand(rows)
			if err != nil {
				return err
			}
			items = append(items, c)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func deviceExists(r *http.Request, tx pgx.Tx, deviceID string) error {
	var x int
	err := tx.QueryRow(r.Context(), `SELECT 1 FROM devices WHERE id = $1`, deviceID).Scan(&x)
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	return err
}

func (a *api) getStatus(w http.ResponseWriter, r *http.Request) error {
	if err := a.requireDB(); err != nil {
		return err
	}
	deviceID, err := deviceParam(r)
	if err != nil {
		return err
	}
	var rec StatusRecord
	err = a.staffTx(r, func(tx pgx.Tx) error {
		var err error
		rec, err = a.hub.loadStatus(r.Context(), tx, deviceID)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, rec)
	return nil
}

func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "Het verzoek is te groot.")
		}
		return nil, httpx.BadRequest("Het verzoek kon niet gelezen worden.")
	}
	return data, nil
}

// relayStatus: de telefoon geeft een via bluetooth gelezen status door.
func (a *api) relayStatus(w http.ResponseWriter, r *http.Request) error {
	if err := a.requireDB(); err != nil {
		return err
	}
	deviceID, err := deviceParam(r)
	if err != nil {
		return err
	}
	data, err := readBody(w, r, maxMessage)
	if err != nil {
		return err
	}
	raw := signing.UnwrapReport(data)
	err = a.staffTx(r, func(tx pgx.Tx) error {
		rep, err := verifyReport(r.Context(), tx, deviceID, raw, signing.ReportStatus)
		if err != nil {
			return reportError(err)
		}
		s, ts, err := statusFromReport(rep, a.hub.now())
		if err != nil {
			return httpx.Validation(map[string]string{"status": err.Error()})
		}
		err = storeStatus(r.Context(), tx, deviceID, s, "relay", ts)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return httpx.Conflict("Dit apparaat is ontkoppeld.")
		case errors.Is(err, errStaleStatus):
			return httpx.Conflict("Er is al een nieuwere status van dit apparaat; deze is niet bewaard.")
		}
		return err
	})
	if err != nil {
		return err
	}
	a.hub.StatusChanged(r.Context(), auth.MustFromContext(r.Context()).OrgID, deviceID)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// relayAck: de telefoon geeft een via bluetooth ontvangen bevestiging door.
func (a *api) relayAck(w http.ResponseWriter, r *http.Request) error {
	if err := a.requireDB(); err != nil {
		return err
	}
	deviceID, err := deviceParam(r)
	if err != nil {
		return err
	}
	data, err := readBody(w, r, maxMessage)
	if err != nil {
		return err
	}
	raw := signing.UnwrapReport(data)
	var changed bool
	var ack CommandAck
	err = a.staffTx(r, func(tx pgx.Tx) error {
		rep, err := verifyReport(r.Context(), tx, deviceID, raw, signing.ReportCommandAck)
		if err != nil {
			return reportError(err)
		}
		var fields map[string]string
		if ack, fields = ackFromReport(rep); len(fields) > 0 {
			return httpx.Validation(fields)
		}
		var x int
		err = tx.QueryRow(r.Context(), `SELECT 1 FROM device_commands WHERE id = $1 AND device_id = $2`, ack.CmdID, deviceID).Scan(&x)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("Deze opdracht bestaat niet.")
		}
		if err != nil {
			return err
		}
		changed, err = storeAck(r.Context(), tx, deviceID, ack, "relay")
		if err != nil {
			return err
		}
		return touchDevice(r.Context(), tx, deviceID, "relay")
	})
	if err != nil {
		return err
	}
	if changed {
		_ = a.hub.publish(r.Context(), nil, busMsg{K: kindResult, OrgID: auth.MustFromContext(r.Context()).OrgID,
			DeviceID: deviceID, CmdID: ack.CmdID})
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// reportError zet een fout van verifyReport om in een antwoord voor de telefoon.
func reportError(err error) error {
	switch {
	case errors.Is(err, errReportDevice):
		return errNotFound
	case errors.Is(err, errReportRevoked):
		return httpx.Conflict("Dit apparaat is ontkoppeld.")
	case errors.Is(err, errReportInvalid):
		return httpx.BadRequest("Dit rapport moet door de slingbag ondertekend zijn (domein slingbag/device-report/v1) en de handtekening moet kloppen.")
	}
	return err
}

// audit schrijft een regel in het auditlog (alleen id's en de soort opdracht, geen inhoud).
func audit(r *http.Request, tx pgx.Tx, id auth.Identity, action, deviceID string, details map[string]any) error {
	raw, err := json.Marshal(details)
	if err != nil {
		return err
	}
	var user *string
	if id.UserID != "" {
		user = &id.UserID
	}
	_, err = tx.Exec(r.Context(), `INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id, details, request_id)
		VALUES ($1, $2, $3, 'device', $4, $5, $6)`, id.OrgID, user, action, deviceID, raw, httpx.RequestID(r.Context()))
	return err
}
