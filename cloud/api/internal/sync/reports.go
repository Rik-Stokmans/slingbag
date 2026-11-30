package sync

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// MaxReportBytes is de grootste toegestane body van een apparaatrapport (zoals een
// bluetooth-bericht buiten de instellingen, docs/protocol.md 8.3).
const MaxReportBytes = 16 << 10

// readReport leest de body van een route die een ondertekend apparaatrapport verwacht. Het
// rapport mag los komen of in een envelop {"report": {…}} (zie signing.UnwrapReport).
func readReport(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return nil, httpx.NewError(http.StatusUnsupportedMediaType, httpx.CodeBadRequest, "Stuur de gegevens als JSON.")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxReportBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "Het rapport is te groot (hooguit 16 KiB).")
		}
		return nil, httpx.BadRequest("Het verzoek kon niet gelezen worden.")
	}
	return signing.UnwrapReport(raw), nil
}

// errUnsignedReport: het rapport ontbreekt, is onjuist opgebouwd of de handtekening klopt niet.
func errUnsignedReport() *httpx.Error {
	return httpx.BadRequest("Dit rapport moet door de slingbag ondertekend zijn (domein slingbag/device-report/v1) en de handtekening moet kloppen.")
}

// verifyReport zoekt het apparaat op (onder RLS, dus alleen in de eigen organisatie), weigert
// een ontkoppeld apparaat en controleert de handtekening van het rapport met de sleutel van
// het apparaat. revokedErr is de fout bij een ontkoppeld apparaat.
func verifyReport(r *http.Request, tx pgx.Tx, deviceID string, raw []byte, kind string, revokedErr error) (signing.DeviceReport, error) {
	pub, revoked, err := devicePublicKey(r, tx, deviceID)
	if err != nil {
		return signing.DeviceReport{}, err
	}
	if revoked {
		return signing.DeviceReport{}, revokedErr
	}
	rep, err := signing.VerifyDeviceReport(pub, raw, deviceID, kind)
	if err != nil {
		return rep, errUnsignedReport()
	}
	return rep, nil
}

// ackFromReport leest de bevestiging van een pakket uit de body van een rapport settings_result.
func ackFromReport(rep signing.DeviceReport) (SettingsAck, error) {
	var a SettingsAck
	if err := json.Unmarshal(rep.Body, &a); err != nil {
		return a, httpx.Validation(map[string]string{"body": "De bevestiging is ongeldig."})
	}
	return a, a.validate()
}
