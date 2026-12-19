package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultBaseURL is het adres van de OpenRouter-API.
const DefaultBaseURL = "https://openrouter.ai/api/v1"

// ProviderPolicy is de aanbiedersregel die elk verzoek krijgt. Nooit aanbieders die met de
// gegevens trainen (data_collection: deny). Met zdrOnly (zdr_only van de organisatie, standaard
// aan) bovendien alleen aanbieders zonder opslag (zero data retention).
func ProviderPolicy(zdrOnly bool) map[string]any {
	if zdrOnly {
		return map[string]any{"zdr": true, "data_collection": "deny"}
	}
	return map[string]any{"data_collection": "deny"}
}

// OpenRouter praat met de OpenRouter-API. De sleutel staat alleen in de cloud.
type OpenRouter struct {
	BaseURL string
	Key     string
	HTTP    *http.Client // nil = een client zonder totale timeout (streams); verzoeken krijgen een context
	Title   string       // X-Title, zichtbaar in het OpenRouter-dashboard
}

// NewOpenRouter maakt een client; baseURL leeg = DefaultBaseURL.
func NewOpenRouter(baseURL, key string) *OpenRouter {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &OpenRouter{BaseURL: strings.TrimSuffix(baseURL, "/"), Key: key, HTTP: &http.Client{}, Title: "Slingbag-platform"}
}

// NewLLM geeft een OpenRouter-client als er een sleutel is, anders Unavailable.
func NewLLM(baseURL, key string) LLM {
	if strings.TrimSpace(key) == "" {
		return Unavailable{}
	}
	return NewOpenRouter(baseURL, key)
}

// UpstreamError is een foutstatus van OpenRouter. De body wordt niet bewaard (kan inhoud bevatten).
type UpstreamError struct {
	Status int
}

func (e *UpstreamError) Error() string { return fmt.Sprintf("ai: OpenRouter gaf status %d", e.Status) }

// Unwrap maakt errors.Is(err, ErrUnavailable) waar.
func (e *UpstreamError) Unwrap() error { return ErrUnavailable }

// Post stuurt body als JSON naar path en geeft het ruwe antwoord. De aanbiedersregel wordt altijd
// gezet uit zdrOnly (een meegestuurde "provider" wordt overschreven). Bij een status ≥ 400 wordt
// de body gesloten en komt er een *UpstreamError terug.
func (o *OpenRouter) Post(ctx context.Context, path string, body map[string]any, zdrOnly bool) (*http.Response, error) {
	if o == nil || o.Key == "" {
		return nil, ErrUnavailable
	}
	body["provider"] = ProviderPolicy(zdrOnly)
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+o.Key)
	req.Header.Set("Content-Type", "application/json")
	if o.Title != "" {
		req.Header.Set("X-Title", o.Title)
	}
	client := o.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if resp.StatusCode >= 400 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		return nil, &UpstreamError{Status: resp.StatusCode}
	}
	return resp, nil
}

// wireUsage is het usage-object van OpenRouter (OpenAI-velden plus cost in USD).
type wireUsage struct {
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	Cost             *float64 `json:"cost"`
}

func (u *wireUsage) toUsage() Usage {
	if u == nil {
		return Usage{}
	}
	out := Usage{InputTokens: u.PromptTokens, OutputTokens: u.CompletionTokens}
	if u.Cost != nil && *u.Cost > 0 {
		out.CostUSD = *u.Cost
	}
	return out
}

type wireChatResponse struct {
	ID       string `json:"id"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Choices  []struct {
		Message struct {
			Content   *string    `json:"content"`
			ToolCalls []ToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat implementeert LLM (zonder stream).
func (o *OpenRouter) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	if req.Model == "" {
		return ChatResponse{}, errors.New("ai: geen model opgegeven")
	}
	body := map[string]any{
		"model":    req.Model,
		"messages": req.Messages,
		"usage":    map[string]any{"include": true},
	}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	if req.JSON {
		body["response_format"] = map[string]any{"type": "json_object"}
	}
	if req.Effort != "" {
		body["reasoning"] = map[string]any{"effort": req.Effort}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	resp, err := o.Post(ctx, "/chat/completions", body, !req.AllowNonZDR)
	if err != nil {
		return ChatResponse{}, err
	}
	defer resp.Body.Close()
	var wire wireChatResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&wire); err != nil {
		return ChatResponse{}, fmt.Errorf("%w: onleesbaar antwoord: %v", ErrUnavailable, err)
	}
	if wire.Error != nil {
		return ChatResponse{}, fmt.Errorf("%w: fout van de aanbieder", ErrUnavailable)
	}
	if len(wire.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("%w: antwoord zonder keuzes", ErrUnavailable)
	}
	ch := wire.Choices[0]
	out := ChatResponse{ToolCalls: ch.Message.ToolCalls, FinishReason: ch.FinishReason, Model: wire.Model,
		Provider: wire.Provider, GenerationID: wire.ID, Usage: wire.Usage.toUsage()}
	if ch.Message.Content != nil {
		out.Content = *ch.Message.Content
	}
	if out.Model == "" {
		out.Model = req.Model
	}
	return out, nil
}
