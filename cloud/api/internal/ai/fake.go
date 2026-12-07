package ai

import (
	"context"
	"errors"
	"sync"
)

// FakeLLM is een nep-taalmodel voor tests: het geeft vooraf ingestelde antwoorden en onthoudt
// de verzoeken. Er gaat nooit iets over het netwerk.
type FakeLLM struct {
	mu        sync.Mutex
	responses []ChatResponse
	errs      []error
	// Handler gaat, als hij gezet is, voor op de wachtrij: hij krijgt elk verzoek en geeft het antwoord.
	Handler  func(req ChatRequest) (ChatResponse, error)
	requests []ChatRequest
}

// Push zet een antwoord achteraan de wachtrij.
func (f *FakeLLM) Push(r ChatResponse) *FakeLLM {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, r)
	f.errs = append(f.errs, nil)
	return f
}

// PushError zet een fout achteraan de wachtrij.
func (f *FakeLLM) PushError(err error) *FakeLLM {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses = append(f.responses, ChatResponse{})
	f.errs = append(f.errs, err)
	return f
}

// Requests geeft een kopie van alle ontvangen verzoeken.
func (f *FakeLLM) Requests() []ChatRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ChatRequest(nil), f.requests...)
}

// Chat implementeert LLM.
func (f *FakeLLM) Chat(ctx context.Context, req ChatRequest) (ChatResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	handler := f.Handler
	if handler == nil && len(f.responses) == 0 {
		f.mu.Unlock()
		return ChatResponse{}, errors.New("ai: FakeLLM heeft geen antwoord meer klaarstaan")
	}
	var resp ChatResponse
	var err error
	if handler == nil {
		resp, err = f.responses[0], f.errs[0]
		f.responses, f.errs = f.responses[1:], f.errs[1:]
	}
	f.mu.Unlock()
	if handler != nil {
		resp, err = handler(req)
	}
	if err != nil {
		return ChatResponse{}, err
	}
	if resp.Model == "" {
		resp.Model = req.Model
	}
	return resp, ctx.Err()
}
