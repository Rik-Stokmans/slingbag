package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	stdsync "sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/live"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Service maakt en bewaart instellingenpakketten en verwerkt gebeurtenissen.
type Service struct {
	d   *app.Deps
	hub *live.Hub
}

var (
	servicesMu stdsync.Mutex
	services   = map[*app.Deps]*Service{}
	current    *Service // laatst geregistreerde service, voor MarkDirty
)

// For geeft de service bij deze afhankelijkheden (en maakt hem zo nodig aan).
func For(d *app.Deps) *Service {
	servicesMu.Lock()
	defer servicesMu.Unlock()
	if s, ok := services[d]; ok {
		return s
	}
	s := &Service{d: d, hub: live.HubFor(d)}
	services[d] = s
	return s
}

// Release vergeet de service van d (voor tests).
func Release(d *app.Deps) {
	stopPurge(d)
	servicesMu.Lock()
	defer servicesMu.Unlock()
	if current == services[d] {
		current = nil
	}
	delete(services, d)
}

// MarkDirty is voor internal/clients: roep het aan nadat een wijziging aan een cliënt (of zijn
// activiteiten, profielen of planning) is vastgelegd. Voor elk gekoppeld apparaat van de cliënt
// wordt een nieuw pakket gemaakt als de inhoud veranderd is, en het apparaat krijgt bericht.
// ctx moet de identiteit van de medewerker bevatten (auth.WithIdentity). Mislukt dit, dan maakt
// de cloud het pakket alsnog wanneer het apparaat de volgende keer zijn instellingen ophaalt.
func MarkDirty(ctx context.Context, clientID string) error {
	servicesMu.Lock()
	s := current
	servicesMu.Unlock()
	if s == nil {
		return errors.New("sync: niet geregistreerd")
	}
	id, ok := auth.FromContext(ctx)
	if !ok {
		return errors.New("sync: geen identiteit in de context")
	}
	return s.MarkDirty(ctx, id.Scope(), clientID)
}

// MarkDirty maakt zo nodig nieuwe pakketten voor alle actieve apparaten van een cliënt.
func (s *Service) MarkDirty(ctx context.Context, scope db.Scope, clientID string) error {
	var devices []string
	err := db.WithOrgTx(ctx, s.d.DB, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id::text FROM devices WHERE client_id = $1 AND revoked_at IS NULL`, clientID)
		if err != nil {
			return err
		}
		devices, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	var errs []error
	for _, dev := range devices {
		if _, _, err := s.Refresh(ctx, scope, dev, nil); err != nil && !errors.Is(err, ErrInvalidPayload) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Fouten bij het maken van een pakket.
var (
	ErrDeviceNotFound = errors.New("sync: apparaat niet gevonden")
	ErrDeviceRevoked  = errors.New("sync: apparaat ontkoppeld")
	ErrNoClient       = errors.New("sync: apparaat hoort bij geen cliënt")
	ErrInvalidPayload = errors.New("sync: de payload is ongeldig")
)

// PayloadError bevat de validatiefouten van een payload die daarom niet is ondertekend.
type PayloadError struct{ Errors []string }

func (e *PayloadError) Error() string { return "sync: de payload is ongeldig" }
func (e *PayloadError) Unwrap() error { return ErrInvalidPayload }

// StoredPackage is een bewaard, ondertekend pakket.
type StoredPackage struct {
	Version        int64
	IssuedAt       time.Time
	KeyID          string
	Package        []byte // precies de bytes die het apparaat krijgt
	CreatedBy      *string
	AcknowledgedAt *time.Time
	RejectedReason *string
}

// Summary is SettingsPackageSummary uit het contract.
type Summary struct {
	Version        int64      `json:"version"`
	IssuedAt       time.Time  `json:"issued_at"`
	KeyID          string     `json:"key_id"`
	CreatedBy      *string    `json:"created_by"`
	AcknowledgedAt *time.Time `json:"acknowledged_at"`
	RejectedReason *string    `json:"rejected_reason"`
}

// Summary geeft de samenvatting van een pakket.
func (p StoredPackage) Summary() Summary {
	return Summary{Version: p.Version, IssuedAt: p.IssuedAt, KeyID: p.KeyID, CreatedBy: p.CreatedBy,
		AcknowledgedAt: p.AcknowledgedAt, RejectedReason: p.RejectedReason}
}

const packageColumns = `version, issued_at, key_id, package, created_by::text, acknowledged_at, rejected_reason`

func scanPackage(row pgx.Row) (StoredPackage, error) {
	var p StoredPackage
	var pkg string
	err := row.Scan(&p.Version, &p.IssuedAt, &p.KeyID, &pkg, &p.CreatedBy, &p.AcknowledgedAt, &p.RejectedReason)
	p.Package = []byte(pkg)
	return p, err
}

// latestPackage geeft het nieuwste pakket van een apparaat (pgx.ErrNoRows als er geen is).
func latestPackage(ctx context.Context, tx pgx.Tx, deviceID string) (StoredPackage, error) {
	return scanPackage(tx.QueryRow(ctx, `SELECT `+packageColumns+` FROM settings_packages
		WHERE device_id = $1 ORDER BY version DESC LIMIT 1`, deviceID))
}

// payloadOf haalt de canonieke payload uit een bewaard pakket.
func payloadOf(pkg []byte) ([]byte, error) {
	var env struct {
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(pkg, &env); err != nil {
		return nil, err
	}
	return signing.Canonicalize(env.Payload)
}

// ensure zorgt binnen tx dat het nieuwste pakket van het apparaat de huidige gegevens van zijn
// cliënt bevat. Alleen als de inhoud verschilt komt er een nieuwe versie (strikt oplopend).
// created meldt of er een nieuw pakket is gemaakt.
func (s *Service) ensure(ctx context.Context, tx pgx.Tx, orgID, deviceID string, createdBy *string) (StoredPackage, bool, error) {
	var (
		clientID *string
		version  int64
		revoked  bool
	)
	err := tx.QueryRow(ctx, `SELECT client_id::text, settings_version, revoked_at IS NOT NULL FROM devices
		WHERE id = $1 FOR UPDATE`, deviceID).Scan(&clientID, &version, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return StoredPackage{}, false, ErrDeviceNotFound
	}
	if err != nil {
		return StoredPackage{}, false, err
	}
	if revoked {
		return StoredPackage{}, false, ErrDeviceRevoked
	}
	if clientID == nil {
		return StoredPackage{}, false, ErrNoClient
	}
	payload, problems, err := BuildPayload(ctx, tx, *clientID)
	if err != nil {
		return StoredPackage{}, false, err
	}
	if len(problems) > 0 {
		return StoredPackage{}, false, &PayloadError{Errors: problems}
	}
	canonical, err := payload.Canonical()
	if err != nil {
		return StoredPackage{}, false, err
	}
	latest, err := latestPackage(ctx, tx, deviceID)
	switch {
	case err == nil:
		prev, perr := payloadOf(latest.Package)
		if perr == nil && bytes.Equal(prev, canonical) {
			return latest, false, nil
		}
		version = max(version, latest.Version)
	case !errors.Is(err, pgx.ErrNoRows):
		return StoredPackage{}, false, err
	}

	now := s.d.Now().UTC().Truncate(time.Second)
	signed, err := s.d.Signer.SignSettings(signing.SettingsPackage{DeviceID: deviceID, Version: version + 1,
		IssuedAt: signing.FormatTime(now), Payload: canonical})
	if err != nil {
		return StoredPackage{}, false, err
	}
	text, err := signing.Marshal(signed)
	if err != nil {
		return StoredPackage{}, false, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settings_packages (org_id, device_id, version, issued_at, payload, package, key_id, signature, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, orgID, deviceID, signed.Version, now, canonical, string(text),
		signed.KeyID, signed.Signature, createdBy); err != nil {
		return StoredPackage{}, false, err
	}
	if _, err := tx.Exec(ctx, `UPDATE devices SET settings_version = $2 WHERE id = $1`, deviceID, signed.Version); err != nil {
		return StoredPackage{}, false, err
	}
	return StoredPackage{Version: signed.Version, IssuedAt: now, KeyID: signed.KeyID, Package: text, CreatedBy: createdBy}, true, nil
}

// Refresh werkt het pakket van één apparaat bij (in een eigen transactie) en meldt een nieuw
// pakket aan het apparaat.
func (s *Service) Refresh(ctx context.Context, scope db.Scope, deviceID string, createdBy *string) (StoredPackage, bool, error) {
	var (
		pkg     StoredPackage
		created bool
	)
	err := db.WithOrgTx(ctx, s.d.DB, scope, func(tx pgx.Tx) error {
		var err error
		pkg, created, err = s.ensure(ctx, tx, scope.OrgID, deviceID, createdBy)
		return err
	})
	if err != nil {
		return pkg, false, err
	}
	if created {
		s.hub.SettingsAvailable(ctx, scope.OrgID, deviceID, pkg.Version)
	}
	return pkg, created, nil
}
