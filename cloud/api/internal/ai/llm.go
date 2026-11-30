package ai

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrUnavailable betekent dat er geen AI-dienst is (geen sleutel, geen verbinding of een fout
// bij de aanbieder). Handlers maken er een 503 van.
var ErrUnavailable = errors.New("ai: AI-dienst niet beschikbaar")

// Message is één bericht in een gesprek in het OpenAI/OpenRouter-formaat.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// ToolCall is een aanroep van een tool door het model.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall is de functie en de (JSON-)argumenten van een ToolCall.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Tool is een tooldefinitie die het model mag aanroepen.
type Tool struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

// FunctionDef beschrijft een tool met een JSON-schema voor de parameters.
type FunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// ChatRequest is een verzoek aan een taalmodel. Model is verplicht; de aanbiedersregels
// (zdr, geen dataverzameling) zet de implementatie zelf.
type ChatRequest struct {
	Model     string
	Messages  []Message
	Tools     []Tool
	MaxTokens int
	JSON      bool   // response_format json_object
	Effort    string // reasoning effort; leeg = niet meesturen
	// AllowNonZDR: ook aanbieders die gegevens tijdelijk bewaren (zdr_only van de organisatie
	// staat uit). De nulwaarde is veilig: alleen aanbieders zonder opslag.
	AllowNonZDR bool
}

// Usage is wat een aanroep kostte, zoals de aanbieder het teruggeeft.
type Usage struct {
	InputTokens  int
	OutputTokens int
	CostUSD      float64
}

// ChatResponse is het antwoord van het model.
type ChatResponse struct {
	Content      string
	ToolCalls    []ToolCall
	FinishReason string
	Model        string // model dat echt antwoordde
	Provider     string
	GenerationID string
	Usage        Usage
}

// LLM is een taalmodel. De echte implementatie is OpenRouter; tests gebruiken FakeLLM.
type LLM interface {
	Chat(ctx context.Context, req ChatRequest) (ChatResponse, error)
}

// Unavailable is een LLM zonder dienst erachter (geen OPENROUTER_API_KEY).
type Unavailable struct{}

// Chat geeft altijd ErrUnavailable.
func (Unavailable) Chat(context.Context, ChatRequest) (ChatResponse, error) {
	return ChatResponse{}, ErrUnavailable
}
