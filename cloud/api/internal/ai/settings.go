package ai

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
)

// Taken waarvoor een model gekozen wordt.
const (
	TaskChat          = "gesprek"
	TaskMemory        = "geheugen"
	TaskTranscription = "transcriptie"
	TaskSpeech        = "spraak"
	TaskTrends        = "trends"
)

// Modellen die het platform kent. Het gespreksmodel blijft standaard Sonnet tot Rik een betaalde
// vergelijking goedkeurt; Haiku is per organisatie te kiezen.
const (
	ModelSonnet = "anthropic/claude-sonnet-5.5"
	ModelHaiku  = "anthropic/claude-haiku-5.5"
)

// Settings zijn de AI-instellingen van een organisatie (tabel org_ai_settings).
type Settings struct {
	ChatModel          string     `json:"chat_model"`
	MemoryModel        string     `json:"memory_model"`
	TranscriptionModel string     `json:"transcription_model"`
	SpeechModel        string     `json:"speech_model"`
	SpeechVoice        string     `json:"speech_voice"`
	TrendsModel        string     `json:"trends_model"`
	ReasoningEffort    string     `json:"reasoning_effort"`
	ZDROnly            bool       `json:"zdr_only"`
	MonthlyBudgetEUR   *float64   `json:"monthly_budget_eur"`
	UpdatedAt          *time.Time `json:"updated_at,omitempty"`
}

// DefaultSettings zijn de instellingen voor een organisatie zonder eigen rij, uit de configuratie.
func DefaultSettings(cfg config.Config) Settings {
	pick := func(v, def string) string {
		if v != "" {
			return v
		}
		return def
	}
	return Settings{
		ChatModel:          pick(cfg.DefaultChatModel, config.DefaultChatModel),
		MemoryModel:        pick(cfg.DefaultMemoryModel, config.DefaultMemoryModel),
		TranscriptionModel: pick(cfg.DefaultSTTModel, config.DefaultSTTModel),
		SpeechModel:        pick(cfg.DefaultTTSModel, config.DefaultTTSModel),
		SpeechVoice:        "Achird",
		TrendsModel:        pick(cfg.DefaultTrendsModel, config.DefaultTrendsModel),
		ReasoningEffort:    "low",
		ZDROnly:            true,
	}
}

// LoadSettings leest de instellingen van de organisatie in de scope van tx; zonder rij de standaard.
func LoadSettings(ctx context.Context, tx pgx.Tx, defaults Settings) (Settings, error) {
	s := defaults
	var updated time.Time
	err := tx.QueryRow(ctx, `SELECT chat_model, memory_model, transcription_model, speech_model, speech_voice,
		       trends_model, reasoning_effort, zdr_only, monthly_budget_eur::float8, updated_at
		FROM org_ai_settings WHERE org_id = app_current_org()`).Scan(
		&s.ChatModel, &s.MemoryModel, &s.TranscriptionModel, &s.SpeechModel, &s.SpeechVoice,
		&s.TrendsModel, &s.ReasoningEffort, &s.ZDROnly, &s.MonthlyBudgetEUR, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaults, nil
	}
	if err != nil {
		return Settings{}, err
	}
	s.UpdatedAt = &updated
	return s, nil
}

// Model is een toegestaan model met de taken waarvoor het gekozen mag worden.
type Model struct {
	ID         string   `json:"id"`
	Label      string   `json:"label,omitempty"`
	Tasks      []string `json:"tasks"`
	DefaultFor []string `json:"default_for,omitempty"`
	Note       string   `json:"note,omitempty"`
}

// Catalog geeft de vaste lijst met toegestane modellen. Standaardmodellen uit de configuratie
// (AI_*_MODEL) komen er automatisch bij, zodat een bewuste keuze van de beheerder van de API
// altijd geldig is.
func Catalog(defaults Settings) []Model {
	list := []Model{
		{ID: ModelSonnet, Label: "Claude Sonnet 5.5", Tasks: []string{TaskChat, TaskMemory, TaskTrends},
			Note: "Standaard voor gesprek, geheugen en trends; beste kwaliteit."},
		{ID: ModelHaiku, Label: "Claude Haiku 5.5", Tasks: []string{TaskChat, TaskMemory, TaskTrends},
			Note: "Sneller en goedkoper; nog niet vergeleken met Sonnet in een betaalde test."},
		{ID: config.DefaultSTTModel, Label: "Voxtral Mini Transcribe", Tasks: []string{TaskTranscription},
			Note: "Zelfde spraakherkenning als de Pi nu gebruikt."},
		{ID: config.DefaultTTSModel, Label: "Gemini Flash Lite TTS", Tasks: []string{TaskSpeech},
			Note: "Zelfde stem als de Pi nu gebruikt; Piper blijft de terugval op de Pi."},
	}
	add := func(id, task string) {
		for i := range list {
			if list[i].ID == id {
				if !slices.Contains(list[i].Tasks, task) {
					list[i].Tasks = append(list[i].Tasks, task)
				}
				return
			}
		}
		list = append(list, Model{ID: id, Tasks: []string{task}, Note: "Ingesteld als standaard van deze API."})
	}
	add(defaults.ChatModel, TaskChat)
	add(defaults.MemoryModel, TaskMemory)
	add(defaults.TranscriptionModel, TaskTranscription)
	add(defaults.SpeechModel, TaskSpeech)
	add(defaults.TrendsModel, TaskTrends)
	for i := range list {
		for task, id := range map[string]string{TaskChat: defaults.ChatModel, TaskMemory: defaults.MemoryModel,
			TaskTranscription: defaults.TranscriptionModel, TaskSpeech: defaults.SpeechModel, TaskTrends: defaults.TrendsModel} {
			if list[i].ID == id {
				list[i].DefaultFor = append(list[i].DefaultFor, task)
			}
		}
		slices.Sort(list[i].DefaultFor)
	}
	return list
}

// Allowed meldt of model voor task gekozen mag worden.
func Allowed(catalog []Model, task, model string) bool {
	for _, m := range catalog {
		if m.ID == model && slices.Contains(m.Tasks, task) {
			return true
		}
	}
	return false
}

// SettingsInput is een gedeeltelijke wijziging (PUT /v1/ai/settings).
type SettingsInput struct {
	ChatModel          *string  `json:"chat_model"`
	MemoryModel        *string  `json:"memory_model"`
	TranscriptionModel *string  `json:"transcription_model"`
	SpeechModel        *string  `json:"speech_model"`
	SpeechVoice        *string  `json:"speech_voice"`
	TrendsModel        *string  `json:"trends_model"`
	ReasoningEffort    *string  `json:"reasoning_effort"`
	MonthlyBudgetEUR   OptFloat `json:"monthly_budget_eur"`
	// ZDROnly: alleen aanbieders zonder opslag (standaard aan). Uitzetten kan alleen een admin
	// (PUT /v1/ai/settings is een beheerroute) en komt als eigen regel in het auditlog.
	ZDROnly *bool `json:"zdr_only"`
}

// OptFloat onderscheidt "niet meegestuurd" van "null" (budget weghalen).
type OptFloat struct {
	Set   bool
	Value *float64
}

// UnmarshalJSON implementeert json.Unmarshaler.
func (o *OptFloat) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(b) == "null" {
		o.Value = nil
		return nil
	}
	var f float64
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	o.Value = &f
	return nil
}

var (
	voicePattern = regexp.MustCompile(`^[A-Za-z]{2,30}$`)
	modelPattern = regexp.MustCompile(`^[a-z0-9~][a-z0-9._~:/-]{2,99}$`)
	efforts      = []string{"minimal", "low", "medium", "high"}
)

// Apply past in toe op s en geeft per veld een melding als iets niet mag.
func (in SettingsInput) Apply(s Settings, catalog []Model) (Settings, map[string]string) {
	errs := map[string]string{}
	model := func(field, task string, v *string, dst *string) {
		if v == nil {
			return
		}
		if !modelPattern.MatchString(*v) || !Allowed(catalog, task, *v) {
			errs[field] = "Dit model is niet toegestaan voor deze taak. Kies een model uit GET /v1/ai/models."
			return
		}
		*dst = *v
	}
	model("chat_model", TaskChat, in.ChatModel, &s.ChatModel)
	model("memory_model", TaskMemory, in.MemoryModel, &s.MemoryModel)
	model("transcription_model", TaskTranscription, in.TranscriptionModel, &s.TranscriptionModel)
	model("speech_model", TaskSpeech, in.SpeechModel, &s.SpeechModel)
	model("trends_model", TaskTrends, in.TrendsModel, &s.TrendsModel)
	if in.SpeechVoice != nil {
		if voicePattern.MatchString(*in.SpeechVoice) {
			s.SpeechVoice = *in.SpeechVoice
		} else {
			errs["speech_voice"] = "Een stemnaam bestaat uit 2 tot 30 letters."
		}
	}
	if in.ReasoningEffort != nil {
		if slices.Contains(efforts, *in.ReasoningEffort) {
			s.ReasoningEffort = *in.ReasoningEffort
		} else {
			errs["reasoning_effort"] = "Kies minimal, low, medium of high."
		}
	}
	if in.MonthlyBudgetEUR.Set {
		if v := in.MonthlyBudgetEUR.Value; v != nil && (*v < 0 || *v > 99999999) {
			errs["monthly_budget_eur"] = "Het budget is een bedrag van 0 of meer."
		} else {
			s.MonthlyBudgetEUR = v
		}
	}
	if in.ZDROnly != nil {
		s.ZDROnly = *in.ZDROnly
	}
	return s, errs
}
