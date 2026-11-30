package devices

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// PairingCode is het antwoord bij het maken van een koppelcode. De code zelf wordt niet bewaard.
type PairingCode struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expires_at"`
	ClientID  string    `json:"client_id"`
}

// NewPairingCode maakt een willekeurige code van 8 tekens uit signing.PairingAlphabet en geeft
// hem in de vorm XXXX-XXXX. 256 is deelbaar door 32, dus elk teken is even waarschijnlijk.
func NewPairingCode() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	out := make([]byte, 0, 9)
	for i, x := range b {
		if i == 4 {
			out = append(out, '-')
		}
		out = append(out, signing.PairingAlphabet[x&31])
	}
	return string(out)
}

// CodeHash is wat de cloud van een koppelcode bewaart: SHA-256 van de genormaliseerde code.
func CodeHash(code string) []byte {
	sum := sha256.Sum256([]byte(signing.NormalizePairingCode(code)))
	return sum[:]
}

func (a *api) createPairingCode(w http.ResponseWriter, r *http.Request) error {
	clientID := r.PathValue("clientId")
	if !uuidPattern.MatchString(clientID) {
		return errClientNotFound
	}
	id := auth.MustFromContext(r.Context())
	now := a.d.Now()
	out := PairingCode{ExpiresAt: now.Add(a.d.Config.PairingCodeTTL).UTC().Truncate(time.Second), ClientID: clientID}
	err := a.staffTx(r, func(tx pgx.Tx) error {
		var archived bool
		err := tx.QueryRow(r.Context(), `SELECT archived_at IS NOT NULL FROM clients WHERE id = $1`, clientID).Scan(&archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return errClientNotFound
		}
		if err != nil {
			return err
		}
		if archived {
			return httpx.Conflict("Deze cliënt is gearchiveerd.")
		}
		// Een botsing (twee gelijke codes tegelijk geldig) is vrijwel onmogelijk; probeer dan opnieuw.
		for attempt := 0; ; attempt++ {
			out.Code = NewPairingCode()
			_, err = tx.Exec(r.Context(), `SAVEPOINT code`)
			if err != nil {
				return err
			}
			var codeID string
			err = tx.QueryRow(r.Context(), `INSERT INTO pairing_codes (org_id, client_id, code_hash, created_by, created_at, expires_at)
				VALUES ($1, $2, $3, $4, $5, $6) RETURNING id::text`, id.OrgID, clientID, CodeHash(out.Code), userPtr(id), now, out.ExpiresAt).Scan(&codeID)
			if err == nil {
				return audit(r, tx, id.OrgID, userPtr(id), nil, "device.pairing_code", codeID, map[string]any{"client_id": clientID})
			}
			if !db.IsUniqueViolation(err) || attempt >= 3 {
				return err
			}
			if _, err := tx.Exec(r.Context(), `ROLLBACK TO SAVEPOINT code`); err != nil {
				return err
			}
		}
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusCreated, out)
	return nil
}

// claimRequest is het koppelverzoek; streng gelezen (geen onbekende velden).
type claimRequest struct {
	Code       string     `json:"code"`
	PublicKey  string     `json:"public_key"`
	DeviceInfo deviceInfo `json:"device_info"`
	Proof      string     `json:"proof"`
}

type deviceInfo struct {
	Model    string `json:"model,omitempty"`
	Software string `json:"software,omitempty"`
}

// ClaimResult is PairingClaimResult uit het contract.
type ClaimResult struct {
	DeviceID  string          `json:"device_id"`
	OrgID     string          `json:"org_id"`
	ClientID  string          `json:"client_id"`
	CloudKeys []app.PublicKey `json:"cloud_keys"`
	APIBase   string          `json:"api_base"`
}

func (a *api) apiBase(r *http.Request) string {
	if a.opts.PublicURL != "" {
		return strings.TrimSuffix(a.opts.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if a.opts.TrustProxy {
		if p := r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
			scheme = p
		}
	}
	return scheme + "://" + r.Host
}

func (a *api) claim(w http.ResponseWriter, r *http.Request) error {
	if err := a.rateLimited(w, r, a.claims); err != nil {
		return err
	}
	if a.d.DB == nil {
		return errNoDB
	}
	var req claimRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	fields := map[string]string{}
	if len(signing.NormalizePairingCode(req.Code)) != 8 {
		fields["code"] = "Een koppelcode heeft 8 tekens, bijvoorbeeld K7QM-4R9X."
	}
	if len([]rune(req.DeviceInfo.Model)) > 60 {
		fields["device_info.model"] = "Hooguit 60 tekens."
	}
	if len([]rune(req.DeviceInfo.Software)) > 30 {
		fields["device_info.software"] = "Hooguit 30 tekens."
	}
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	info, _ := json.Marshal(req.DeviceInfo)
	pub, err := signing.VerifyPairingClaim(signing.PairingClaim{Code: req.Code, PublicKey: req.PublicKey, DeviceInfo: info, Proof: req.Proof})
	if err != nil {
		return httpx.BadRequest("Het bewijs bij dit koppelverzoek klopt niet.")
	}

	// De organisatie is nog onbekend: opzoeken via de SECURITY DEFINER-functie (alleen geldige codes).
	var codeID, orgID, clientID string
	err = a.d.DB.QueryRow(r.Context(), `SELECT pairing_code_id::text, org_id::text, client_id::text FROM slingbag_pairing_lookup($1)`,
		CodeHash(req.Code)).Scan(&codeID, &orgID, &clientID)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.NotFound("Deze koppelcode is onbekend, verlopen of al gebruikt. Vraag een nieuwe code aan.")
	}
	if err != nil {
		return err
	}

	fp := signing.KeyFingerprint(pub)
	var deviceID string
	err = db.WithOrgTx(r.Context(), a.d.DB, db.Scope{OrgID: orgID, Role: db.RoleSystem}, func(tx pgx.Tx) error {
		var used bool
		var expires time.Time
		err := tx.QueryRow(r.Context(), `SELECT used_at IS NOT NULL, expires_at FROM pairing_codes WHERE id = $1 FOR UPDATE`, codeID).
			Scan(&used, &expires)
		if err != nil {
			return err
		}
		if used {
			return httpx.Conflict("Deze koppelcode is al gebruikt.")
		}
		if !time.Now().Before(expires) {
			return httpx.NotFound("Deze koppelcode is verlopen. Vraag een nieuwe code aan.")
		}
		var archived bool
		if err := tx.QueryRow(r.Context(), `SELECT archived_at IS NOT NULL FROM clients WHERE id = $1`, clientID).Scan(&archived); err != nil {
			return err
		}
		if archived {
			return httpx.Conflict("De cliënt bij deze koppelcode is gearchiveerd.")
		}
		var existing string
		var revoked bool
		err = tx.QueryRow(r.Context(), `SELECT id::text, revoked_at IS NOT NULL FROM devices WHERE public_key = $1 FOR UPDATE`, []byte(pub)).
			Scan(&existing, &revoked)
		switch {
		case err == nil && !revoked:
			return httpx.Conflict("Deze slingbag is al gekoppeld. Ontkoppel hem eerst.")
		case err == nil && revoked:
			if err := tombstoneKey(r, tx, existing, pub); err != nil {
				return err
			}
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		var software *string
		if req.DeviceInfo.Software != "" {
			software = &req.DeviceInfo.Software
		}
		err = tx.QueryRow(r.Context(), `INSERT INTO devices (org_id, client_id, name, public_key, key_fingerprint, device_info, software_version)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
			orgID, clientID, "Slingbag-"+fp[len(fp)-4:], []byte(pub), fp, info, software).Scan(&deviceID)
		if db.IsUniqueViolation(err) {
			// De sleutel hoort bij een actief apparaat van een andere organisatie.
			return httpx.Conflict("Deze slingbag is al gekoppeld. Ontkoppel hem eerst.")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(r.Context(), `UPDATE pairing_codes SET used_at = now(), device_id = $2 WHERE id = $1`, codeID, deviceID); err != nil {
			return err
		}
		return audit(r, tx, orgID, nil, &deviceID, "device.paired", deviceID, map[string]any{"client_id": clientID, "fingerprint": fp})
	})
	if err != nil {
		return err
	}
	httpx.Logger(r.Context()).Info("slingbag gekoppeld", "org_id", orgID, "device_id", deviceID)
	httpx.WriteJSON(w, http.StatusCreated, ClaimResult{DeviceID: deviceID, OrgID: orgID, ClientID: clientID,
		CloudKeys: a.d.PublicKeys(), APIBase: a.apiBase(r)})
	return nil
}

// tombstoneKey vervangt de publieke sleutel van een ontkoppeld apparaat door een waarde die bij
// geen enkele privésleutel hoort. Zo kan dezelfde slingbag met dezelfde sleutel opnieuw koppelen
// (ook bij een andere organisatie), terwijl het oude apparaat met zijn gebeurtenissen blijft
// bestaan. De vingerafdruk blijft staan voor de herkenning.
func tombstoneKey(r *http.Request, tx pgx.Tx, deviceID string, pub ed25519.PublicKey) error {
	sum := sha256.Sum256(bytes.Join([][]byte{[]byte("slingbag-ontkoppeld"), []byte(deviceID), pub}, []byte{0}))
	_, err := tx.Exec(r.Context(), `UPDATE devices SET public_key = $2 WHERE id = $1`, deviceID, sum[:])
	return err
}
