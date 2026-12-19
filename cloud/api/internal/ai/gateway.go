package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Privacy: de handlers in dit bestand geven gespreksinhoud, audio en herinneringen alleen door.
// Niets daarvan komt in een log, een fout of de database; alleen de kosten (ai_usage).

// chatMessage is een AiMessage uit het contract. content blijft null als die null was.
type chatMessage struct {
	Role       string            `json:"role"`
	Content    messageContent    `json:"content"`
	ToolCalls  []json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string            `json:"tool_call_id,omitempty"`
	Name       string            `json:"name,omitempty"`
}

type chatRequest struct {
	Messages  []chatMessage     `json:"messages"`
	Tools     []json.RawMessage `json:"tools"`
	Stream    *bool             `json:"stream"`
	MaxTokens *int              `json:"max_tokens"`
	Reasoning *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
	ResponseFormat *struct {
		Type string `json:"type"`
	} `json:"response_format"`
	Session string `json:"session"`
}

var roles = []string{"system", "user", "assistant", "tool"}

// messageContent is de inhoud van een bericht zoals OpenRouter die kent: null, een tekst, of een
// lijst tekstdelen. De Pi stuurt de systeemprompt als tekstdeel met cache_control (Anthropic-
// promptcache via OpenRouter); die gaat ongewijzigd door. Andere soorten delen (zoals audio of
// afbeeldingen) weigert de gateway.
type messageContent json.RawMessage

// maxContentParts begrenst het aantal tekstdelen per bericht.
const maxContentParts = 20

type contentPart struct {
	Type         string `json:"type"`
	Text         string `json:"text"`
	CacheControl *struct {
		Type string `json:"type"`
	} `json:"cache_control,omitempty"`
}

func (c messageContent) MarshalJSON() ([]byte, error) {
	if len(c) == 0 {
		return []byte("null"), nil
	}
	return []byte(c), nil
}

func (c *messageContent) UnmarshalJSON(data []byte) error {
	*c = append((*c)[:0], data...)
	return nil
}

// parts geeft de tekstdelen (een gewone tekst is één deel), of ok=false als de vorm niet klopt.
// isNull meldt een ontbrekende of lege (null) inhoud.
func (c messageContent) parts() (parts []contentPart, isNull, ok bool) {
	raw := bytes.TrimSpace(c)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, true, true
	}
	switch raw[0] {
	case '"':
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return nil, false, false
		}
		return []contentPart{{Type: "text", Text: text}}, false, true
	case '[':
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if dec.Decode(&parts) != nil || len(parts) == 0 || len(parts) > maxContentParts {
			return nil, false, false
		}
		for _, p := range parts {
			if p.Type != "text" || (p.CacheControl != nil && p.CacheControl.Type != "ephemeral") {
				return nil, false, false
			}
		}
		return parts, false, true
	}
	return nil, false, false
}

// text voegt de tekstdelen samen (voor routes die alleen tekst doorgeven, zoals het geheugen).
func (c messageContent) text() (string, bool) {
	parts, isNull, ok := c.parts()
	if !ok || isNull {
		return "", false
	}
	var b bytes.Buffer
	for i, p := range parts {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(p.Text)
	}
	return b.String(), true
}

func (c *chatRequest) validate() map[string]string {
	errs := map[string]string{}
	if n := len(c.Messages); n < 1 || n > 200 {
		errs["messages"] = "Stuur 1 tot 200 berichten."
	}
	for _, m := range c.Messages {
		if !slices.Contains(roles, m.Role) {
			errs["messages"] = "Elk bericht heeft een rol: system, user, assistant of tool."
			break
		}
		if _, _, ok := m.Content.parts(); !ok {
			errs["messages"] = "De inhoud van een bericht is tekst, null of een lijst tekstdelen (met eventueel cache_control)."
			break
		}
	}
	if len(c.Tools) > 20 {
		errs["tools"] = "Hooguit 20 tools."
	}
	if c.MaxTokens != nil && (*c.MaxTokens < 1 || *c.MaxTokens > 4000) {
		errs["max_tokens"] = "Kies 1 tot 4000."
	}
	if c.Reasoning != nil && !slices.Contains(efforts, c.Reasoning.Effort) {
		errs["reasoning"] = "Kies minimal, low, medium of high."
	}
	if c.ResponseFormat != nil && c.ResponseFormat.Type != "json_object" && c.ResponseFormat.Type != "text" {
		errs["response_format"] = "Kies json_object of text."
	}
	if utf8.RuneCountInString(c.Session) > 40 {
		errs["session"] = "Hooguit 40 tekens."
	}
	return errs
}

// chat is POST /v1/device/ai/chat: een gesprek met het gespreksmodel van de organisatie.
func (s *Service) chat(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := auth.MustFromContext(ctx)
	if err := s.limit(w, id.DeviceID); err != nil {
		return err
	}
	var req chatRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if errs := req.validate(); len(errs) > 0 {
		return httpx.Validation(errs)
	}
	settings, err := s.settingsFor(ctx)
	if err != nil {
		return err
	}
	// Nooit tegenhouden door het budget; alleen een waarschuwing in de header.
	s.budgetWarning(ctx, w, settings)
	if s.Upstream == nil {
		return errNoAI()
	}
	stream := req.Stream == nil || *req.Stream
	maxTokens := 1000
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	effort := settings.ReasoningEffort
	if req.Reasoning != nil {
		effort = req.Reasoning.Effort
	}
	body := map[string]any{
		"model":      settings.ChatModel,
		"messages":   req.Messages,
		"stream":     stream,
		"max_tokens": maxTokens,
		"reasoning":  map[string]any{"effort": effort},
		"usage":      map[string]any{"include": true},
	}
	if len(req.Tools) > 0 {
		body["tools"] = req.Tools
	}
	if req.ResponseFormat != nil {
		body["response_format"] = map[string]any{"type": req.ResponseFormat.Type}
	}
	rec := UsageRecord{Purpose: PurposeChat, Model: settings.ChatModel}
	start := s.Now()
	resp, err := s.Upstream.Post(ctx, "/chat/completions", body, settings.ZDROnly)
	if err != nil {
		rec.Status, rec.Latency = StatusError, time.Since(start)
		if errors.Is(err, context.Canceled) {
			rec.Status = StatusAborted
		}
		s.record(ctx, rec)
		return upstreamError(err)
	}
	defer resp.Body.Close()
	if stream {
		meta := relayStream(w, resp.Body)
		rec = rec.withMeta(meta)
		rec.Latency = time.Since(start)
		s.record(ctx, rec)
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		rec.Status, rec.Latency = StatusAborted, time.Since(start)
		s.record(ctx, rec)
		return upstreamError(err)
	}
	var meta streamMeta
	meta.absorb(data)
	meta.done = true
	rec = rec.withMeta(meta)
	rec.Latency = time.Since(start)
	s.record(ctx, rec)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

// streamMeta verzamelt uit de stream alleen wat voor de kosten nodig is.
type streamMeta struct {
	id, model, provider string
	usage               Usage
	failed              bool // fout van de aanbieder midden in de stream
	done                bool // [DONE] of volledig gelezen
	aborted             bool // client of upstream weg
}

func (m *streamMeta) absorb(payload []byte) {
	var chunk struct {
		ID       string          `json:"id"`
		Model    string          `json:"model"`
		Provider string          `json:"provider"`
		Usage    *wireUsage      `json:"usage"`
		Error    json.RawMessage `json:"error"`
	}
	if json.Unmarshal(payload, &chunk) != nil {
		return
	}
	if chunk.ID != "" {
		m.id = chunk.ID
	}
	if chunk.Model != "" {
		m.model = chunk.Model
	}
	if chunk.Provider != "" {
		m.provider = chunk.Provider
	}
	if chunk.Usage != nil {
		m.usage = chunk.Usage.toUsage()
	}
	if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		m.failed = true
	}
}

func (r UsageRecord) withMeta(m streamMeta) UsageRecord {
	if m.model != "" {
		r.Model = m.model
	}
	r.Provider, r.GenerationID = m.provider, m.id
	r.InputTokens, r.OutputTokens, r.CostUSD = m.usage.InputTokens, m.usage.OutputTokens, m.usage.CostUSD
	switch {
	case m.failed:
		r.Status = StatusError
	case m.aborted || !m.done:
		r.Status = StatusAborted
	default:
		r.Status = StatusOK
	}
	return r
}

// relayStream geeft Server-Sent Events ongewijzigd door en flusht na elk event. Alleen regels
// die op metadata kunnen wijzen (id, model, usage, error) worden geparseerd.
func relayStream(w http.ResponseWriter, body io.Reader) streamMeta {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	_ = rc.Flush()

	var meta streamMeta
	reader := bufio.NewReaderSize(body, 64<<10)
	needID := true
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if payload, ok := bytes.CutPrefix(trimmed, []byte("data:")); ok {
				payload = bytes.TrimSpace(payload)
				switch {
				case bytes.Equal(payload, []byte("[DONE]")):
					meta.done = true
				case needID || bytes.Contains(payload, []byte(`"usage"`)) || bytes.Contains(payload, []byte(`"error"`)):
					meta.absorb(payload)
					needID = meta.id == ""
				}
			}
			if _, werr := w.Write(line); werr != nil {
				meta.aborted = true
				return meta
			}
			if len(trimmed) == 0 {
				if rc.Flush() != nil {
					meta.aborted = true
					return meta
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				meta.done = meta.done || !meta.failed
			} else {
				meta.aborted = true
			}
			_ = rc.Flush()
			return meta
		}
	}
}

// --- spraak naar tekst ----------------------------------------------------------------------

// MaxAudioSeconds is de langste opname die naar de spraakherkenning mag.
const MaxAudioSeconds = 60

type transcribeRequest struct {
	InputAudio struct {
		Data   string `json:"data"`
		Format string `json:"format"`
	} `json:"input_audio"`
	Language string `json:"language"`
}

// wavDuration leest de duur uit een WAV-kop (RIFF, chunk fmt en data).
func wavDuration(wav []byte) (time.Duration, bool) {
	if len(wav) < 12 || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return 0, false
	}
	var byteRate uint32
	pos := 12
	for pos+8 <= len(wav) {
		id := string(wav[pos : pos+4])
		size := int(binary.LittleEndian.Uint32(wav[pos+4 : pos+8]))
		start := pos + 8
		switch id {
		case "fmt ":
			if start+12 > len(wav) {
				return 0, false
			}
			byteRate = binary.LittleEndian.Uint32(wav[start+8 : start+12])
		case "data":
			if byteRate == 0 {
				return 0, false
			}
			if start+size > len(wav) {
				size = len(wav) - start // afgekapte kop (streaming-WAV): tel wat er is
			}
			return time.Duration(float64(size) / float64(byteRate) * float64(time.Second)), true
		}
		pos = start + size + size%2
	}
	return 0, false
}

// transcribe is POST /v1/device/ai/transcribe.
func (s *Service) transcribe(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := auth.MustFromContext(ctx)
	if err := s.limit(w, id.DeviceID); err != nil {
		return err
	}
	var req transcribeRequest
	// 60 s WAV op 16 kHz is ~1,9 MB, in base64 ~2,6 MB.
	if err := decodeLimited(w, r, &req, 4<<20); err != nil {
		return err
	}
	if req.Language == "" {
		req.Language = "nl"
	}
	errs := map[string]string{}
	if req.InputAudio.Format != "wav" {
		errs["input_audio.format"] = "Alleen wav wordt ondersteund."
	}
	if req.Language != "nl" && req.Language != "en" {
		errs["language"] = "Kies nl of en."
	}
	wav, err := base64.StdEncoding.DecodeString(req.InputAudio.Data)
	if err != nil || len(wav) == 0 {
		errs["input_audio.data"] = "De audio is geen geldige base64."
	}
	var dur time.Duration
	if len(errs) == 0 {
		var ok bool
		if dur, ok = wavDuration(wav); !ok {
			errs["input_audio.data"] = "De audio is geen geldig WAV-bestand."
		}
	}
	if len(errs) > 0 {
		return httpx.Validation(errs)
	}
	if dur > MaxAudioSeconds*time.Second {
		return httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "De opname is langer dan 60 seconden.")
	}
	settings, err := s.settingsFor(ctx)
	if err != nil {
		return err
	}
	// Nooit tegenhouden door het budget; alleen een waarschuwing in de header.
	s.budgetWarning(ctx, w, settings)
	if s.Upstream == nil {
		return errNoAI()
	}
	rec := UsageRecord{Purpose: PurposeTranscription, Model: settings.TranscriptionModel, AudioMS: int(dur / time.Millisecond)}
	start := s.Now()
	resp, err := s.Upstream.Post(ctx, "/audio/transcriptions", map[string]any{
		"model":       settings.TranscriptionModel,
		"input_audio": map[string]any{"data": req.InputAudio.Data, "format": "wav"},
		"language":    req.Language,
	}, settings.ZDROnly)
	if err != nil {
		rec.Status, rec.Latency = StatusError, time.Since(start)
		s.record(ctx, rec)
		return upstreamError(err)
	}
	defer resp.Body.Close()
	var out struct {
		Text  string     `json:"text"`
		Usage *wireUsage `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		rec.Status, rec.Latency = StatusError, time.Since(start)
		s.record(ctx, rec)
		return upstreamError(err)
	}
	rec.CostUSD, rec.Latency = out.Usage.toUsage().CostUSD, time.Since(start)
	s.record(ctx, rec)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"text": out.Text})
	return nil
}

// --- tekst naar spraak ----------------------------------------------------------------------

type speechRequest struct {
	Input          string   `json:"input"`
	Voice          string   `json:"voice"`
	Speed          *float64 `json:"speed"`
	ResponseFormat string   `json:"response_format"`
	Purpose        string   `json:"purpose"`
}

// speech is POST /v1/device/ai/speech: geeft 16-bit mono PCM op 24 kHz terug.
func (s *Service) speech(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := auth.MustFromContext(ctx)
	if err := s.limit(w, id.DeviceID); err != nil {
		return err
	}
	var req speechRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if req.Purpose == "" {
		req.Purpose = PurposeSpeech
	}
	if req.ResponseFormat == "" {
		req.ResponseFormat = "pcm"
	}
	errs := map[string]string{}
	if n := utf8.RuneCountInString(req.Input); n < 1 || n > 1000 {
		errs["input"] = "Stuur 1 tot 1000 tekens."
	}
	if req.Voice != "" && !voicePattern.MatchString(req.Voice) {
		errs["voice"] = "Een stemnaam bestaat uit 2 tot 30 letters."
	}
	if req.Speed != nil && (*req.Speed < 0.6 || *req.Speed > 1.3) {
		errs["speed"] = "Kies een snelheid van 0,6 tot 1,3."
	}
	if req.ResponseFormat != "pcm" {
		errs["response_format"] = "Alleen pcm wordt ondersteund."
	}
	if req.Purpose != PurposeSpeech && req.Purpose != PurposeFiller {
		errs["purpose"] = "Kies spraak of vulzin."
	}
	if len(errs) > 0 {
		return httpx.Validation(errs)
	}
	settings, err := s.settingsFor(ctx)
	if err != nil {
		return err
	}
	// Nooit tegenhouden door het budget; alleen een waarschuwing in de header.
	s.budgetWarning(ctx, w, settings)
	if s.Upstream == nil {
		return errNoAI()
	}
	voice := req.Voice
	if voice == "" {
		voice = settings.SpeechVoice
	}
	body := map[string]any{"model": settings.SpeechModel, "input": req.Input, "voice": voice, "response_format": "pcm"}
	if req.Speed != nil {
		body["speed"] = *req.Speed
	}
	rec := UsageRecord{Purpose: req.Purpose, Model: settings.SpeechModel, Characters: utf8.RuneCountInString(req.Input)}
	start := s.Now()
	resp, err := s.Upstream.Post(ctx, "/audio/speech", body, settings.ZDROnly)
	if err != nil {
		rec.Status, rec.Latency = StatusError, time.Since(start)
		s.record(ctx, rec)
		return upstreamError(err)
	}
	defer resp.Body.Close()
	// Het spraakeindpunt geeft alleen audio terug, zonder kosten. Zodra de aanbieder het verzoek
	// heeft aangenomen telt de geschatte prijs per teken mee in ai_usage (en dus in het budget),
	// ook als de verbinding met de Pi halverwege wegvalt.
	rec.CostUSD = s.speechCost(rec.Characters)
	w.Header().Set("Content-Type", "audio/pcm")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	rec.Status = StatusOK
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				rec.Status = StatusAborted
				break
			}
			_ = rc.Flush()
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				rec.Status = StatusAborted
			}
			break
		}
	}
	rec.Latency = time.Since(start)
	s.record(ctx, rec)
	return nil
}

// --- herinneringen ----------------------------------------------------------------------------

type memoryRequest struct {
	Messages []chatMessage `json:"messages"`
}

// memory is POST /v1/device/ai/memory: herinneringen bijwerken met het geheugenmodel.
// De herinneringen blijven op de Pi; de gateway geeft alleen het antwoord van het model terug.
func (s *Service) memory(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id := auth.MustFromContext(ctx)
	if err := s.limit(w, id.DeviceID); err != nil {
		return err
	}
	var req memoryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if n := len(req.Messages); n < 1 || n > 4 {
		return httpx.Validation(map[string]string{"messages": "Stuur 1 tot 4 berichten."})
	}
	msgs := make([]Message, 0, len(req.Messages))
	for _, m := range req.Messages {
		text, ok := m.Content.text()
		if (m.Role != "system" && m.Role != "user") || !ok {
			return httpx.Validation(map[string]string{"messages": "Alleen system- en user-berichten met tekst."})
		}
		msgs = append(msgs, Message{Role: m.Role, Content: text})
	}
	settings, err := s.settingsFor(ctx)
	if err != nil {
		return err
	}
	// Nooit tegenhouden door het budget; alleen een waarschuwing in de header.
	s.budgetWarning(ctx, w, settings)
	if s.Upstream == nil {
		return errNoAI()
	}
	rec := UsageRecord{Purpose: PurposeMemory, Model: settings.MemoryModel}
	start := s.Now()
	resp, err := s.Upstream.Chat(ctx, ChatRequest{Model: settings.MemoryModel, Messages: msgs, MaxTokens: 1500,
		JSON: true, Effort: settings.ReasoningEffort, AllowNonZDR: !settings.ZDROnly})
	rec.Latency = time.Since(start)
	if err != nil {
		rec.Status = StatusError
		s.record(ctx, rec)
		return upstreamError(err)
	}
	s.record(ctx, rec.FromResponse(resp))
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"content": resp.Content})
	return nil
}

// --- vulzinnen --------------------------------------------------------------------------------

// FillersVersion gaat omhoog bij elke wijziging van de zinnen; de Pi maakt dan nieuwe audio.
const FillersVersion = 1

// Fillers zijn korte zinnen die de slingbag zegt terwijl de AI nog werkt. Ze worden één keer
// vooraf als audio gemaakt, zodat er geen extra wachttijd of kosten per gesprek zijn.
var Fillers = map[string][]string{
	"nl": {
		"Ik ben het voor je aan het uitzoeken.",
		"Even nadenken.",
		"Een ogenblikje.",
		"Ik zoek het even voor je op.",
		"Momentje, ik denk even mee.",
	},
	"en": {
		"I'm looking into it for you.",
		"Let me think for a moment.",
		"Just a moment.",
		"Let me check that for you.",
		"One moment, I'm thinking.",
	},
}

func (s *Service) fillers(w http.ResponseWriter, r *http.Request) error {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"version":  FillersVersion,
		"phrases":  Fillers,
		"delay_ms": s.FillerDelayMS,
	})
	return nil
}
