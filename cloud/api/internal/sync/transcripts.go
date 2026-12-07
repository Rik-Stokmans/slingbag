package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	stdsync "sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Opt-in transcripties. Standaard gaat er per hulpknopgesprek alleen een gestructureerde
// samenvatting naar de cloud. Een admin kan per cliënt transcripten_delen aanzetten; dan mag de
// slingbag ook de transcriptie van een gesprek sturen. Regels:
//
//   - De vlag wordt gecontroleerd op het moment van ontvangen; staat hij uit, dan 403.
//   - Alleen admin en begeleider kunnen transcripties lezen, en elke keer lezen (ook de lijst)
//     komt in het auditlog.
//   - Transcripties blijven hooguit transcript_bewaartermijn_dagen van de organisatie bewaard
//     (standaard 30, hooguit 90); daarna verwijdert de planner ze en zijn ze ook niet meer te lezen.
//   - De trendomgeving en AI-prompts gebruiken ze nooit. De database dwingt dat af: de tabel is
//     alleen leesbaar in een transactie die app.transcripts = '1' zet (transcriptTx), met de rol
//     admin, begeleider of apparaat.
//   - Niets van de inhoud komt in een log of foutmelding.

// Grenzen van een transcriptie.
const (
	MaxTranscriptBytes     = 128 << 10
	MaxTranscriptTurns     = 200
	MaxTranscriptTurnChars = 2000
)

// Rollen in een transcriptie.
var transcriptRoles = map[string]bool{"gebruiker": true, "assistent": true}

var conversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// TranscriptTurn is één beurt in een gesprek.
type TranscriptTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// TranscriptUpload is de body van PUT /v1/device/conversations/{conversationId}/transcript.
type TranscriptUpload struct {
	StartedAt  string           `json:"started_at"`
	SummarySeq *int64           `json:"summary_seq,omitempty"`
	Turns      []TranscriptTurn `json:"turns"`
}

func (u TranscriptUpload) validate() map[string]string {
	fields := map[string]string{}
	if _, err := time.Parse(time.RFC3339, u.StartedAt); err != nil {
		fields["started_at"] = "Gebruik een tijd met offset, bijvoorbeeld 2026-11-30T14:00:36+01:00."
	}
	if u.SummarySeq != nil && *u.SummarySeq < 1 {
		fields["summary_seq"] = "seq van de samenvatting is 1 of hoger."
	}
	if n := len(u.Turns); n < 1 || n > MaxTranscriptTurns {
		fields["turns"] = "Stuur 1 tot 200 beurten."
	}
	for _, t := range u.Turns {
		if !transcriptRoles[t.Role] {
			fields["turns"] = "Elke beurt heeft de rol gebruiker of assistent."
			break
		}
		if n := utf8.RuneCountInString(t.Text); n < 1 || n > MaxTranscriptTurnChars {
			fields["turns"] = "Elke beurt heeft 1 tot 2000 tekens tekst."
			break
		}
	}
	return fields
}

// transcriptTx voert fn uit in de scope van de identiteit, met app.transcripts = '1' zodat het
// beleid op conversation_transcripts rijen toelaat. Alleen de routes in dit bestand en de
// planner (via slingbag_purge_transcripts) komen bij de tabel.
func (s *Service) transcriptTx(r *http.Request, fn func(pgx.Tx) error) error {
	if s.d.DB == nil {
		return errNoDB
	}
	return db.WithOrgTx(r.Context(), s.d.DB, auth.MustFromContext(r.Context()).Scope(), func(tx pgx.Tx) error {
		if _, err := tx.Exec(r.Context(), `SELECT set_config('app.transcripts', '1', true)`); err != nil {
			return err
		}
		return fn(tx)
	})
}

// retentionFilter beperkt tot transcripties binnen de bewaartermijn van de organisatie.
const retentionFilter = `received_at >= now() - make_interval(days => (SELECT transcript_bewaartermijn_dagen FROM organisations WHERE id = app_current_org()))`

// uploadTranscript is PUT /v1/device/conversations/{conversationId}/transcript (apparaattoken).
// Idempotent: dezelfde conversation_id nog eens geeft 200 met het bestaande id.
func (s *Service) uploadTranscript(w http.ResponseWriter, r *http.Request) error {
	conversationID := r.PathValue("conversationId")
	if !conversationIDPattern.MatchString(conversationID) {
		return httpx.Validation(map[string]string{"conversationId": "Gebruik 1-64 letters, cijfers, - of _."})
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxTranscriptBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "De transcriptie is te groot (hooguit 128 KiB).")
		}
		return httpx.BadRequest("Het verzoek kon niet gelezen worden.")
	}
	var in TranscriptUpload
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.More() {
		// Geen details uit de parser: die kunnen een stuk van de inhoud bevatten.
		return httpx.BadRequest("De transcriptie is geen geldige JSON in de afgesproken vorm.")
	}
	if fields := in.validate(); len(fields) > 0 {
		return httpx.Validation(fields)
	}
	started, _ := time.Parse(time.RFC3339, in.StartedAt)
	turns, err := json.Marshal(in.Turns)
	if err != nil {
		return err
	}
	id := auth.MustFromContext(r.Context())
	var transcriptID string
	created := false
	err = s.transcriptTx(r, func(tx pgx.Tx) error {
		var clientID *string
		err := tx.QueryRow(r.Context(), `SELECT client_id::text FROM devices
			WHERE id = $1 AND revoked_at IS NULL FOR SHARE`, id.DeviceID).Scan(&clientID)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.Forbidden("Dit apparaat is ontkoppeld.")
		}
		if err != nil {
			return err
		}
		if clientID == nil {
			return httpx.Conflict("Dit apparaat hoort nog niet bij een cliënt.")
		}
		// De cliëntrij wordt gedeeld vergrendeld tot het einde van de transactie. Zet een admin
		// tegelijk transcripten_delen uit (of archiveert hij de cliënt), dan wacht een van beide op de
		// ander: of deze upload ziet de vlag al uit, of het uitzetten ziet deze transcriptie en
		// verwijdert hem. Zonder die vergrendeling kon een upload net na het verwijderen blijven staan.
		var enabled, archived bool
		err = tx.QueryRow(r.Context(), `SELECT transcripten_delen, archived_at IS NOT NULL FROM clients
			WHERE id = $1 FOR SHARE`, *clientID).Scan(&enabled, &archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.Conflict("Dit apparaat hoort nog niet bij een cliënt.")
		}
		if err != nil {
			return err
		}
		// Een gearchiveerde cliënt krijgt geen nieuwe gegevens meer, ook geen transcripties.
		if archived {
			return httpx.Forbidden("Deze cliënt is gearchiveerd. Er worden geen transcripties meer bewaard.")
		}
		// De vlag telt op het moment van ontvangen, niet toen het gesprek plaatsvond.
		if !enabled {
			return httpx.Forbidden("Transcripties delen staat voor deze cliënt uit. Alleen de samenvatting wordt bewaard.")
		}
		err = tx.QueryRow(r.Context(), `INSERT INTO conversation_transcripts (org_id, device_id, client_id, conversation_id,
				summary_seq, started_at, turns)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (device_id, conversation_id) DO NOTHING RETURNING id::text`,
			id.OrgID, id.DeviceID, *clientID, conversationID, in.SummarySeq, started, turns).Scan(&transcriptID)
		if errors.Is(err, pgx.ErrNoRows) {
			return tx.QueryRow(r.Context(), `SELECT id::text FROM conversation_transcripts WHERE device_id = $1 AND conversation_id = $2`,
				id.DeviceID, conversationID).Scan(&transcriptID)
		}
		if err != nil {
			return err
		}
		created = true
		return org.Audit(r.Context(), tx, "transcript.received", "conversation_transcript", transcriptID,
			map[string]any{"client_id": *clientID, "turns": len(in.Turns)})
	})
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	httpx.WriteJSON(w, status, map[string]string{"id": transcriptID})
	return nil
}

// TranscriptSummary is een transcriptie in de lijst (zonder inhoud).
type TranscriptSummary struct {
	ID             string    `json:"id"`
	ClientID       string    `json:"client_id"`
	DeviceID       string    `json:"device_id"`
	ConversationID string    `json:"conversation_id"`
	SummarySeq     *int64    `json:"summary_seq"`
	StartedAt      time.Time `json:"started_at"`
	ReceivedAt     time.Time `json:"received_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Turns          int       `json:"turns"`
}

// Transcript is één transcriptie met inhoud.
type Transcript struct {
	TranscriptSummary
	Content []TranscriptTurn `json:"content"`
}

const transcriptColumns = `t.id::text, t.client_id::text, t.device_id::text, t.conversation_id, t.summary_seq, t.started_at,
	t.received_at, t.received_at + make_interval(days => o.transcript_bewaartermijn_dagen), jsonb_array_length(t.turns)`

func scanTranscriptSummary(row pgx.Row, extra ...any) (TranscriptSummary, error) {
	var t TranscriptSummary
	dest := append([]any{&t.ID, &t.ClientID, &t.DeviceID, &t.ConversationID, &t.SummarySeq, &t.StartedAt,
		&t.ReceivedAt, &t.ExpiresAt, &t.Turns}, extra...)
	err := row.Scan(dest...)
	return t, err
}

// listTranscripts is GET /v1/clients/{clientId}/transcripts (admin en begeleider; auditregel).
func (s *Service) listTranscripts(w http.ResponseWriter, r *http.Request) error {
	clientID, err := pathUUID(r, "clientId", errClientNotFound)
	if err != nil {
		return err
	}
	limit, err := limitParam(r)
	if err != nil {
		return err
	}
	items := []TranscriptSummary{}
	var enabled bool
	err = s.transcriptTx(r, func(tx pgx.Tx) error {
		if err := tx.QueryRow(r.Context(), `SELECT transcripten_delen FROM clients WHERE id = $1`, clientID).Scan(&enabled); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return errClientNotFound
			}
			return err
		}
		rows, err := tx.Query(r.Context(), `SELECT `+transcriptColumns+`
			FROM conversation_transcripts t JOIN organisations o ON o.id = t.org_id
			WHERE t.client_id = $1 AND t.`+retentionFilter+`
			ORDER BY t.started_at DESC, t.id DESC LIMIT $2`, clientID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTranscriptSummary(rows)
			if err != nil {
				return err
			}
			items = append(items, t)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		return org.Audit(r.Context(), tx, "transcript.listed", "client", clientID, map[string]any{"count": len(items)})
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "transcripten_delen": enabled})
	return nil
}

// getTranscript is GET /v1/transcripts/{transcriptId} (admin en begeleider; auditregel bij elk lezen).
func (s *Service) getTranscript(w http.ResponseWriter, r *http.Request) error {
	notFound := httpx.NotFound("Deze transcriptie bestaat niet (meer).")
	id, err := pathUUID(r, "transcriptId", notFound)
	if err != nil {
		return err
	}
	var out Transcript
	err = s.transcriptTx(r, func(tx pgx.Tx) error {
		var turns []byte
		t, err := scanTranscriptSummary(tx.QueryRow(r.Context(), `SELECT `+transcriptColumns+`, t.turns
			FROM conversation_transcripts t JOIN organisations o ON o.id = t.org_id
			WHERE t.id = $1 AND t.`+retentionFilter, id), &turns)
		if errors.Is(err, pgx.ErrNoRows) {
			return notFound
		}
		if err != nil {
			return err
		}
		out.TranscriptSummary = t
		if err := json.Unmarshal(turns, &out.Content); err != nil {
			return err
		}
		return org.Audit(r.Context(), tx, "transcript.viewed", "conversation_transcript", id, map[string]any{"client_id": t.ClientID})
	})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// --- bewaartermijn ------------------------------------------------------------------------------

// PurgeInterval is hoe vaak de planner verlopen transcripties verwijdert.
const PurgeInterval = time.Hour

// PurgeTranscripts verwijdert alle transcripties die ouder zijn dan de bewaartermijn van hun
// organisatie en geeft het aantal terug.
func PurgeTranscripts(ctx context.Context, pool db.Beginner) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT slingbag_purge_transcripts()`).Scan(&n)
	})
	return n, err
}

var (
	purgeMu      stdsync.Mutex
	purgeCancels = map[*app.Deps]context.CancelFunc{}
)

// startPurge start de planner die verlopen transcripties verwijdert (niet zonder database en
// niet in API_ENV=test; tests roepen PurgeTranscripts zelf aan). Release stopt hem.
func (s *Service) startPurge(d *app.Deps) {
	if d.DB == nil || d.Config.Env == config.EnvTest {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	purgeMu.Lock()
	if old := purgeCancels[d]; old != nil {
		old()
	}
	purgeCancels[d] = cancel
	purgeMu.Unlock()
	log := d.Log
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			n, err := PurgeTranscripts(ctx, d.DB)
			switch {
			case err != nil && ctx.Err() == nil && log != nil:
				log.Error("verlopen transcripties verwijderen mislukt", "fout", err)
			case n > 0 && log != nil:
				log.Info("verlopen transcripties verwijderd", "aantal", n)
			}
			timer.Reset(PurgeInterval)
		}
	}()
}

func stopPurge(d *app.Deps) {
	purgeMu.Lock()
	cancel := purgeCancels[d]
	delete(purgeCancels, d)
	purgeMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
