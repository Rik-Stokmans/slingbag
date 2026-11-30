package live

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Status en bevestigingen van opdrachten moeten door het apparaat ondertekend zijn
// (signing.DeviceReport, domein slingbag/device-report/v1), zowel rechtstreeks via de WebSocket
// als doorgegeven via de telefoon. Zo kan een telefoon geen status of resultaat verzinnen.

var (
	errReportDevice  = errors.New("live: apparaat onbekend")
	errReportRevoked = errors.New("live: apparaat ontkoppeld")
	errReportInvalid = errors.New("live: rapport niet geldig ondertekend")
)

// verifyReport controleert een rapport binnen tx (scope van de organisatie): het apparaat moet
// bestaan en niet ontkoppeld zijn, en de handtekening moet kloppen met zijn sleutel.
func verifyReport(ctx context.Context, tx pgx.Tx, deviceID string, raw []byte, kind string) (signing.DeviceReport, error) {
	var pub []byte
	var revoked bool
	err := tx.QueryRow(ctx, `SELECT public_key, revoked_at IS NOT NULL FROM devices WHERE id = $1`, deviceID).Scan(&pub, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return signing.DeviceReport{}, errReportDevice
	}
	if err != nil {
		return signing.DeviceReport{}, err
	}
	if revoked {
		return signing.DeviceReport{}, errReportRevoked
	}
	rep, err := signing.VerifyDeviceReport(ed25519.PublicKey(pub), raw, deviceID, kind)
	if err != nil {
		return rep, fmt.Errorf("%w: %v", errReportInvalid, err)
	}
	return rep, nil
}

// MaxStatusAhead is hoever de tijd van een statusrapport voor mag lopen op de klok van de server.
// Een status met een tijd ver in de toekomst zou elke latere, echte status als "verouderd"
// laten weigeren (storeStatus bewaart alleen nieuwere rapporten).
const MaxStatusAhead = 5 * time.Minute

// statusFromReport leest de status uit een gecontroleerd rapport en weigert een rapport waarvan
// de tijd meer dan MaxStatusAhead voorloopt op now (de klok van de server).
func statusFromReport(rep signing.DeviceReport, now time.Time) (DeviceStatus, time.Time, error) {
	ts, _ := signing.ParseTime(rep.TS)
	if ts.After(now.Add(MaxStatusAhead)) {
		return DeviceStatus{}, ts, errors.New("de tijd van het rapport ligt meer dan 5 minuten in de toekomst; controleer de klok van de slingbag")
	}
	s, err := ParseStatus(rep.Body)
	return s, ts, err
}

// ackFromReport leest de bevestiging van een opdracht uit een gecontroleerd rapport.
func ackFromReport(rep signing.DeviceReport) (CommandAck, map[string]string) {
	var a CommandAck
	if err := json.Unmarshal(rep.Body, &a); err != nil {
		return a, map[string]string{"body": "De bevestiging is ongeldig."}
	}
	return a, a.Validate()
}

// storeClientVolume onthoudt het volume van een live-opdracht ook bij de cliënt, zodat het
// volgende instellingenpakket het nieuwe volume houdt en de Pi niet terugspringt. Bij een stap
// telt die op bij het laatst gemelde volume van het apparaat als die melding nieuwer is dan de
// laatste wijziging van de cliënt, en anders bij het volume van de cliënt.
func storeClientVolume(ctx context.Context, tx pgx.Tx, deviceID string, args json.RawMessage) error {
	var a volumeArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return err
	}
	var clientID *string
	var reported, stored *int
	err := tx.QueryRow(ctx, `SELECT d.client_id::text,
			CASE WHEN d.last_status_report_at > c.updated_at THEN (d.last_status ->> 'volume')::int END, c.volume
		FROM devices d LEFT JOIN clients c ON c.id = d.client_id WHERE d.id = $1`, deviceID).Scan(&clientID, &reported, &stored)
	if err != nil || clientID == nil || stored == nil {
		return err
	}
	next := *stored
	switch {
	case a.Volume != nil:
		next = *a.Volume
	case a.Stap != nil:
		base := *stored
		if reported != nil {
			base = *reported
		}
		next = base + *a.Stap
	}
	next = max(0, min(100, next))
	if next == *stored {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE clients SET volume = $2 WHERE id = $1`, *clientID, next); err != nil {
		return err
	}
	return org.Audit(ctx, tx, "client.updated", "client", *clientID, map[string]any{"fields": []string{"volume"}, "via": "live_opdracht"})
}
