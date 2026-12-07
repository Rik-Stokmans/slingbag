package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// States zijn de toestanden van de Pi (slingbag/interaction.py).
var States = []string{"rust", "uitnodiging", "keuze", "zelfstandig", "begeleiding", "pauze", "afronden", "hulpgesprek"}

// DeviceStatus is de status zoals de Pi die meldt (docs/protocol.md, 7.2). Alleen deze velden
// worden bewaard; onbekende velden laat de cloud weg. Geen namen en geen gespreksinhoud.
type DeviceStatus struct {
	TS               string   `json:"ts"`
	Toestand         string   `json:"toestand"`
	Activiteit       *string  `json:"activiteit"`
	Stap             *int     `json:"stap"`
	Stappen          *int     `json:"stappen"`
	Sessie           *string  `json:"sessie"`
	Profiel          *string  `json:"profiel"`
	Volume           *int     `json:"volume,omitempty"`
	Lamp             *string  `json:"lamp"`
	Fout             *string  `json:"fout"`
	HulpFase         *string  `json:"hulp_fase"`
	SpeakerVerbonden *bool    `json:"speaker_verbonden"`
	Software         string   `json:"software,omitempty"`
	SettingsVersion  int64    `json:"settings_version"`
	Waarschuwingen   []string `json:"waarschuwingen"`
}

const maxStatusText = 200

// Validate controleert de status; de melding is Nederlands.
func (s *DeviceStatus) Validate() error {
	if _, err := time.Parse(time.RFC3339, s.TS); err != nil {
		return errors.New("ts moet een tijd met offset zijn (RFC 3339)")
	}
	if !slices.Contains(States, s.Toestand) {
		return fmt.Errorf("onbekende toestand %q", s.Toestand)
	}
	for name, v := range map[string]*string{"activiteit": s.Activiteit, "sessie": s.Sessie, "profiel": s.Profiel,
		"lamp": s.Lamp, "fout": s.Fout, "hulp_fase": s.HulpFase} {
		if v != nil && len(*v) > maxStatusText {
			return fmt.Errorf("%s is te lang", name)
		}
	}
	if s.Volume != nil && (*s.Volume < 0 || *s.Volume > 100) {
		return errors.New("volume moet tussen 0 en 100 liggen")
	}
	for name, v := range map[string]*int{"stap": s.Stap, "stappen": s.Stappen} {
		if v != nil && (*v < 0 || *v > 1000) {
			return fmt.Errorf("%s is ongeldig", name)
		}
	}
	if len(s.Software) > 30 {
		return errors.New("software is te lang")
	}
	if s.SettingsVersion < 0 {
		return errors.New("settings_version is ongeldig")
	}
	if len(s.Waarschuwingen) > 20 {
		return errors.New("te veel waarschuwingen")
	}
	for _, w := range s.Waarschuwingen {
		if len(w) > maxStatusText {
			return errors.New("waarschuwing is te lang")
		}
	}
	if s.Waarschuwingen == nil {
		s.Waarschuwingen = []string{}
	}
	return nil
}

// ParseStatus leest en controleert een status (onbekende velden worden genegeerd).
func ParseStatus(raw []byte) (DeviceStatus, error) {
	var s DeviceStatus
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, errors.New("de status is geen geldige JSON")
	}
	return s, s.Validate()
}

// errStaleStatus: het rapport is ouder dan de laatst bewaarde status (bijvoorbeeld een oude,
// opnieuw afgespeelde status via de telefoon).
var errStaleStatus = errors.New("live: verouderde status")

// storeStatus bewaart de status uit een ondertekend rapport (met tijdstip reportTS) bij het
// apparaat en werkt "laatst gezien" bij. pgx.ErrNoRows als het apparaat ontkoppeld is,
// errStaleStatus als er al een nieuwere status is.
func storeStatus(ctx context.Context, tx pgx.Tx, deviceID string, s DeviceStatus, via string, reportTS time.Time) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	var software *string
	if s.Software != "" {
		software = &s.Software
	}
	tag, err := tx.Exec(ctx, `UPDATE devices SET last_status = $2, last_seen_at = now(), last_seen_via = $3,
		software_version = coalesce($4, software_version), last_status_report_at = $5
		WHERE id = $1 AND revoked_at IS NULL AND (last_status_report_at IS NULL OR last_status_report_at <= $5)`,
		deviceID, raw, via, software, reportTS)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var revoked bool
	if err := tx.QueryRow(ctx, `SELECT revoked_at IS NOT NULL FROM devices WHERE id = $1`, deviceID).Scan(&revoked); err != nil {
		return err
	}
	if revoked {
		return pgx.ErrNoRows
	}
	return errStaleStatus
}

// touchDevice werkt alleen "laatst gezien" bij.
func touchDevice(ctx context.Context, tx pgx.Tx, deviceID, via string) error {
	_, err := tx.Exec(ctx, `UPDATE devices SET last_seen_at = now(), last_seen_via = $2 WHERE id = $1`, deviceID, via)
	return err
}

// StatusRecord is DeviceStatusRecord uit het contract.
type StatusRecord struct {
	DeviceID    string          `json:"device_id"`
	Online      bool            `json:"online"`
	LastSeenAt  *time.Time      `json:"last_seen_at"`
	LastSeenVia *string         `json:"last_seen_via"`
	Status      json.RawMessage `json:"status"`
}

// loadStatus leest de laatst bekende status; pgx.ErrNoRows als het apparaat niet bestaat.
func (h *Hub) loadStatus(ctx context.Context, tx pgx.Tx, deviceID string) (StatusRecord, error) {
	r := StatusRecord{DeviceID: deviceID}
	var status []byte
	err := tx.QueryRow(ctx, `SELECT last_seen_at, last_seen_via, last_status FROM devices WHERE id = $1`, deviceID).
		Scan(&r.LastSeenAt, &r.LastSeenVia, &status)
	if err != nil {
		return r, err
	}
	r.Status = json.RawMessage("null")
	if len(status) > 0 {
		r.Status = status
	}
	r.Online = h.Online(deviceID)
	return r, nil
}

// pushDeviceStatus stuurt de actuele status naar de medewerkers op deze instantie die het apparaat volgen.
func (h *Hub) pushDeviceStatus(ctx context.Context, orgID, deviceID string) {
	subs := h.staffFor(orgID, deviceID)
	if len(subs) == 0 || h.db == nil {
		return
	}
	var rec StatusRecord
	err := h.systemTx(ctx, orgID, func(tx pgx.Tx) error {
		var err error
		rec, err = h.loadStatus(ctx, tx, deviceID)
		return err
	})
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			h.log.Warn("status lezen mislukt", "device_id", deviceID, "fout", err)
		}
		return
	}
	msg := mustJSON(map[string]any{"t": "device_status", "device_id": deviceID, "online": rec.Online,
		"last_seen_at": rec.LastSeenAt, "last_seen_via": rec.LastSeenVia, "status": rec.Status})
	for _, s := range subs {
		s.enqueue(msg)
	}
}
