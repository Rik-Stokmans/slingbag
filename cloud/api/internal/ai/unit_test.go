package ai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

// makeWAV maakt een WAV van seconds seconden stilte (16 kHz, mono, 16 bit).
func makeWAV(seconds float64) []byte {
	const rate, channels, bits = 16000, 1, 16
	n := int(seconds * rate * channels * bits / 8)
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+n))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&b, binary.LittleEndian, uint32(rate))
	_ = binary.Write(&b, binary.LittleEndian, uint32(rate*channels*bits/8))
	_ = binary.Write(&b, binary.LittleEndian, uint16(channels*bits/8))
	_ = binary.Write(&b, binary.LittleEndian, uint16(bits))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(n))
	b.Write(make([]byte, n))
	return b.Bytes()
}

func TestWavDuration(t *testing.T) {
	if d, ok := wavDuration(makeWAV(2.5)); !ok || d != 2500*time.Millisecond {
		t.Fatalf("2,5 s: %v %v", d, ok)
	}
	if _, ok := wavDuration([]byte("geen wav")); ok {
		t.Fatal("onzin is geen wav")
	}
	// Kop zonder fmt-chunk.
	bad := append([]byte("RIFF\x00\x00\x00\x00WAVEdata\x04\x00\x00\x00"), 0, 0, 0, 0)
	if _, ok := wavDuration(bad); ok {
		t.Fatal("wav zonder fmt hoort te falen")
	}
}

func TestLimiter(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	l := NewLimiter(60, 2, func() time.Time { return now })
	for i := 0; i < 2; i++ {
		if ok, _ := l.Allow("a"); !ok {
			t.Fatalf("verzoek %d binnen de buffer geweigerd", i)
		}
	}
	ok, wait := l.Allow("a")
	if ok || wait <= 0 || wait > time.Second {
		t.Fatalf("derde verzoek: ok=%v wacht=%v", ok, wait)
	}
	if ok, _ := l.Allow("b"); !ok {
		t.Fatal("andere sleutel heeft een eigen buffer")
	}
	now = now.Add(1100 * time.Millisecond)
	if ok, _ := l.Allow("a"); !ok {
		t.Fatal("na een seconde is er weer een token")
	}
}

func TestCatalogAndApply(t *testing.T) {
	defaults := DefaultSettings(config.Config{})
	if defaults.ChatModel != ModelSonnet || defaults.MemoryModel != ModelSonnet || !defaults.ZDROnly {
		t.Fatalf("standaard: %+v", defaults)
	}
	cat := Catalog(defaults)
	if !Allowed(cat, TaskChat, ModelHaiku) || !Allowed(cat, TaskMemory, ModelHaiku) {
		t.Fatal("haiku moet kiesbaar zijn voor gesprek en geheugen")
	}
	if Allowed(cat, TaskSpeech, ModelHaiku) || Allowed(cat, TaskChat, "openai/gpt-9") {
		t.Fatal("alleen modellen uit de lijst, per taak")
	}
	haiku, bad, voice := ModelHaiku, "openai/gpt-9", "Kore"
	next, errs := SettingsInput{ChatModel: &haiku, SpeechVoice: &voice}.Apply(defaults, cat)
	if len(errs) != 0 || next.ChatModel != ModelHaiku || next.MemoryModel != ModelSonnet || next.SpeechVoice != "Kore" {
		t.Fatalf("toepassen: %+v %v", next, errs)
	}
	_, errs = SettingsInput{TrendsModel: &bad}.Apply(defaults, cat)
	if errs["trends_model"] == "" {
		t.Fatal("onbekend model hoort geweigerd te worden")
	}
	// Een ander standaardmodel uit de configuratie is automatisch toegestaan.
	custom := DefaultSettings(config.Config{DefaultChatModel: "mistralai/mistral-large"})
	if !Allowed(Catalog(custom), TaskChat, "mistralai/mistral-large") {
		t.Fatal("standaardmodel uit de configuratie hoort in de lijst")
	}
	var in SettingsInput
	if err := json.Unmarshal([]byte(`{"monthly_budget_eur": null}`), &in); err != nil || !in.MonthlyBudgetEUR.Set || in.MonthlyBudgetEUR.Value != nil {
		t.Fatalf("null-budget: %+v %v", in, err)
	}
}

// TestOpenRouterChat controleert de client tegen een nep-upstream: aanbiedersregel, sleutel,
// tool-aanroepen en kosten uit usage.
func TestOpenRouterChat(t *testing.T) {
	fixture, _ := os.ReadFile("testdata/chat_tools.json")
	var got map[string]any
	var authz string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		authz = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(fixture)
	}))
	defer srv.Close()

	or := NewOpenRouter(srv.URL, "sk-test")
	resp, err := or.Chat(context.Background(), ChatRequest{Model: ModelHaiku, Messages: []Message{{Role: "user", Content: "Vraag"}},
		Tools:     []Tool{{Type: "function", Function: FunctionDef{Name: "top_categorieen", Parameters: json.RawMessage(`{"type":"object"}`)}}},
		MaxTokens: 500, Effort: "low"})
	if err != nil {
		t.Fatal(err)
	}
	if authz != "Bearer sk-test" {
		t.Fatalf("Authorization: %q", authz)
	}
	prov, _ := got["provider"].(map[string]any)
	if prov["zdr"] != true || prov["data_collection"] != "deny" {
		t.Fatalf("provider: %v", got["provider"])
	}
	if got["model"] != ModelHaiku || got["max_tokens"] != float64(500) {
		t.Fatalf("body: %v", got)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Function.Name != "top_categorieen" || resp.ToolCalls[0].Function.Arguments != `{"aantal":3}` {
		t.Fatalf("tool calls: %+v", resp.ToolCalls)
	}
	if resp.Usage.InputTokens != 1500 || resp.Usage.OutputTokens != 40 || resp.Usage.CostUSD != 0.0051 || resp.GenerationID != "gen-1764498100-def" {
		t.Fatalf("usage: %+v", resp)
	}
}

func TestOpenRouterErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"geheim detail"}}`, http.StatusBadGateway)
	}))
	defer srv.Close()
	_, err := NewOpenRouter(srv.URL, "sk").Chat(context.Background(), ChatRequest{Model: ModelSonnet})
	var up *UpstreamError
	if !errors.As(err, &up) || up.Status != 502 || !errors.Is(err, ErrUnavailable) || strings.Contains(err.Error(), "geheim") {
		t.Fatalf("fout: %v", err)
	}
	if _, err := NewLLM("", "").Chat(context.Background(), ChatRequest{Model: ModelSonnet}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("zonder sleutel: %v", err)
	}
}

func TestRelayStreamMeta(t *testing.T) {
	fixture, _ := os.ReadFile("testdata/chat_stream.sse")
	rec := httptest.NewRecorder()
	meta := relayStream(rec, bytes.NewReader(fixture))
	if !bytes.Equal(rec.Body.Bytes(), fixture) {
		t.Fatal("de stream moet ongewijzigd doorgegeven worden")
	}
	if !meta.done || meta.failed || meta.aborted || meta.id != "gen-1764498000-abc" || meta.provider != "Anthropic" ||
		meta.usage.CostUSD != 0.002571 || meta.usage.InputTokens != 812 {
		t.Fatalf("meta: %+v", meta)
	}
	// Fout midden in de stream.
	rec = httptest.NewRecorder()
	meta = relayStream(rec, strings.NewReader("data: {\"id\":\"x\",\"choices\":[]}\n\ndata: {\"error\":{\"message\":\"stuk\"}}\n\n"))
	if !meta.failed {
		t.Fatalf("fout niet herkend: %+v", meta)
	}
	if r := (UsageRecord{}).withMeta(meta); r.Status != StatusError {
		t.Fatalf("status: %s", r.Status)
	}
	// Afgebroken lezen.
	meta = relayStream(httptest.NewRecorder(), io.MultiReader(strings.NewReader("data: {\"id\":\"y\"}\n\n"), errReader{}))
	if !meta.aborted {
		t.Fatalf("afbreken niet herkend: %+v", meta)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("verbinding weg") }

func TestFakeLLM(t *testing.T) {
	f := (&FakeLLM{}).Push(ChatResponse{Content: "een"}).PushError(ErrUnavailable)
	r, err := f.Chat(context.Background(), ChatRequest{Model: "m"})
	if err != nil || r.Content != "een" || r.Model != "m" {
		t.Fatalf("eerste: %+v %v", r, err)
	}
	if _, err := f.Chat(context.Background(), ChatRequest{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("tweede: %v", err)
	}
	if _, err := f.Chat(context.Background(), ChatRequest{}); err == nil {
		t.Fatal("lege wachtrij hoort een fout te geven")
	}
	if len(f.Requests()) != 3 {
		t.Fatal("verzoeken worden onthouden")
	}
}
