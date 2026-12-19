package ai

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Doelen van een AI-aanroep (kolom ai_usage.purpose).
const (
	PurposeChat          = "gesprek"
	PurposeTranscription = "transcriptie"
	PurposeSpeech        = "spraak"
	PurposeMemory        = "geheugen"
	PurposeFiller        = "vulzin"
	PurposeTrendsDigest  = "trends_overzicht"
	PurposeTrendsAsk     = "trends_vraag"
	PurposeTrendsSuggest = "trends_suggestie"
)

// Statussen van een aanroep.
const (
	StatusOK      = "ok"
	StatusError   = "fout"
	StatusAborted = "afgebroken"
)

// UsageRecord is één rij in ai_usage: wat een aanroep kostte, nooit wat erin stond.
type UsageRecord struct {
	DeviceID     string
	ClientID     string
	UserID       string
	Purpose      string
	Model        string
	Provider     string
	GenerationID string
	InputTokens  int
	OutputTokens int
	AudioMS      int
	Characters   int
	CostUSD      float64
	Latency      time.Duration
	Status       string
}

// FromResponse vult het record met de gegevens uit een ChatResponse.
func (r UsageRecord) FromResponse(resp ChatResponse) UsageRecord {
	if resp.Model != "" {
		r.Model = resp.Model
	}
	r.Provider = resp.Provider
	r.GenerationID = resp.GenerationID
	r.InputTokens = resp.Usage.InputTokens
	r.OutputTokens = resp.Usage.OutputTokens
	r.CostUSD = resp.Usage.CostUSD
	return r
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullableInt(n int) any {
	if n <= 0 {
		return nil
	}
	return n
}

// RecordUsage schrijft een rij in ai_usage binnen tx (die al de organisatiescope heeft).
func RecordUsage(ctx context.Context, tx pgx.Tx, r UsageRecord) error {
	if r.Status == "" {
		r.Status = StatusOK
	}
	if r.CostUSD < 0 {
		r.CostUSD = 0
	}
	latency := int(r.Latency / time.Millisecond)
	_, err := tx.Exec(ctx, `INSERT INTO ai_usage (org_id, device_id, client_id, user_id, purpose, model, provider,
		generation_id, input_tokens, output_tokens, audio_ms, characters, cost_usd, latency_ms, status)
		VALUES (app_current_org(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		nullable(r.DeviceID), nullable(r.ClientID), nullable(r.UserID), r.Purpose, r.Model, nullable(r.Provider),
		nullable(r.GenerationID), nullableInt(r.InputTokens), nullableInt(r.OutputTokens), nullableInt(r.AudioMS),
		nullableInt(r.Characters), r.CostUSD, latency, r.Status)
	if err != nil {
		return fmt.Errorf("ai: kosten vastleggen: %w", err)
	}
	return nil
}

// UsageRow is één groep in het kostenoverzicht.
type UsageRow struct {
	Key          string   `json:"key"`
	Calls        int      `json:"calls"`
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"`
	AudioMS      int      `json:"audio_ms"`
	Characters   int      `json:"characters"`
	CostUSD      float64  `json:"cost_usd"`
	AvgLatencyMS *float64 `json:"avg_latency_ms"`
}

// UsageReport is het antwoord van GET /v1/ai/usage.
type UsageReport struct {
	From         time.Time  `json:"from"`
	To           time.Time  `json:"to"`
	GroupBy      string     `json:"group_by"`
	TotalCostUSD float64    `json:"total_cost_usd"`
	Rows         []UsageRow `json:"rows"`
}

// groupExpr hoort bij een vaste lijst; nooit tekst van de gebruiker in de SQL.
var groupExpr = map[string]string{
	"dag":      `to_char(created_at AT TIME ZONE $3, 'YYYY-MM-DD')`,
	"doel":     `purpose`,
	"model":    `model`,
	"apparaat": `coalesce(device_id::text, 'geen apparaat')`,
}

// QueryUsage telt ai_usage per groep in [from, to), in de scope van tx. tz is de tijdzone voor "dag".
func QueryUsage(ctx context.Context, tx pgx.Tx, from, to time.Time, groupBy, tz string) (UsageReport, error) {
	expr, ok := groupExpr[groupBy]
	if !ok {
		return UsageReport{}, fmt.Errorf("ai: onbekende groepering %q", groupBy)
	}
	rep := UsageReport{From: from, To: to, GroupBy: groupBy, Rows: []UsageRow{}}
	rows, err := tx.Query(ctx, `SELECT `+expr+` AS k, count(*), coalesce(sum(input_tokens), 0), coalesce(sum(output_tokens), 0),
		       coalesce(sum(audio_ms), 0), coalesce(sum(characters), 0), coalesce(sum(cost_usd), 0)::float8,
		       avg(latency_ms)::float8
		FROM ai_usage
		WHERE created_at >= $1 AND created_at < $2 AND $3::text IS NOT NULL
		GROUP BY k ORDER BY k`, from, to, tz)
	if err != nil {
		return rep, err
	}
	defer rows.Close()
	for rows.Next() {
		var r UsageRow
		if err := rows.Scan(&r.Key, &r.Calls, &r.InputTokens, &r.OutputTokens, &r.AudioMS, &r.Characters,
			&r.CostUSD, &r.AvgLatencyMS); err != nil {
			return rep, err
		}
		rep.TotalCostUSD += r.CostUSD
		rep.Rows = append(rep.Rows, r)
	}
	return rep, rows.Err()
}
