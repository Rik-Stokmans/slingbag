package devices

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// ChallengeTTL is de geldigheid van een uitdaging (docs/protocol.md, 4).
const ChallengeTTL = 60 * time.Second

type challengeRequest struct {
	DeviceID string `json:"device_id"`
}

// challenge geeft een ondertekende uitdaging, ook voor onbekende apparaten (geen informatielek).
func (a *api) challenge(w http.ResponseWriter, r *http.Request) error {
	if err := a.rateLimited(w, r, a.auths); err != nil {
		return err
	}
	var req challengeRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if !uuidPattern.MatchString(req.DeviceID) {
		return httpx.Validation(map[string]string{"device_id": "Ongeldig apparaat-id."})
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	c, err := a.d.Signer.SignChallenge(signing.Challenge{DeviceID: req.DeviceID, Nonce: signing.B64.EncodeToString(nonce),
		ExpiresAt: signing.FormatTime(a.d.Now().Add(ChallengeTTL))})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, c)
	return nil
}

// TokenResponse is DeviceToken uit het contract.
type TokenResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

var errBadResponse = httpx.Unauthorized("De uitdaging is ongeldig of verlopen. Vraag een nieuwe uitdaging aan.")

// useNonce onthoudt een gebruikte uitdaging tot ze verloopt; false als ze al gebruikt is.
func (a *api) useNonce(nonce string, until time.Time) bool {
	a.nonceMu.Lock()
	defer a.nonceMu.Unlock()
	now := a.d.Now()
	for n, exp := range a.nonces {
		if now.After(exp) {
			delete(a.nonces, n)
		}
	}
	if _, used := a.nonces[nonce]; used {
		return false
	}
	a.nonces[nonce] = until
	return true
}

func (a *api) token(w http.ResponseWriter, r *http.Request) error {
	if err := a.rateLimited(w, r, a.auths); err != nil {
		return err
	}
	if a.d.DB == nil {
		return errNoDB
	}
	var resp signing.ChallengeResponse
	if err := httpx.DecodeJSON(w, r, &resp); err != nil {
		return err
	}
	if !uuidPattern.MatchString(resp.Challenge.DeviceID) {
		return errBadResponse
	}
	var orgID string
	var clientID *string
	var pub []byte
	var revoked bool
	err := a.d.DB.QueryRow(r.Context(), `SELECT org_id::text, client_id::text, public_key, revoked FROM slingbag_device_lookup($1::uuid)`,
		resp.Challenge.DeviceID).Scan(&orgID, &clientID, &pub, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return errBadResponse
	}
	if err != nil {
		return err
	}
	if revoked {
		return httpx.Forbidden("Dit apparaat is ontkoppeld.")
	}
	now := a.d.Now()
	if err := signing.VerifyChallengeResponse(a.d.Keys, ed25519.PublicKey(pub), resp, now); err != nil {
		return errBadResponse
	}
	exp, _ := signing.ParseTime(resp.Challenge.ExpiresAt)
	if !a.useNonce(resp.Challenge.Nonce, exp) {
		return errBadResponse
	}
	iat := now.UTC().Truncate(time.Second)
	expires := iat.Add(a.d.Config.DeviceTokenTTL)
	claims := signing.DeviceClaims{DeviceID: resp.Challenge.DeviceID, OrgID: orgID,
		IssuedAt: signing.FormatTime(iat), Expires: signing.FormatTime(expires)}
	if clientID != nil {
		claims.ClientID = *clientID
	}
	tok, err := a.d.Signer.IssueDeviceToken(claims)
	if err != nil {
		return err
	}
	_ = db.WithDeviceTx(r.Context(), a.d.DB, orgID, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `UPDATE devices SET last_seen_at = now(), last_seen_via = 'direct' WHERE id = $1`, claims.DeviceID)
		return err
	})
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, TokenResponse{Token: tok, ExpiresAt: expires})
	return nil
}
