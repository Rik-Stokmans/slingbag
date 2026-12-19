package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Subprotocol is het WebSocket-subprotocol van het slingbag-protocol.
const Subprotocol = "slingbag.v1"

// bearerPrefix: browsers geven het token mee als tweede subprotocol "bearer.<token>".
const bearerPrefix = "bearer."

const websocket4003 = websocket.StatusCode(4003)

// maxMessage is de grootste toegestane WebSocket-boodschap van een apparaat of medewerker.
const maxMessage = 16 << 10

func originHosts(origins []string) []string { return append([]string(nil), origins...) }

// inbound is één bericht van het apparaat.
type inbound struct {
	T string `json:"t"`
}

// serveDevice handelt GET /v1/device/ws af (achter d.Device).
func (h *Hub) serveDevice(w http.ResponseWriter, r *http.Request) error {
	id := auth.MustFromContext(r.Context())
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}})
	if err != nil {
		return nil // Accept heeft zelf al geantwoord
	}
	if ws.Subprotocol() != Subprotocol {
		_ = ws.Close(websocket.StatusPolicyViolation, "gebruik subprotocol "+Subprotocol)
		return nil
	}
	ws.SetReadLimit(maxMessage)
	c := &deviceConn{orgID: id.OrgID, deviceID: id.DeviceID, ws: ws, send: make(chan []byte, 64),
		since: time.Now(), done: make(chan struct{})}
	if !h.addDevice(c) {
		_ = ws.Close(websocket.StatusGoingAway, "server stopt")
		return nil
	}
	log := httpx.Logger(r.Context())
	log.Info("apparaat verbonden via websocket")
	defer func() {
		h.removeDevice(c)
		c.close(websocket.StatusNormalClosure, "")
		log.Info("websocket van apparaat gesloten")
	}()

	if h.db != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		_ = db.WithDeviceTx(ctx, h.db, c.orgID, func(tx pgx.Tx) error { return touchDevice(ctx, tx, c.deviceID, "direct") })
		cancel()
	}
	go h.writeLoop(c.ws, c.send, c.done)
	go h.deliverPending(h.ctx, c)

	lastTouch := time.Now()
	for {
		ctx, cancel := context.WithTimeout(h.ctx, h.opts.IdleTimeout)
		typ, data, err := ws.Read(ctx)
		cancel()
		if err != nil {
			return nil
		}
		if typ != websocket.MessageText {
			continue
		}
		var m inbound
		if json.Unmarshal(data, &m) != nil {
			c.enqueue(mustJSON(map[string]any{"t": "fout", "message": "Ongeldige JSON."}))
			continue
		}
		switch m.T {
		case "ping":
			c.enqueue(mustJSON(map[string]any{"t": "pong", "ts": time.Now().UTC().Format(time.RFC3339)}))
			if h.db != nil && time.Since(lastTouch) > 20*time.Second {
				lastTouch = time.Now()
				h.deviceTx(c, func(ctx context.Context, tx pgx.Tx) error { return touchDevice(ctx, tx, c.deviceID, "direct") })
			}
		case "pong":
		case "report", "status", "ack":
			// Status en bevestigingen komen als ondertekend rapport: {"t":"report","report":{…}}
			// (of met t "status"/"ack" en een veld "report"). Zonder handtekening: geweigerd.
			raw := signing.UnwrapReport(data)
			if bytes.Equal(raw, data) {
				c.enqueue(mustJSON(map[string]any{"t": "fout",
					"message": "Stuur status en bevestigingen als ondertekend rapport: {\"t\":\"report\",\"report\":{…}}."}))
				continue
			}
			lastTouch = time.Now()
			h.handleReport(c, raw)
		default:
			// Onbekende berichten negeren (nieuwere Pi-software).
		}
	}
}

// handleReport verwerkt een ondertekend rapport (status of bevestiging) van een verbonden apparaat.
func (h *Hub) handleReport(c *deviceConn, raw []byte) {
	rep, err := signing.ParseDeviceReport(raw)
	if err != nil {
		c.enqueue(mustJSON(map[string]any{"t": "fout", "message": "Rapport geweigerd: het is niet goed opgebouwd of niet ondertekend."}))
		return
	}
	switch rep.Kind {
	case signing.ReportStatus:
		var refused string
		ok := h.deviceTx(c, func(ctx context.Context, tx pgx.Tx) error {
			rep, err := verifyReport(ctx, tx, c.deviceID, raw, signing.ReportStatus)
			if err != nil {
				refused = "Status geweigerd: de handtekening klopt niet."
				return nil
			}
			s, ts, err := statusFromReport(rep, h.now())
			if err != nil {
				refused = "Status geweigerd: " + err.Error()
				return nil
			}
			if err := storeStatus(ctx, tx, c.deviceID, s, "direct", ts); errors.Is(err, errStaleStatus) {
				refused = "Status geweigerd: er is al een nieuwere status."
				return nil
			} else if err != nil {
				return err
			}
			return nil
		})
		switch {
		case refused != "":
			c.enqueue(mustJSON(map[string]any{"t": "fout", "message": refused}))
		case ok:
			h.StatusChanged(h.ctx, c.orgID, c.deviceID)
		}
	case signing.ReportCommandAck:
		var refused string
		var changed bool
		var ack CommandAck
		ok := h.deviceTx(c, func(ctx context.Context, tx pgx.Tx) error {
			rep, err := verifyReport(ctx, tx, c.deviceID, raw, signing.ReportCommandAck)
			if err != nil {
				refused = "Bevestiging geweigerd: de handtekening klopt niet."
				return nil
			}
			var fields map[string]string
			if ack, fields = ackFromReport(rep); len(fields) > 0 {
				refused = "Bevestiging geweigerd."
				return nil
			}
			changed, err = storeAck(ctx, tx, c.deviceID, ack, "websocket")
			return err
		})
		switch {
		case refused != "":
			c.enqueue(mustJSON(map[string]any{"t": "fout", "message": refused}))
		case ok && changed:
			_ = h.publish(h.ctx, nil, busMsg{K: kindResult, OrgID: c.orgID, DeviceID: c.deviceID, CmdID: ack.CmdID})
		}
	default:
		c.enqueue(mustJSON(map[string]any{"t": "fout",
			"message": "Stuur het resultaat van een instellingenpakket naar POST /v1/device/settings/ack."}))
	}
}

// deviceTx voert fn uit in de organisatie van het apparaat; true als het lukte.
func (h *Hub) deviceTx(c *deviceConn, fn func(context.Context, pgx.Tx) error) bool {
	if h.db == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(h.ctx, 5*time.Second)
	defer cancel()
	err := db.WithDeviceTx(ctx, h.db, c.orgID, func(tx pgx.Tx) error { return fn(ctx, tx) })
	if err != nil {
		h.log.Warn("bericht van apparaat verwerken mislukt", "device_id", c.deviceID, "fout", err)
		return false
	}
	return true
}

// writeLoop schrijft berichten uit de wachtrij naar de WebSocket, één tegelijk.
func (h *Hub) writeLoop(ws *websocket.Conn, send <-chan []byte, done <-chan struct{}) {
	for {
		select {
		case <-done:
			return
		case msg := <-send:
			ctx, cancel := context.WithTimeout(h.ctx, h.opts.WriteTimeout)
			err := ws.Write(ctx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				_ = ws.CloseNow()
				return
			}
		}
	}
}

// staffToken haalt het token uit de subprotocollen ("bearer.<token>") of de Authorization-header.
func staffToken(r *http.Request) string {
	for _, part := range r.Header.Values("Sec-WebSocket-Protocol") {
		for _, p := range strings.Split(part, ",") {
			p = strings.TrimSpace(p)
			if strings.HasPrefix(p, bearerPrefix) {
				return strings.TrimPrefix(p, bearerPrefix)
			}
		}
	}
	return auth.BearerToken(r)
}

// serveStaff handelt GET /v1/live/ws af: statusupdates en opdrachtresultaten voor medewerkers.
func (h *Hub) serveStaff(authn auth.Authenticator) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		token := staffToken(r)
		if token == "" {
			return httpx.Unauthorized("Log eerst in.")
		}
		orgHint := r.Header.Get(auth.HeaderOrg)
		if orgHint == "" {
			orgHint = r.URL.Query().Get("org_id")
		}
		id, err := authn.Authenticate(r.Context(), token, orgHint)
		if err != nil {
			if errors.Is(err, auth.ErrNoMembership) || errors.Is(err, auth.ErrChooseOrg) {
				return httpx.Forbidden("Je hebt geen toegang tot deze organisatie.")
			}
			return httpx.Unauthorized("Je sessie is ongeldig of verlopen. Log opnieuw in.")
		}
		filter := r.URL.Query().Get("device_id")
		if filter != "" {
			if !uuidPattern.MatchString(filter) {
				return httpx.Validation(map[string]string{"device_id": "Ongeldig apparaat-id."})
			}
			if h.db != nil {
				err := db.WithOrgTx(r.Context(), h.db, id.Scope(), func(tx pgx.Tx) error {
					var x int
					return tx.QueryRow(r.Context(), `SELECT 1 FROM devices WHERE id = $1`, filter).Scan(&x)
				})
				if errors.Is(err, pgx.ErrNoRows) {
					return httpx.NotFound("Dit apparaat bestaat niet.")
				}
				if err != nil {
					return err
				}
			}
		}
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol},
			OriginPatterns: h.opts.OriginPatterns})
		if err != nil {
			return nil
		}
		ws.SetReadLimit(maxMessage)
		s := &staffConn{orgID: id.OrgID, deviceID: filter, ws: ws, send: make(chan []byte, 256), done: make(chan struct{})}
		if !h.addStaff(s) {
			_ = ws.Close(websocket.StatusGoingAway, "server stopt")
			return nil
		}
		defer func() {
			h.removeStaff(s)
			s.close(websocket.StatusNormalClosure, "")
		}()
		go h.writeLoop(ws, s.send, s.done)
		h.sendInitialStatus(r.Context(), id, s)

		// Medewerkers sturen alleen ping; alles andere wordt genegeerd.
		for {
			ctx, cancel := context.WithTimeout(h.ctx, 2*h.opts.IdleTimeout)
			typ, data, err := ws.Read(ctx)
			cancel()
			if err != nil {
				return nil
			}
			var m inbound
			if typ == websocket.MessageText && json.Unmarshal(data, &m) == nil && m.T == "ping" {
				s.enqueue(mustJSON(map[string]any{"t": "pong", "ts": time.Now().UTC().Format(time.RFC3339)}))
			}
		}
	}
}

// sendInitialStatus stuurt na het verbinden de status van alle gevolgde apparaten.
func (h *Hub) sendInitialStatus(ctx context.Context, id auth.Identity, s *staffConn) {
	if h.db == nil {
		return
	}
	var ids []string
	err := db.WithOrgTx(ctx, h.db, id.Scope(), func(tx pgx.Tx) error {
		q := `SELECT id::text FROM devices WHERE revoked_at IS NULL ORDER BY paired_at`
		args := []any{}
		if s.deviceID != "" {
			q = `SELECT id::text FROM devices WHERE id = $1`
			args = append(args, s.deviceID)
		}
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		h.log.Warn("beginstatus lezen mislukt", "fout", err)
		return
	}
	for _, dev := range ids {
		var rec StatusRecord
		err := db.WithOrgTx(ctx, h.db, id.Scope(), func(tx pgx.Tx) error {
			var err error
			rec, err = h.loadStatus(ctx, tx, dev)
			return err
		})
		if err != nil {
			continue
		}
		s.enqueue(mustJSON(map[string]any{"t": "device_status", "device_id": dev, "online": rec.Online,
			"last_seen_at": rec.LastSeenAt, "last_seen_via": rec.LastSeenVia, "status": rec.Status}))
	}
}
