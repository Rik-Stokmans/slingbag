package live

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Channel is het PostgreSQL-kanaal voor LISTEN/NOTIFY tussen API-instanties.
const Channel = "slingbag_live"

// Soorten berichten op het kanaal. Elk bericht bevat alleen id's (en een versienummer),
// nooit inhoud: wie meer nodig heeft, leest het uit de database binnen de juiste organisatie.
const (
	kindCommand   = "cmd"       // nieuwe opdracht; de instantie met de WebSocket levert hem af
	kindDelivered = "delivered" // opdracht is via een WebSocket afgeleverd
	kindResult    = "result"    // apparaat heeft een opdracht bevestigd
	kindSettings  = "settings"  // nieuw instellingenpakket klaar
	kindStatus    = "status"    // nieuwe status van een apparaat
	kindPresence  = "presence"  // apparaat verbonden of verbroken
	kindHeartbeat = "heartbeat" // lijst van apparaten die bij een instantie verbonden zijn
	kindRevoke    = "revoke"    // apparaat ontkoppeld: WebSocket sluiten
)

type busMsg struct {
	K        string   `json:"k"`
	Inst     string   `json:"inst,omitempty"`
	OrgID    string   `json:"org_id,omitempty"`
	DeviceID string   `json:"device_id,omitempty"`
	CmdID    string   `json:"cmd_id,omitempty"`
	Version  int64    `json:"version,omitempty"`
	Online   *bool    `json:"online,omitempty"`
	Since    int64    `json:"since,omitempty"`
	Devices  []string `json:"devices,omitempty"`
}

// execer is een pool, verbinding of transactie.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// publish stuurt een bericht naar alle instanties (ook deze). Met tx gaat het bericht pas weg
// als de transactie slaagt; zo leest de ontvanger altijd de vastgelegde rij.
// Zonder database wordt het bericht alleen hier verwerkt.
func (h *Hub) publish(ctx context.Context, tx execer, m busMsg) error {
	if h.db == nil {
		go h.handle(m)
		return nil
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if tx == nil {
		tx = h.db
	}
	_, err = tx.Exec(ctx, `SELECT pg_notify($1, $2)`, Channel, string(payload))
	return err
}

// listen houdt één verbinding met LISTEN open en verwerkt binnenkomende berichten.
// Valt de verbinding weg, dan probeert hij het opnieuw met oplopende wachttijd.
func (h *Hub) listen() {
	defer h.wg.Done()
	backoff := 200 * time.Millisecond
	for h.ctx.Err() == nil {
		err := h.listenOnce()
		if h.ctx.Err() != nil {
			return
		}
		h.log.Warn("LISTEN onderbroken; opnieuw verbinden", "fout", err, "wacht", backoff.String())
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *Hub) listenOnce() error {
	conn, err := h.acquirer.Acquire(h.ctx)
	if err != nil {
		return err
	}
	// Een verbinding met LISTEN gaat niet terug naar de pool.
	pc := conn.Hijack()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = pc.Close(ctx)
	}()
	if _, err := pc.Exec(h.ctx, "LISTEN "+pgx.Identifier{Channel}.Sanitize()); err != nil {
		return err
	}
	h.markReady()
	for {
		n, err := pc.WaitForNotification(h.ctx)
		if err != nil {
			return err
		}
		var m busMsg
		if err := json.Unmarshal([]byte(n.Payload), &m); err != nil {
			h.log.Warn("onleesbaar bericht op het live-kanaal genegeerd")
			continue
		}
		go h.handle(m)
	}
}

// heartbeat meldt periodiek welke apparaten hier verbonden zijn en ruimt verlopen
// meldingen van andere instanties op.
func (h *Hub) heartbeat() {
	defer h.wg.Done()
	t := time.NewTicker(h.opts.HeartbeatInterval)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
		}
		ids := h.LocalDevices()
		// NOTIFY-berichten zijn hooguit 8000 bytes; een uuid kost ongeveer 39 bytes.
		for start := 0; start < len(ids); start += 150 {
			end := min(start+150, len(ids))
			if err := h.publish(h.ctx, nil, busMsg{K: kindHeartbeat, Inst: h.opts.InstanceID, Devices: ids[start:end]}); err != nil {
				h.log.Warn("hartslag versturen mislukt", "fout", err)
				break
			}
		}
		now := h.now()
		h.mu.Lock()
		for id, p := range h.remote {
			if !now.Before(p.until) {
				delete(h.remote, id)
			}
		}
		h.mu.Unlock()
	}
}

// handle verwerkt één bericht van het kanaal (ook berichten van deze instantie zelf).
func (h *Hub) handle(m busMsg) {
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	switch m.K {
	case kindCommand:
		if c := h.localDevice(m.DeviceID); c != nil && c.orgID == m.OrgID {
			if h.deliverStored(ctx, c, m.CmdID) {
				_ = h.publish(ctx, nil, busMsg{K: kindDelivered, OrgID: m.OrgID, DeviceID: m.DeviceID, CmdID: m.CmdID})
			}
		}
	case kindDelivered:
		h.delivered(m.CmdID)
	case kindResult:
		h.pushCommandResult(ctx, m.OrgID, m.DeviceID, m.CmdID)
	case kindSettings:
		if c := h.localDevice(m.DeviceID); c != nil && c.orgID == m.OrgID {
			c.enqueue(mustJSON(map[string]any{"t": "settings_available", "version": m.Version}))
		}
	case kindStatus:
		h.pushDeviceStatus(ctx, m.OrgID, m.DeviceID)
	case kindPresence:
		if m.Inst != h.opts.InstanceID && m.Online != nil {
			h.remotePresence(m)
		}
		h.pushDeviceStatus(ctx, m.OrgID, m.DeviceID)
	case kindHeartbeat:
		if m.Inst == h.opts.InstanceID {
			return
		}
		until := h.now().Add(3 * h.opts.HeartbeatInterval)
		h.mu.Lock()
		for _, id := range m.Devices {
			if _, local := h.devices[id]; local {
				continue
			}
			p := h.remote[id]
			if p.inst == "" || p.inst == m.Inst {
				h.remote[id] = remotePresence{inst: m.Inst, since: p.since, until: until}
			}
		}
		h.mu.Unlock()
	case kindRevoke:
		if c := h.localDevice(m.DeviceID); c != nil && c.orgID == m.OrgID {
			c.close(websocket4003, "apparaat ontkoppeld")
		}
		h.mu.Lock()
		delete(h.remote, m.DeviceID)
		h.mu.Unlock()
	}
}

// remotePresence verwerkt een melding van een andere instantie dat een apparaat daar
// (niet meer) verbonden is. De nieuwste verbinding wint: een oudere hier wordt gesloten.
func (h *Hub) remotePresence(m busMsg) {
	h.mu.Lock()
	local := h.devices[m.DeviceID]
	if *m.Online {
		if local != nil && local.since.UnixNano() < m.Since {
			delete(h.devices, m.DeviceID)
		} else if local != nil {
			h.mu.Unlock()
			return
		} else {
			local = nil
		}
		h.remote[m.DeviceID] = remotePresence{inst: m.Inst, since: m.Since, until: h.now().Add(3 * h.opts.HeartbeatInterval)}
	} else {
		if p, ok := h.remote[m.DeviceID]; ok && p.inst == m.Inst && p.since <= m.Since {
			delete(h.remote, m.DeviceID)
		}
		local = nil
	}
	h.mu.Unlock()
	if local != nil {
		local.close(4000, "vervangen door een nieuwe verbinding")
	}
}

// systemTx voert fn uit in de organisatie van een bericht (voor verwerking zonder medewerker).
func (h *Hub) systemTx(ctx context.Context, orgID string, fn func(pgx.Tx) error) error {
	return db.WithOrgTx(ctx, h.db, db.Scope{OrgID: orgID, Role: db.RoleSystem}, fn)
}
