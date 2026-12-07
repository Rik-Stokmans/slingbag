package sync

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// RelayTokenTTL is de geldigheid van een relaytoken voor het logboek (docs/protocol.md, 8.5).
const RelayTokenTTL = 5 * time.Minute

// Register zet de routes van dit pakket op mux.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := For(d)
	servicesMu.Lock()
	current = s
	servicesMu.Unlock()

	// Apparaat
	mux.Handle("GET /v1/device/settings", d.Device(s.deviceSettings))
	mux.Handle("POST /v1/device/settings/ack", d.Device(s.deviceAck))
	mux.Handle("POST /v1/device/events", d.Device(s.deviceEvents))
	// Medewerkers
	mux.Handle("GET /v1/clients/{clientId}/settings-preview", d.Staff(s.preview))
	mux.Handle("GET /v1/devices/{deviceId}/settings", d.Staff(s.listPackages))
	mux.Handle("POST /v1/devices/{deviceId}/settings", d.Writer(s.publish))
	mux.Handle("GET /v1/devices/{deviceId}/settings/latest", d.Staff(s.latest))
	mux.Handle("GET /v1/devices/{deviceId}/events", d.Staff(s.listEvents))
	mux.Handle("GET /v1/clients/{clientId}/conversations", d.Staff(s.listConversations))
	// Relay via de telefoon: alleen admin en begeleider mogen iets via bluetooth doorgeven of
	// het logboek uitlezen (relaytoken).
	mux.Handle("POST /v1/devices/{deviceId}/relay-token", d.Writer(s.relayToken))
	mux.Handle("POST /v1/relay/devices/{deviceId}/events", d.Writer(s.relayEvents))
	mux.Handle("POST /v1/relay/devices/{deviceId}/settings-ack", d.Writer(s.relayAck))
	// Opt-in transcripties
	mux.Handle("PUT /v1/device/conversations/{conversationId}/transcript", d.Device(s.uploadTranscript))
	mux.Handle("GET /v1/clients/{clientId}/transcripts", d.Writer(s.listTranscripts))
	mux.Handle("GET /v1/transcripts/{transcriptId}", d.Writer(s.getTranscript))
	s.startPurge(d)
}

var (
	errDeviceNotFound = httpx.NotFound("Dit apparaat bestaat niet.")
	errClientNotFound = httpx.NotFound("Deze cliënt bestaat niet.")
	errNoDB           = httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
)

func (s *Service) tx(r *http.Request, fn func(pgx.Tx) error) error {
	if s.d.DB == nil {
		return errNoDB
	}
	return db.WithOrgTx(r.Context(), s.d.DB, auth.MustFromContext(r.Context()).Scope(), fn)
}

func pathUUID(r *http.Request, name string, notFound error) (string, error) {
	id := r.PathValue(name)
	if !uuidPattern.MatchString(id) {
		return "", notFound
	}
	return id, nil
}

// packageError zet een fout van ensure/Refresh om in een antwoord.
func packageError(err error) error {
	var pe *PayloadError
	switch {
	case errors.As(err, &pe):
		e := httpx.Validation(map[string]string{"payload": strings.Join(pe.Errors, " ")})
		e.Message = "De instellingen van deze cliënt zijn nog niet compleet; er is geen pakket gemaakt."
		e.Details["errors"] = pe.Errors
		return e
	case errors.Is(err, ErrDeviceNotFound):
		return errDeviceNotFound
	case errors.Is(err, ErrDeviceRevoked):
		return httpx.Conflict("Dit apparaat is ontkoppeld.")
	case errors.Is(err, ErrNoClient):
		return httpx.Conflict("Dit apparaat hoort nog niet bij een cliënt.")
	}
	return err
}

// --- apparaat ----------------------------------------------------------------------------------

// knownVersion leest de versie die het apparaat al heeft uit known_version of If-None-Match
// ("v42", "42" of W/"v42"). Het hoogste getal telt.
func knownVersion(r *http.Request) (int64, bool, error) {
	var known int64
	conditional := false
	if v := r.URL.Query().Get("known_version"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			return 0, false, httpx.Validation(map[string]string{"known_version": "Geef een geheel getal van 0 of hoger."})
		}
		known = n
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" {
		for _, tag := range strings.Split(inm, ",") {
			tag = strings.Trim(strings.TrimPrefix(strings.TrimSpace(tag), "W/"), `"`)
			if n, err := strconv.ParseInt(strings.TrimPrefix(tag, "v"), 10, 64); err == nil && n >= 0 {
				conditional = true
				known = max(known, n)
			}
		}
	}
	return known, conditional, nil
}

func etag(version int64) string { return fmt.Sprintf(`"v%d"`, version) }

func writePackage(w http.ResponseWriter, p StoredPackage) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("ETag", etag(p.Version))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(p.Package)
}

// currentPackage werkt het pakket bij en geeft het nieuwste. Kan er (nog) geen geldig pakket
// gemaakt worden, dan blijft het laatst uitgegeven pakket gelden.
func (s *Service) currentPackage(r *http.Request, scope db.Scope, deviceID string) (StoredPackage, error) {
	pkg, _, err := s.Refresh(r.Context(), scope, deviceID, nil)
	if err == nil {
		return pkg, nil
	}
	if !errors.Is(err, ErrInvalidPayload) && !errors.Is(err, ErrNoClient) {
		return pkg, err
	}
	httpx.Logger(r.Context()).Warn("geen nieuw instellingenpakket mogelijk", "device_id", deviceID, "reden", err.Error())
	err2 := db.WithOrgTx(r.Context(), s.d.DB, scope, func(tx pgx.Tx) error {
		var e error
		pkg, e = latestPackage(r.Context(), tx, deviceID)
		return e
	})
	if errors.Is(err2, pgx.ErrNoRows) {
		return pkg, err
	}
	return pkg, err2
}

func (s *Service) deviceSettings(w http.ResponseWriter, r *http.Request) error {
	if s.d.DB == nil {
		return errNoDB
	}
	id := auth.MustFromContext(r.Context())
	known, conditional, err := knownVersion(r)
	if err != nil {
		return err
	}
	pkg, err := s.currentPackage(r, id.Scope(), id.DeviceID)
	noPackage := errors.Is(err, ErrInvalidPayload) || errors.Is(err, ErrNoClient)
	if err != nil && !noPackage {
		return packageError(err)
	}
	_ = db.WithDeviceTx(r.Context(), s.d.DB, id.OrgID, func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `UPDATE devices SET last_seen_at = now(), last_seen_via = 'direct' WHERE id = $1`, id.DeviceID)
		return err
	})
	if noPackage || pkg.Version <= known {
		if conditional && !noPackage {
			w.Header().Set("ETag", etag(pkg.Version))
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	writePackage(w, pkg)
	return nil
}

// SettingsAck is de melding dat een pakket is toegepast of geweigerd.
type SettingsAck struct {
	Version int64    `json:"version"`
	Result  string   `json:"result"`
	Errors  []string `json:"errors,omitempty"`
}

func (a SettingsAck) validate() error {
	fields := map[string]string{}
	if a.Version < 1 {
		fields["version"] = "Geef de versie van het pakket."
	}
	if a.Result != "toegepast" && a.Result != "geweigerd" {
		fields["result"] = "Kies toegepast of geweigerd."
	}
	if len(a.Errors) > 20 {
		fields["errors"] = "Hooguit 20 meldingen."
	}
	for _, e := range a.Errors {
		if tooLong(e, 300) {
			fields["errors"] = "Elke melding hooguit 300 tekens."
		}
	}
	if len(fields) > 0 {
		return httpx.Validation(fields)
	}
	return nil
}

func storeAck(r *http.Request, tx pgx.Tx, deviceID string, a SettingsAck, via string) error {
	var tag interface{ RowsAffected() int64 }
	var err error
	if a.Result == "toegepast" {
		tag, err = tx.Exec(r.Context(), `UPDATE settings_packages SET acknowledged_at = coalesce(acknowledged_at, now()),
			rejected_reason = NULL WHERE device_id = $1 AND version = $2`, deviceID, a.Version)
	} else {
		reason := strings.Join(a.Errors, "; ")
		if reason == "" {
			reason = "geweigerd zonder reden"
		}
		tag, err = tx.Exec(r.Context(), `UPDATE settings_packages SET rejected_reason = $3 WHERE device_id = $1 AND version = $2`,
			deviceID, a.Version, reason)
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.NotFound("Dit pakket bestaat niet.")
	}
	if a.Result == "toegepast" {
		if _, err := tx.Exec(r.Context(), `UPDATE devices SET applied_version = greatest(applied_version, $2),
			last_seen_at = now(), last_seen_via = $3 WHERE id = $1`, deviceID, a.Version, via); err != nil {
			return err
		}
	} else if _, err := tx.Exec(r.Context(), `UPDATE devices SET last_seen_at = now(), last_seen_via = $2 WHERE id = $1`, deviceID, via); err != nil {
		return err
	}
	return nil
}

// deviceAck is POST /v1/device/settings/ack: een door het apparaat ondertekend rapport
// settings_result (docs/protocol.md 7.4), ook als het rechtstreeks komt.
func (s *Service) deviceAck(w http.ResponseWriter, r *http.Request) error {
	raw, err := readReport(w, r)
	if err != nil {
		return err
	}
	id := auth.MustFromContext(r.Context())
	err = s.tx(r, func(tx pgx.Tx) error {
		rep, err := verifyReport(r, tx, id.DeviceID, raw, signing.ReportSettingsResult, httpx.Forbidden("Dit apparaat is ontkoppeld."))
		if err != nil {
			return err
		}
		a, err := ackFromReport(rep)
		if err != nil {
			return err
		}
		return storeAck(r, tx, id.DeviceID, a, "direct")
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func readBatch(w http.ResponseWriter, r *http.Request) ([]byte, EventBatch, error) {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return nil, EventBatch{}, httpx.NewError(http.StatusUnsupportedMediaType, httpx.CodeBadRequest, "Stuur de gegevens als JSON.")
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBatchBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, EventBatch{}, httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge,
				"De batch is te groot (hooguit 256 KiB).")
		}
		return nil, EventBatch{}, httpx.BadRequest("Het verzoek kon niet gelezen worden.")
	}
	b, err := ParseBatch(raw)
	if err != nil {
		return nil, b, httpx.Validation(map[string]string{"batch": "Ongeldige batch: " + err.Error()})
	}
	if len(b.Events) > MaxBatchEvents {
		return nil, b, httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge,
			fmt.Sprintf("Stuur hooguit %d gebeurtenissen per keer.", MaxBatchEvents))
	}
	if fields := b.Validate(); len(fields) > 0 {
		return nil, b, httpx.Validation(fields)
	}
	return raw, b, nil
}

func devicePublicKey(r *http.Request, tx pgx.Tx, deviceID string) (ed25519.PublicKey, bool, error) {
	var pub []byte
	var revoked bool
	err := tx.QueryRow(r.Context(), `SELECT public_key, revoked_at IS NOT NULL FROM devices WHERE id = $1`, deviceID).Scan(&pub, &revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, errDeviceNotFound
	}
	return ed25519.PublicKey(pub), revoked, err
}

func (s *Service) deviceEvents(w http.ResponseWriter, r *http.Request) error {
	raw, b, err := readBatch(w, r)
	if err != nil {
		return err
	}
	id := auth.MustFromContext(r.Context())
	if b.DeviceID != id.DeviceID {
		return httpx.Forbidden("Deze batch is van een ander apparaat.")
	}
	var res BatchResult
	err = s.tx(r, func(tx pgx.Tx) error {
		if b.Signature != "" {
			pub, _, err := devicePublicKey(r, tx, id.DeviceID)
			if err != nil {
				return err
			}
			if signing.VerifyEventBatch(pub, raw) != nil {
				return httpx.BadRequest("De handtekening van de batch klopt niet.")
			}
		}
		var err error
		res, err = ingest(r.Context(), tx, id.OrgID, id.DeviceID, b, "direct")
		return err
	})
	if err != nil {
		return err
	}
	return s.writeBatchResult(w, id.DeviceID, res)
}

// writeBatchResult ondertekent de ack_seq (domein slingbag/event-ack/v1) en schrijft het antwoord.
// Via de telefoon geeft die de bevestiging ongewijzigd aan de Pi; een telefoon kan geen hogere
// ack_seq verzinnen zonder dat de handtekening breekt.
func (s *Service) writeBatchResult(w http.ResponseWriter, deviceID string, res BatchResult) error {
	ack, err := s.d.Signer.SignEventAck(signing.EventAck{DeviceID: deviceID, AckSeq: res.AckSeq,
		TS: signing.FormatTime(s.d.Now())})
	if err != nil {
		return err
	}
	res.Ack = ack
	httpx.WriteJSON(w, http.StatusOK, res)
	return nil
}

// --- relay via de telefoon ------------------------------------------------------------------

func (s *Service) relayEvents(w http.ResponseWriter, r *http.Request) error {
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	raw, b, err := readBatch(w, r)
	if err != nil {
		return err
	}
	if b.Signature == "" {
		return httpx.BadRequest("Een doorgegeven batch moet door het apparaat ondertekend zijn.")
	}
	if b.DeviceID != deviceID {
		return httpx.BadRequest("De batch is van een ander apparaat.")
	}
	id := auth.MustFromContext(r.Context())
	var res BatchResult
	err = s.tx(r, func(tx pgx.Tx) error {
		pub, revoked, err := devicePublicKey(r, tx, deviceID)
		if err != nil {
			return err
		}
		if revoked {
			return httpx.Conflict("Dit apparaat is ontkoppeld.")
		}
		if signing.VerifyEventBatch(pub, raw) != nil {
			return httpx.BadRequest("De handtekening van de batch klopt niet.")
		}
		res, err = ingest(r.Context(), tx, id.OrgID, deviceID, b, "relay")
		return err
	})
	if err != nil {
		return err
	}
	return s.writeBatchResult(w, deviceID, res)
}

func (s *Service) relayAck(w http.ResponseWriter, r *http.Request) error {
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	raw, err := readReport(w, r)
	if err != nil {
		return err
	}
	err = s.tx(r, func(tx pgx.Tx) error {
		rep, err := verifyReport(r, tx, deviceID, raw, signing.ReportSettingsResult, httpx.Conflict("Dit apparaat is ontkoppeld."))
		if err != nil {
			return err
		}
		a, err := ackFromReport(rep)
		if err != nil {
			return err
		}
		return storeAck(r, tx, deviceID, a, "relay")
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) relayToken(w http.ResponseWriter, r *http.Request) error {
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	err = s.tx(r, func(tx pgx.Tx) error {
		_, revoked, err := devicePublicKey(r, tx, deviceID)
		if err != nil {
			return err
		}
		if revoked {
			return httpx.Forbidden("Dit apparaat is ontkoppeld.")
		}
		return nil
	})
	if err != nil {
		return err
	}
	now := s.d.Now().UTC().Truncate(time.Second)
	tok, err := s.d.Signer.SignRelayToken(signing.RelayToken{DeviceID: deviceID, Scope: []string{"log"},
		IssuedAt: signing.FormatTime(now), ExpiresAt: signing.FormatTime(now.Add(RelayTokenTTL))})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusCreated, tok)
	return nil
}

// --- medewerkers: pakketten ----------------------------------------------------------------

func (s *Service) preview(w http.ResponseWriter, r *http.Request) error {
	clientID, err := pathUUID(r, "clientId", errClientNotFound)
	if err != nil {
		return err
	}
	var (
		p        Payload
		problems []string
	)
	err = s.tx(r, func(tx pgx.Tx) error {
		var err error
		p, problems, err = BuildPayload(r.Context(), tx, clientID)
		return err
	})
	if errors.Is(err, ErrClientNotFound) {
		return errClientNotFound
	}
	if err != nil {
		return err
	}
	canonical, err := p.Canonical()
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"payload": json.RawMessage(canonical), "errors": problems})
	return nil
}

func (s *Service) publish(w http.ResponseWriter, r *http.Request) error {
	if s.d.DB == nil {
		return errNoDB
	}
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	id := auth.MustFromContext(r.Context())
	var by *string
	if id.UserID != "" {
		by = &id.UserID
	}
	pkg, created, err := s.Refresh(r.Context(), id.Scope(), deviceID, by)
	if err != nil {
		return packageError(err)
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, pkg.Summary())
	return nil
}

func (s *Service) latest(w http.ResponseWriter, r *http.Request) error {
	if s.d.DB == nil {
		return errNoDB
	}
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	pkg, err := s.currentPackage(r, auth.MustFromContext(r.Context()).Scope(), deviceID)
	if err != nil {
		if errors.Is(err, ErrInvalidPayload) || errors.Is(err, ErrNoClient) {
			e := packageError(err)
			var he *httpx.Error
			if errors.As(e, &he) {
				he.Status, he.Code = http.StatusNotFound, httpx.CodeNotFound
			}
			return e
		}
		return packageError(err)
	}
	writePackage(w, pkg)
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

func (s *Service) listPackages(w http.ResponseWriter, r *http.Request) error {
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	items := []Summary{}
	err = s.tx(r, func(tx pgx.Tx) error {
		if _, _, err := devicePublicKey(r, tx, deviceID); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT `+packageColumns+` FROM settings_packages WHERE device_id = $1
			ORDER BY version DESC LIMIT $2`, deviceID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanPackage(rows)
			if err != nil {
				return err
			}
			items = append(items, p.Summary())
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// --- medewerkers: gebeurtenissen en gesprekken ------------------------------------------------

func timeParam(r *http.Request, name string) (*time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, httpx.Validation(map[string]string{name: "Gebruik een tijd in RFC 3339, bijvoorbeeld 2026-11-30T00:00:00+01:00."})
	}
	return &t, nil
}

// StoredEvent is een gebeurtenis zoals medewerkers hem zien.
type StoredEvent struct {
	Event
	DeviceID   string    `json:"device_id"`
	ClientID   *string   `json:"client_id"`
	ReceivedAt time.Time `json:"received_at"`
	Via        string    `json:"via"`
}

func (s *Service) listEvents(w http.ResponseWriter, r *http.Request) error {
	deviceID, err := pathUUID(r, "deviceId", errDeviceNotFound)
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	from, err := timeParam(r, "from")
	if err != nil {
		return err
	}
	to, err := timeParam(r, "to")
	if err != nil {
		return err
	}
	var cursor *int64
	if c := r.URL.Query().Get("cursor"); c != "" {
		n, err := strconv.ParseInt(c, 10, 64)
		if err != nil || n < 1 {
			return httpx.Validation(map[string]string{"cursor": "Ongeldige cursor."})
		}
		cursor = &n
	}
	var typ *string
	if t := r.URL.Query().Get("type"); t != "" {
		typ = &t
	}
	items := []StoredEvent{}
	var next *string
	err = s.tx(r, func(tx pgx.Tx) error {
		if _, _, err := devicePublicKey(r, tx, deviceID); err != nil {
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT e.seq, e.ts, e.type, e.session, e.state, e.activity, e.step, e.detail,
				e.device_id::text, e.client_id::text, e.received_at, e.via,
				cs.category, cs.outcome, cs.urgent, cs.turns, cs.misunderstandings, cs.duration_s, cs.started_at, cs.summary,
				hr.category, hr.reason, hr.urgent, hr.outcome, hr.requested_at
			FROM device_events e
			LEFT JOIN conversation_summaries cs ON cs.device_id = e.device_id AND cs.seq = e.seq
			LEFT JOIN help_requests hr ON hr.device_id = e.device_id AND hr.seq = e.seq
			WHERE e.device_id = $1 AND ($2::timestamptz IS NULL OR e.ts >= $2) AND ($3::timestamptz IS NULL OR e.ts < $3)
				AND ($4::bigint IS NULL OR e.seq < $4) AND ($5::text IS NULL OR e.type = $5)
			ORDER BY e.seq DESC LIMIT $6`, deviceID, from, to, cursor, typ, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e StoredEvent
			var ts time.Time
			var cat, out, text *string
			var urgent *bool
			var turns, mis, dur *int
			var started *time.Time
			var hCat, hReason, hOutcome *string
			var hUrgent *bool
			var hAt *time.Time
			if err := rows.Scan(&e.Seq, &ts, &e.Type, &e.Session, &e.State, &e.Activity, &e.Step, &e.Detail,
				&e.DeviceID, &e.ClientID, &e.ReceivedAt, &e.Via, &cat, &out, &urgent, &turns, &mis, &dur, &started, &text,
				&hCat, &hReason, &hUrgent, &hOutcome, &hAt); err != nil {
				return err
			}
			if hCat != nil {
				e.HelpRequest = &HelpRequest{Category: *hCat, Reason: *hReason, Urgent: *hUrgent, Outcome: hOutcome,
					RequestedAt: hAt.Format(time.RFC3339)}
			}
			e.TS = ts.Format(time.RFC3339)
			if cat != nil {
				e.Summary = &ConversationSummary{Category: *cat, Outcome: *out, Urgent: *urgent, Turns: *turns,
					Misunderstandings: *mis, DurationS: *dur, StartedAt: started.Format(time.RFC3339), Text: *text}
			}
			items = append(items, e)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	if len(items) > limit {
		items = items[:limit]
		c := strconv.FormatInt(items[limit-1].Seq, 10)
		next = &c
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
	return nil
}

// StoredSummary is StoredConversationSummary uit het contract.
type StoredSummary struct {
	ConversationSummary
	ID       string  `json:"id"`
	DeviceID string  `json:"device_id"`
	ClientID *string `json:"client_id"`
	Seq      int64   `json:"seq"`
}

func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(t.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodeCursor(c string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", err
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok || !uuidPattern.MatchString(id) {
		return time.Time{}, "", errors.New("cursor")
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	return t, id, err
}

func (s *Service) listConversations(w http.ResponseWriter, r *http.Request) error {
	clientID, err := pathUUID(r, "clientId", errClientNotFound)
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	from, err := timeParam(r, "from")
	if err != nil {
		return err
	}
	to, err := timeParam(r, "to")
	if err != nil {
		return err
	}
	var curTime *time.Time
	var curID *string
	if c := r.URL.Query().Get("cursor"); c != "" {
		t, id, err := decodeCursor(c)
		if err != nil {
			return httpx.Validation(map[string]string{"cursor": "Ongeldige cursor."})
		}
		curTime, curID = &t, &id
	}
	items := []StoredSummary{}
	var startedAts []time.Time
	err = s.tx(r, func(tx pgx.Tx) error {
		var x int
		if err := tx.QueryRow(r.Context(), `SELECT 1 FROM clients WHERE id = $1`, clientID).Scan(&x); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errClientNotFound
			}
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT id::text, device_id::text, client_id::text, seq, started_at, duration_s,
				category, outcome, urgent, turns, misunderstandings, summary
			FROM conversation_summaries
			WHERE client_id = $1 AND ($2::timestamptz IS NULL OR started_at >= $2) AND ($3::timestamptz IS NULL OR started_at < $3)
				AND ($4::timestamptz IS NULL OR (started_at, id) < ($4, $5::uuid))
			ORDER BY started_at DESC, id DESC LIMIT $6`, clientID, from, to, curTime, curID, limit+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c StoredSummary
			var started time.Time
			if err := rows.Scan(&c.ID, &c.DeviceID, &c.ClientID, &c.Seq, &started, &c.DurationS, &c.Category, &c.Outcome,
				&c.Urgent, &c.Turns, &c.Misunderstandings, &c.Text); err != nil {
				return err
			}
			c.StartedAt = started.Format(time.RFC3339)
			items = append(items, c)
			startedAts = append(startedAts, started)
		}
		return rows.Err()
	})
	if err != nil {
		return err
	}
	var next *string
	if len(items) > limit {
		items = items[:limit]
		c := encodeCursor(startedAts[limit-1], items[limit-1].ID)
		next = &c
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
	return nil
}
