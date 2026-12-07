package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Grenzen van een gebeurtenissenbatch (docs/protocol.md, 6.2).
const (
	MaxBatchEvents = 500
	MaxBatchBytes  = 256 << 10
)

// TypeSummary is het gebeurtenistype van een gesprekssamenvatting.
const TypeSummary = "gesprek_samenvatting"

// TypeHelpRequest is het gebeurtenistype van een hulpvraag (docs/protocol.md 6.5).
const TypeHelpRequest = "hulpvraag"

// MaxHelpReason is de langste reden van een hulpvraag.
const MaxHelpReason = 200

var (
	typePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

	// SummaryCategories en SummaryOutcomes volgen docs/protocol.md 6.4.
	SummaryCategories = []string{"activiteit", "orientatie", "herinnering", "gezelschap", "praktisch", "gezondheid",
		"onrust", "begeleider", "technisch", "overig"}
	SummaryOutcomes = []string{"opgelost", "activiteit_gestart", "begeleider_ingeschakeld", "doorverwezen_noodplan",
		"afgebroken", "niet_begrepen", "technische_fout"}

	// HelpRequestOutcomes volgen docs/protocol.md 6.5 (null = onbekend).
	HelpRequestOutcomes = []string{"begeleider_gemeld", "bericht_klaargezet"}
)

// Summary is de gestructureerde samenvatting van één hulpknopgesprek. Er zijn bewust geen
// velden voor een transcriptie; onbekende velden worden geweigerd.
type ConversationSummary struct {
	Category          string `json:"category"`
	Outcome           string `json:"outcome"`
	Urgent            bool   `json:"urgent"`
	Turns             int    `json:"turns"`
	Misunderstandings int    `json:"misunderstandings"`
	DurationS         int    `json:"duration_s"`
	StartedAt         string `json:"started_at"`
	Text              string `json:"text"`
}

// HelpRequest is een hulpvraag: het moment waarop de hulpknop een mens inschakelde. Alleen een
// categorie, een korte reden zonder namen, spoed, de uitkomst en het tijdstip; onbekende velden
// worden geweigerd.
type HelpRequest struct {
	Category    string  `json:"category"`
	Reason      string  `json:"reason"`
	Urgent      bool    `json:"urgent"`
	Outcome     *string `json:"outcome"`
	RequestedAt string  `json:"requested_at"`
}

// Event is één gebeurtenis uit het logboek van de Pi.
type Event struct {
	Seq         int64                `json:"seq"`
	TS          string               `json:"ts"`
	Type        string               `json:"type"`
	Session     string               `json:"session"`
	State       string               `json:"state"`
	Activity    string               `json:"activity"`
	Step        *int32               `json:"step"`
	Detail      string               `json:"detail"`
	Summary     *ConversationSummary `json:"summary,omitempty"`
	HelpRequest *HelpRequest         `json:"help_request,omitempty"`
}

// EventBatch is de body van POST /v1/device/events en de relay-route.
type EventBatch struct {
	DeviceID  string  `json:"device_id"`
	Events    []Event `json:"events"`
	Signature string  `json:"signature,omitempty"`
}

// BatchResult is het antwoord (EventBatchResult). Ack is dezelfde ack_seq, ondertekend door de cloud:
// alleen daarop haalt de Pi gebeurtenissen uit zijn outbox (docs/protocol.md, 6.2).
type BatchResult struct {
	Accepted   int              `json:"accepted"`
	Duplicates int              `json:"duplicates"`
	AckSeq     int64            `json:"ack_seq"`
	Ack        signing.EventAck `json:"ack"`
}

// ParseBatch leest een batch streng: onbekende velden (ook in summary) worden geweigerd.
func ParseBatch(raw []byte) (EventBatch, error) {
	var b EventBatch
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, err
	}
	if dec.More() {
		return b, fmt.Errorf("meer dan één JSON-waarde")
	}
	return b, nil
}

func tooLong(s string, n int) bool { return utf8.RuneCountInString(s) > n }

// Validate controleert de batch; de sleutels van het resultaat wijzen het veld aan.
func (b EventBatch) Validate() map[string]string {
	fields := map[string]string{}
	if !uuidPattern.MatchString(b.DeviceID) {
		fields["device_id"] = "Ongeldig apparaat-id."
	}
	if len(b.Events) == 0 {
		fields["events"] = "Stuur minstens één gebeurtenis."
	}
	if len(b.Events) > MaxBatchEvents {
		fields["events"] = fmt.Sprintf("Stuur hooguit %d gebeurtenissen per keer.", MaxBatchEvents)
		return fields
	}
	seen := make(map[int64]int, len(b.Events))
	for i, e := range b.Events {
		at := func(f string) string { return fmt.Sprintf("events[%d].%s", i, f) }
		if e.Seq < 1 || e.Seq > 1<<53-1 {
			fields[at("seq")] = "seq moet een geheel getal van 1 of hoger zijn."
		}
		// Een seq twee keer in één batch: welke van de twee telt is niet te zeggen, dus weigeren.
		if first, dup := seen[e.Seq]; dup {
			fields[at("seq")] = fmt.Sprintf("seq %d komt ook voor bij events[%d]; elke seq mag één keer in een batch.", e.Seq, first)
		} else {
			seen[e.Seq] = i
		}
		if _, err := time.Parse(time.RFC3339, e.TS); err != nil {
			fields[at("ts")] = "Gebruik een tijd met offset, bijvoorbeeld 2026-11-30T10:30:00+01:00."
		}
		if !typePattern.MatchString(e.Type) {
			fields[at("type")] = "Ongeldig gebeurtenistype."
		}
		if tooLong(e.Session, 40) {
			fields[at("session")] = "Hooguit 40 tekens."
		}
		if tooLong(e.State, 40) {
			fields[at("state")] = "Hooguit 40 tekens."
		}
		if tooLong(e.Activity, 40) {
			fields[at("activity")] = "Hooguit 40 tekens."
		}
		if e.Step != nil && *e.Step < 0 {
			fields[at("step")] = "De stap kan niet negatief zijn."
		}
		if tooLong(e.Detail, 500) {
			fields[at("detail")] = "Hooguit 500 tekens."
		}
		switch {
		case e.Type == TypeSummary && e.Summary == nil:
			fields[at("summary")] = "Een gesprek_samenvatting heeft een summary nodig."
		case e.Type != TypeSummary && e.Summary != nil:
			fields[at("summary")] = "Alleen een gesprek_samenvatting heeft een summary."
		case e.Summary != nil:
			for k, v := range e.Summary.validate() {
				fields[at("summary."+k)] = v
			}
		}
		switch {
		case e.Type == TypeHelpRequest && e.HelpRequest == nil:
			fields[at("help_request")] = "Een hulpvraag heeft een help_request nodig."
		case e.Type != TypeHelpRequest && e.HelpRequest != nil:
			fields[at("help_request")] = "Alleen een hulpvraag heeft een help_request."
		case e.HelpRequest != nil:
			for k, v := range e.HelpRequest.validate() {
				fields[at("help_request."+k)] = v
			}
		}
	}
	return fields
}

func (h HelpRequest) validate() map[string]string {
	fields := map[string]string{}
	if !slices.Contains(SummaryCategories, h.Category) {
		fields["category"] = "Onbekende categorie."
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(h.Reason)); n == 0 || n > MaxHelpReason {
		fields["reason"] = fmt.Sprintf("1 tot %d tekens, zonder namen of telefoonnummers.", MaxHelpReason)
	}
	if h.Outcome != nil && !slices.Contains(HelpRequestOutcomes, *h.Outcome) {
		fields["outcome"] = "Onbekende uitkomst."
	}
	if _, err := time.Parse(time.RFC3339, h.RequestedAt); err != nil {
		fields["requested_at"] = "Gebruik een tijd met offset."
	}
	return fields
}

func (s ConversationSummary) validate() map[string]string {
	fields := map[string]string{}
	if !slices.Contains(SummaryCategories, s.Category) {
		fields["category"] = "Onbekende categorie."
	}
	if !slices.Contains(SummaryOutcomes, s.Outcome) {
		fields["outcome"] = "Onbekende uitkomst."
	}
	if s.Turns < 0 || s.Turns > 500 {
		fields["turns"] = "Tussen 0 en 500."
	}
	if s.Misunderstandings < 0 || s.Misunderstandings > 500 {
		fields["misunderstandings"] = "Tussen 0 en 500."
	}
	if s.DurationS < 0 || s.DurationS > 7200 {
		fields["duration_s"] = "Tussen 0 en 7200 seconden."
	}
	if _, err := time.Parse(time.RFC3339, s.StartedAt); err != nil {
		fields["started_at"] = "Gebruik een tijd met offset."
	}
	if tooLong(s.Text, 300) {
		fields["text"] = "Hooguit 300 tekens, zonder namen of citaten."
	}
	return fields
}

// ingest legt een gecontroleerde batch vast binnen tx (scope van de organisatie van het
// apparaat). Dubbele seq's worden overgeslagen. ack_seq is de hoogste seq waarvoor alle
// eerdere seq's binnen zijn.
func ingest(ctx context.Context, tx pgx.Tx, orgID, deviceID string, b EventBatch, via string) (BatchResult, error) {
	var (
		ack      int64
		clientID *string
	)
	if err := tx.QueryRow(ctx, `SELECT event_ack_seq, client_id::text FROM devices WHERE id = $1 FOR UPDATE`, deviceID).
		Scan(&ack, &clientID); err != nil {
		return BatchResult{}, err
	}
	n := len(b.Events)
	seqs := make([]int64, n)
	ts := make([]time.Time, n)
	types := make([]string, n)
	sessions := make([]string, n)
	states := make([]string, n)
	activities := make([]string, n)
	steps := make([]*int32, n)
	details := make([]string, n)
	for i, e := range b.Events {
		t, _ := time.Parse(time.RFC3339, e.TS)
		seqs[i], ts[i], types[i], sessions[i], states[i], activities[i], steps[i], details[i] =
			e.Seq, t, e.Type, e.Session, e.State, e.Activity, e.Step, e.Detail
	}
	rows, err := tx.Query(ctx, `INSERT INTO device_events (org_id, device_id, client_id, seq, ts, type, session, state, activity, step, detail, via)
		SELECT $1, $2, $3, e.seq, e.ts, e.type, e.session, e.state, e.activity, e.step, e.detail, $4
		FROM unnest($5::bigint[], $6::timestamptz[], $7::text[], $8::text[], $9::text[], $10::text[], $11::int[], $12::text[])
			AS e(seq, ts, type, session, state, activity, step, detail)
		ON CONFLICT (device_id, seq) DO NOTHING
		RETURNING seq`, orgID, deviceID, clientID, via, seqs, ts, types, sessions, states, activities, steps, details)
	if err != nil {
		return BatchResult{}, err
	}
	inserted, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return BatchResult{}, err
	}
	accepted := map[int64]bool{}
	for _, s := range inserted {
		accepted[s] = true
	}
	for _, e := range b.Events {
		if e.Summary == nil || !accepted[e.Seq] {
			continue
		}
		started, _ := time.Parse(time.RFC3339, e.Summary.StartedAt)
		sm := e.Summary
		if _, err := tx.Exec(ctx, `INSERT INTO conversation_summaries (org_id, device_id, client_id, seq, started_at, duration_s,
			category, outcome, urgent, turns, misunderstandings, summary)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) ON CONFLICT (device_id, seq) DO NOTHING`,
			orgID, deviceID, clientID, e.Seq, started, sm.DurationS, sm.Category, sm.Outcome, sm.Urgent, sm.Turns,
			sm.Misunderstandings, sm.Text); err != nil {
			return BatchResult{}, err
		}
	}
	for _, e := range b.Events {
		if e.HelpRequest == nil || !accepted[e.Seq] {
			continue
		}
		h := e.HelpRequest
		at, _ := time.Parse(time.RFC3339, h.RequestedAt)
		if _, err := tx.Exec(ctx, `INSERT INTO help_requests (org_id, device_id, client_id, seq, requested_at, category,
			reason, urgent, outcome) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) ON CONFLICT (device_id, seq) DO NOTHING`,
			orgID, deviceID, clientID, e.Seq, at, h.Category, strings.TrimSpace(h.Reason), h.Urgent, h.Outcome); err != nil {
			return BatchResult{}, err
		}
	}
	// Hoogste aaneengesloten seq: rijen vanaf ack+1 zonder gat hebben seq - rijnummer = ack.
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(seq), $2) FROM (
			SELECT seq, seq - row_number() OVER (ORDER BY seq) AS g FROM device_events WHERE device_id = $1 AND seq > $2
		) s WHERE g = $2`, deviceID, ack).Scan(&ack); err != nil {
		return BatchResult{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE devices SET event_ack_seq = $2, last_seen_at = now(), last_seen_via = $3 WHERE id = $1`,
		deviceID, ack, via); err != nil {
		return BatchResult{}, err
	}
	return BatchResult{Accepted: len(inserted), Duplicates: n - len(inserted), AckSeq: ack}, nil
}
