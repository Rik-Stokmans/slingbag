package ai

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

func (s *Service) getSettings(w http.ResponseWriter, r *http.Request) error {
	settings, err := s.settingsFor(r.Context())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, settings)
	return nil
}

func (s *Service) putSettings(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var in SettingsInput
	if err := httpx.DecodeJSON(w, r, &in); err != nil {
		return err
	}
	id := auth.MustFromContext(ctx)
	var out Settings
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		current, err := LoadSettings(ctx, tx, s.Defaults)
		if err != nil {
			return err
		}
		next, errs := in.Apply(current, s.Catalog)
		if len(errs) > 0 {
			return httpx.Validation(errs)
		}
		var updated time.Time
		if err := tx.QueryRow(ctx, `INSERT INTO org_ai_settings (org_id, chat_model, memory_model, transcription_model,
				speech_model, speech_voice, trends_model, reasoning_effort, monthly_budget_eur, updated_by, zdr_only)
			VALUES (app_current_org(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
			ON CONFLICT (org_id) DO UPDATE SET chat_model = EXCLUDED.chat_model, memory_model = EXCLUDED.memory_model,
				transcription_model = EXCLUDED.transcription_model, speech_model = EXCLUDED.speech_model,
				speech_voice = EXCLUDED.speech_voice, trends_model = EXCLUDED.trends_model,
				reasoning_effort = EXCLUDED.reasoning_effort, monthly_budget_eur = EXCLUDED.monthly_budget_eur,
				updated_by = EXCLUDED.updated_by, zdr_only = EXCLUDED.zdr_only
			RETURNING updated_at`,
			next.ChatModel, next.MemoryModel, next.TranscriptionModel, next.SpeechModel, next.SpeechVoice,
			next.TrendsModel, next.ReasoningEffort, next.MonthlyBudgetEUR, nullable(id.UserID), next.ZDROnly).Scan(&updated); err != nil {
			return err
		}
		next.UpdatedAt = &updated
		details, _ := json.Marshal(changes(current, next))
		if _, err := tx.Exec(ctx, `INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id, details, request_id)
			VALUES (app_current_org(), $1, 'ai.settings.update', 'org_ai_settings', app_current_org()::text, $2, $3)`,
			nullable(id.UserID), details, nullable(httpx.RequestID(ctx))); err != nil {
			return err
		}
		if current.ZDROnly != next.ZDROnly {
			// Eigen auditregel: uitzetten betekent dat aanbieders gesprekken tijdelijk mogen bewaren.
			action := "ai.zdr_only.uit"
			if next.ZDROnly {
				action = "ai.zdr_only.aan"
			}
			if _, err := tx.Exec(ctx, `INSERT INTO audit_log (org_id, actor_user_id, action, entity_type, entity_id, details, request_id)
				VALUES (app_current_org(), $1, $2, 'org_ai_settings', app_current_org()::text, jsonb_build_object('zdr_only', $3::boolean), $4)`,
				nullable(id.UserID), action, next.ZDROnly, nullable(httpx.RequestID(ctx))); err != nil {
				return err
			}
		}
		out = next
		return nil
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// changes geeft per gewijzigd veld de oude en nieuwe waarde (alleen modelnamen en getallen).
func changes(a, b Settings) map[string][2]any {
	out := map[string][2]any{}
	cmp := func(k string, x, y any) {
		if x != y {
			out[k] = [2]any{x, y}
		}
	}
	cmp("chat_model", a.ChatModel, b.ChatModel)
	cmp("memory_model", a.MemoryModel, b.MemoryModel)
	cmp("transcription_model", a.TranscriptionModel, b.TranscriptionModel)
	cmp("speech_model", a.SpeechModel, b.SpeechModel)
	cmp("speech_voice", a.SpeechVoice, b.SpeechVoice)
	cmp("trends_model", a.TrendsModel, b.TrendsModel)
	cmp("reasoning_effort", a.ReasoningEffort, b.ReasoningEffort)
	cmp("zdr_only", a.ZDROnly, b.ZDROnly)
	var x, y any
	if a.MonthlyBudgetEUR != nil {
		x = *a.MonthlyBudgetEUR
	}
	if b.MonthlyBudgetEUR != nil {
		y = *b.MonthlyBudgetEUR
	}
	cmp("monthly_budget_eur", x, y)
	return out
}

func (s *Service) listModels(w http.ResponseWriter, r *http.Request) error {
	list := append([]Model(nil), s.Catalog...)
	sort.SliceStable(list, func(i, j int) bool { return list[i].Tasks[0] < list[j].Tasks[0] })
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
	return nil
}

// ParseRange leest from en to (RFC 3339) uit de query. Standaard de laatste def tot nu;
// hooguit max lang.
func ParseRange(r *http.Request, now time.Time, def, max time.Duration) (time.Time, time.Time, error) {
	q := r.URL.Query()
	to := now
	var from time.Time
	errs := map[string]string{}
	if v := q.Get("to"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			errs["to"] = "Gebruik een tijd als 2026-11-30T00:00:00Z."
		}
		to = t
	}
	if v := q.Get("from"); v != "" {
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			errs["from"] = "Gebruik een tijd als 2026-11-01T00:00:00Z."
		}
		from = t
	} else {
		from = to.Add(-def)
	}
	if len(errs) == 0 {
		if !from.Before(to) {
			errs["from"] = "from moet vóór to liggen."
		} else if to.Sub(from) > max {
			errs["from"] = "De periode is te lang."
		}
	}
	if len(errs) > 0 {
		return from, to, httpx.Validation(errs)
	}
	return from, to, nil
}

func (s *Service) usage(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	from, to, err := ParseRange(r, s.Now(), 30*24*time.Hour, 400*24*time.Hour)
	if err != nil {
		return err
	}
	group := r.URL.Query().Get("group_by")
	if group == "" {
		group = "dag"
	}
	if _, ok := groupExpr[group]; !ok {
		return httpx.Validation(map[string]string{"group_by": "Kies dag, doel, model of apparaat."})
	}
	var rep UsageReport
	err = s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		rep, err = QueryUsage(ctx, tx, from, to, group, s.TimeZone)
		return err
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
	return nil
}
