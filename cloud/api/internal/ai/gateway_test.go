package ai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// upstreamCall is één verzoek dat de nep-OpenRouter ontving.
type upstreamCall struct {
	Path string
	Auth string
	Body map[string]any
}

// fakeUpstream is een nep-OpenRouter (httptest). Er gaat nooit een verzoek naar de echte API.
type fakeUpstream struct {
	*httptest.Server
	mu      sync.Mutex
	calls   []upstreamCall
	handler func(w http.ResponseWriter, r *http.Request, body map[string]any)
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	f := &fakeUpstream{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.calls = append(f.calls, upstreamCall{Path: r.URL.Path, Auth: r.Header.Get("Authorization"), Body: body})
		h := f.handler
		f.mu.Unlock()
		if h == nil {
			http.Error(w, "geen handler", http.StatusInternalServerError)
			return
		}
		h(w, r, body)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeUpstream) set(h func(w http.ResponseWriter, r *http.Request, body map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

func (f *fakeUpstream) last(t *testing.T) upstreamCall {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("de nep-upstream kreeg geen verzoek")
	}
	return f.calls[len(f.calls)-1]
}

func (f *fakeUpstream) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// world is een organisatie met medewerker, cliënt en apparaat, plus een draaiende API.
type world struct {
	db       *testdb.DB
	svc      *Service
	handler  http.Handler
	up       *fakeUpstream
	dev      *auth.DevIssuer
	signer   signing.Signer
	org      string
	user     string
	client   string
	device   string
	devToken string
}

func seed(t *testing.T, d *testdb.DB, slug string) (org, user, client, device string) {
	t.Helper()
	ctx := context.Background()
	pub := make([]byte, 32)
	_, _ = rand.Read(pub)
	err := d.Admin.QueryRow(ctx, `WITH o AS (INSERT INTO organisations (name, slug) VALUES ($1, $1) RETURNING id),
		u AS (INSERT INTO users (oidc_issuer, oidc_subject, email) VALUES ('https://dev', $1, $1 || '@example.org') RETURNING id),
		m AS (INSERT INTO memberships (org_id, user_id, role) SELECT o.id, u.id, 'admin' FROM o, u RETURNING org_id),
		c AS (INSERT INTO clients (org_id, code, display_name) SELECT id, 'C-0001', 'Cliënt' FROM o RETURNING id, org_id),
		dv AS (INSERT INTO devices (org_id, client_id, public_key, key_fingerprint) SELECT org_id, id, $2, '0123456789abcdef' FROM c RETURNING id)
		SELECT (SELECT id FROM o)::text, (SELECT id FROM u)::text, (SELECT id FROM c)::text, (SELECT id FROM dv)::text`,
		slug, pub).Scan(&org, &user, &client, &device)
	if err != nil {
		t.Fatal(err)
	}
	return
}

func newWorld(t *testing.T) *world {
	t.Helper()
	d := testdb.New(t)
	w := &world{db: d, up: newFakeUpstream(t)}
	w.org, w.user, w.client, w.device = seed(t, d, "zorg-a")

	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	w.signer = signing.Signer{KeyID: "cloud-test", Key: ed25519.NewKeyFromSeed(seed)}
	w.dev = auth.NewDevIssuer("geheim-voor-tests")
	cfg, err := config.Load(func(k string) string {
		return map[string]string{"API_ENV": "test", "OPENROUTER_API_KEY": "sk-test", "OPENROUTER_BASE_URL": w.up.URL}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	deps := &app.Deps{Config: cfg, Log: slog.New(slog.DiscardHandler), DB: d.App, Auth: &auth.StaffAuthenticator{Dev: w.dev},
		Devices: auth.DBDeviceLookup{Pool: d.App}, Dev: w.dev, Signer: w.signer,
		Keys: signing.KeySet{w.signer.KeyID: w.signer.Public()}, Now: time.Now}
	w.svc = NewService(deps, func(string) string { return "" })
	mux := http.NewServeMux()
	w.svc.Routes(mux, deps)
	w.handler = httpx.Chain(mux, httpx.RequestIDs(deps.Log), httpx.Recover)
	w.devToken = w.deviceToken(t, w.org, w.device, w.client)
	return w
}

func (w *world) deviceToken(t *testing.T, org, device, client string) string {
	now := time.Now()
	tok, err := w.signer.IssueDeviceToken(signing.DeviceClaims{DeviceID: device, OrgID: org, ClientID: client,
		IssuedAt: signing.FormatTime(now.Add(-time.Minute)), Expires: signing.FormatTime(now.Add(15 * time.Minute))})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (w *world) staffToken(t *testing.T, role string) string {
	tok, _, err := w.dev.Issue(auth.Identity{Kind: auth.KindStaff, UserID: w.user, OrgID: w.org, Role: role})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (w *world) do(t *testing.T, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	w.handler.ServeHTTP(rec, req)
	return rec
}

type usageRow struct {
	Purpose, Model, Status  string
	Device, Client, User    *string
	Provider, Generation    *string
	In, Out, AudioMS, Chars *int
	Cost                    float64
}

func (w *world) usage(t *testing.T) []usageRow {
	t.Helper()
	rows, err := w.db.Admin.Query(context.Background(), `SELECT purpose, model, status, device_id::text, client_id::text,
		user_id::text, provider, generation_id, input_tokens, output_tokens, audio_ms, characters, cost_usd::float8
		FROM ai_usage ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []usageRow
	for rows.Next() {
		var u usageRow
		if err := rows.Scan(&u.Purpose, &u.Model, &u.Status, &u.Device, &u.Client, &u.User, &u.Provider, &u.Generation,
			&u.In, &u.Out, &u.AudioMS, &u.Chars, &u.Cost); err != nil {
			t.Fatal(err)
		}
		out = append(out, u)
	}
	return out
}

func checkPolicy(t *testing.T, call upstreamCall) {
	t.Helper()
	prov, _ := call.Body["provider"].(map[string]any)
	if prov["zdr"] != true || prov["data_collection"] != "deny" || len(prov) != 2 {
		t.Fatalf("aanbiedersregel ontbreekt of klopt niet: %v", call.Body["provider"])
	}
	if call.Auth != "Bearer sk-test" {
		t.Fatalf("sleutel: %q", call.Auth)
	}
}

// De Pi (0.5.1+) stuurt de systeemprompt als tekstdeel met cache_control voor de promptcache van
// Anthropic. Dat moet ongewijzigd naar OpenRouter; andere soorten delen weigert de gateway.
func TestChatContentPartsWithCacheControl(t *testing.T) {
	w := newWorld(t)
	fixture, _ := os.ReadFile("testdata/chat_stream.sse")
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "text/event-stream")
		_, _ = rw.Write(fixture)
	})
	system := []map[string]any{{"type": "text", "text": "Je bent de hulpknop.", "cache_control": map[string]any{"type": "ephemeral"}}}
	rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "system", "content": system}, {"role": "user", "content": "Welke dag is het?"},
			{"role": "assistant", "content": nil, "tool_calls": []map[string]any{{"id": "c1", "type": "function",
				"function": map[string]any{"name": "klok", "arguments": "{}"}}}},
			{"role": "tool", "tool_call_id": "c1", "content": "maandag"}},
		"stream": true, "max_tokens": 200,
	})
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	msgs := w.up.last(t).Body["messages"].([]any)
	first := msgs[0].(map[string]any)["content"].([]any)[0].(map[string]any)
	if first["text"] != "Je bent de hulpknop." || first["cache_control"].(map[string]any)["type"] != "ephemeral" {
		t.Fatalf("tekstdeel niet ongewijzigd doorgegeven: %v", msgs[0])
	}
	if msgs[2].(map[string]any)["content"] != nil || msgs[1].(map[string]any)["content"] != "Welke dag is het?" {
		t.Fatalf("null- of tekstinhoud veranderd: %v", msgs)
	}

	for _, bad := range []any{
		[]map[string]any{{"type": "image_url", "image_url": map[string]any{"url": "https://x"}}},
		[]map[string]any{{"type": "text", "text": "x", "cache_control": map[string]any{"type": "altijd"}}},
		[]map[string]any{},
		42,
	} {
		rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{
			"messages": []map[string]any{{"role": "user", "content": bad}}})
		if rec.Code != 422 {
			t.Fatalf("inhoud %v: %d, verwacht 422", bad, rec.Code)
		}
	}

	// Het geheugen voegt tekstdelen samen tot gewone tekst.
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"id":"gen-m","model":"anthropic/claude-sonnet-5.5","choices":[{"message":{"role":"assistant","content":"{}"}}],"usage":{"prompt_tokens":5,"completion_tokens":1,"cost":0.0001}}`))
	})
	rec = w.do(t, "POST", "/v1/device/ai/memory", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "user", "content": []map[string]any{{"type": "text", "text": "Deel een."}, {"type": "text", "text": "Deel twee."}}}}})
	if rec.Code != 200 {
		t.Fatalf("geheugen: %d %s", rec.Code, rec.Body.String())
	}
	if got := w.up.last(t).Body["messages"].([]any)[0].(map[string]any)["content"]; got != "Deel een.\nDeel twee." {
		t.Fatalf("geheugen kreeg %q", got)
	}
}

func TestChatStreamPassthroughAndCost(t *testing.T) {
	w := newWorld(t)
	fixture, _ := os.ReadFile("testdata/chat_stream.sse")
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "text/event-stream")
		_, _ = rw.Write(fixture)
	})
	rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "system", "content": "Je bent de hulpknop."}, {"role": "user", "content": "Welke dag is het?"}},
		"session":  "s-8f2a",
	})
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("status %d %s", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), fixture) {
		t.Fatalf("stream is niet ongewijzigd doorgegeven:\n%s", rec.Body.String())
	}
	call := w.up.last(t)
	checkPolicy(t, call)
	if call.Path != "/chat/completions" || call.Body["model"] != ModelSonnet || call.Body["stream"] != true {
		t.Fatalf("upstream-body: %v", call.Body)
	}
	if _, leaked := call.Body["session"]; leaked {
		t.Fatal("session hoort niet naar OpenRouter")
	}
	if eff := call.Body["reasoning"].(map[string]any)["effort"]; eff != "low" {
		t.Fatalf("reasoning: %v", eff)
	}
	u := w.usage(t)
	if len(u) != 1 {
		t.Fatalf("verwacht één kostenregel, kreeg %d", len(u))
	}
	got := u[0]
	if got.Purpose != PurposeChat || got.Status != StatusOK || got.Cost != 0.002571 || *got.In != 812 || *got.Out != 9 ||
		*got.Device != w.device || *got.Client != w.client || got.User != nil || *got.Generation != "gen-1764498000-abc" ||
		*got.Provider != "Anthropic" {
		t.Fatalf("kostenregel: %+v", got)
	}
}

// TestChatStreamIsIncremental bewijst dat events doorkomen voordat de upstream klaar is.
func TestChatStreamIsIncremental(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(rw, "data: {\"id\":\"gen-x\",\"choices\":[{\"delta\":{\"content\":\"Even\"}}]}\n\n")
		rw.(http.Flusher).Flush()
		<-release
		fmt.Fprint(rw, "data: {\"id\":\"gen-x\",\"choices\":[],\"usage\":{\"prompt_tokens\":5,\"completion_tokens\":1,\"cost\":0.0001}}\n\ndata: [DONE]\n\n")
	})
	api := httptest.NewServer(w.handler)
	defer api.Close()
	req, _ := http.NewRequest("POST", api.URL+"/v1/device/ai/chat",
		strings.NewReader(`{"messages":[{"role":"user","content":"Hallo"}]}`))
	req.Header.Set("Authorization", "Bearer "+w.devToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	first, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(first, `"Even"`) {
		t.Fatalf("eerste event niet direct doorgegeven: %q %v", first, err)
	}
	close(release)
	rest, _ := io.ReadAll(reader)
	if !strings.Contains(string(rest), "[DONE]") {
		t.Fatalf("einde ontbreekt: %s", rest)
	}
	waitFor(t, func() bool { return len(w.usage(t)) == 1 })
	if u := w.usage(t)[0]; u.Cost != 0.0001 || u.Status != StatusOK {
		t.Fatalf("kostenregel: %+v", u)
	}
}

func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("voorwaarde niet op tijd bereikt")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestChatNonStreamAndHaikuSetting(t *testing.T) {
	w := newWorld(t)
	fixture, _ := os.ReadFile("testdata/memory.json")
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(fixture)
	})
	// Haiku kiezen kan alleen een beheerder.
	if rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleBegeleider), map[string]any{"chat_model": ModelHaiku}); rec.Code != 403 {
		t.Fatalf("begeleider mag geen AI-instellingen wijzigen: %d", rec.Code)
	}
	if rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"chat_model": "openai/gpt-9"}); rec.Code != 422 {
		t.Fatalf("onbekend model: %d %s", rec.Code, rec.Body.String())
	}
	rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"chat_model": ModelHaiku, "monthly_budget_eur": 25})
	if rec.Code != 200 {
		t.Fatalf("instellingen: %d %s", rec.Code, rec.Body.String())
	}
	var s Settings
	_ = json.Unmarshal(rec.Body.Bytes(), &s)
	if s.ChatModel != ModelHaiku || s.MemoryModel != ModelSonnet || s.MonthlyBudgetEUR == nil || *s.MonthlyBudgetEUR != 25 || !s.ZDROnly {
		t.Fatalf("opgeslagen: %+v", s)
	}
	rec = w.do(t, "GET", "/v1/ai/settings", w.staffToken(t, auth.RoleReadOnly), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ModelHaiku) {
		t.Fatalf("lezen: %d %s", rec.Code, rec.Body.String())
	}
	var audits int
	_ = w.db.Admin.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action = 'ai.settings.update'`).Scan(&audits)
	if audits != 1 {
		t.Fatalf("auditregels: %d", audits)
	}

	rec = w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "Hallo"}}, "stream": false, "max_tokens": 200,
	})
	if rec.Code != 200 || !bytes.Equal(rec.Body.Bytes(), fixture) {
		t.Fatalf("niet-stream: %d %s", rec.Code, rec.Body.String())
	}
	call := w.up.last(t)
	checkPolicy(t, call)
	if call.Body["model"] != ModelHaiku || call.Body["stream"] != false || call.Body["max_tokens"] != float64(200) {
		t.Fatalf("upstream-body: %v", call.Body)
	}
	if u := w.usage(t); len(u) != 1 || u[0].Cost != 0.0068 || u[0].Purpose != PurposeChat {
		t.Fatalf("kosten: %+v", u)
	}
}

func TestChatValidationAndErrors(t *testing.T) {
	w := newWorld(t)
	if rec := w.do(t, "POST", "/v1/device/ai/chat", "", map[string]any{"messages": []any{}}); rec.Code != 401 {
		t.Fatalf("zonder token: %d", rec.Code)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.staffToken(t, auth.RoleAdmin), map[string]any{}); rec.Code != 401 {
		t.Fatalf("medewerkerstoken is geen apparaattoken: %d", rec.Code)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{"messages": []any{}}); rec.Code != 422 {
		t.Fatalf("lege berichten: %d", rec.Code)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{"messages": []map[string]any{{"role": "user", "content": "x"}},
		"model": "openai/gpt-9"}); rec.Code != 400 {
		t.Fatalf("model kiezen mag het apparaat niet: %d", rec.Code)
	}
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		http.Error(rw, `{"error":{"message":"kapot"}}`, http.StatusInternalServerError)
	})
	rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{"messages": []map[string]any{{"role": "user", "content": "x"}}})
	if rec.Code != 503 || strings.Contains(rec.Body.String(), "kapot") {
		t.Fatalf("upstreamfout: %d %s", rec.Code, rec.Body.String())
	}
	if u := w.usage(t); len(u) != 1 || u[0].Status != StatusError {
		t.Fatalf("mislukte aanroep hoort als fout in ai_usage: %+v", u)
	}
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		http.Error(rw, "druk", http.StatusTooManyRequests)
	})
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{"messages": []map[string]any{{"role": "user", "content": "x"}}}); rec.Code != 429 {
		t.Fatalf("429 van upstream: %d", rec.Code)
	}
	// Zonder sleutel: 503 en geen verzoek naar buiten.
	w.svc.Upstream = nil
	before := w.up.count()
	if rec := w.do(t, "POST", "/v1/device/ai/chat", w.devToken, map[string]any{"messages": []map[string]any{{"role": "user", "content": "x"}}}); rec.Code != 503 {
		t.Fatalf("zonder sleutel: %d", rec.Code)
	}
	if w.up.count() != before {
		t.Fatal("zonder sleutel mag er geen verzoek naar buiten")
	}
}

func TestDeviceRateLimit(t *testing.T) {
	w := newWorld(t)
	now := time.Now()
	w.svc.Limiter = NewLimiter(60, 2, func() time.Time { return now })
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		_, _ = rw.Write([]byte("pcm"))
	})
	for i := 0; i < 2; i++ {
		if rec := w.do(t, "POST", "/v1/device/ai/speech", w.devToken, map[string]any{"input": "Hoi"}); rec.Code != 200 {
			t.Fatalf("verzoek %d: %d", i, rec.Code)
		}
	}
	rec := w.do(t, "POST", "/v1/device/ai/speech", w.devToken, map[string]any{"input": "Hoi"})
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" || !strings.Contains(rec.Body.String(), "te_veel_verzoeken") {
		t.Fatalf("limiet: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	// Een ander apparaat heeft een eigen limiet.
	org2, _, client2, device2 := seed(t, w.db, "zorg-b")
	if rec := w.do(t, "POST", "/v1/device/ai/speech", w.deviceToken(t, org2, device2, client2), map[string]any{"input": "Hoi"}); rec.Code != 200 {
		t.Fatalf("ander apparaat: %d", rec.Code)
	}
}

func TestTranscribe(t *testing.T) {
	w := newWorld(t)
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte(`{"text":"Welke dag is het vandaag?","usage":{"cost":0.00012}}`))
	})
	audio := base64.StdEncoding.EncodeToString(makeWAV(1.5))
	rec := w.do(t, "POST", "/v1/device/ai/transcribe", w.devToken, map[string]any{"input_audio": map[string]any{"data": audio, "format": "wav"}})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != `{"text":"Welke dag is het vandaag?"}` {
		t.Fatalf("transcriptie: %d %s", rec.Code, rec.Body.String())
	}
	call := w.up.last(t)
	checkPolicy(t, call)
	if call.Path != "/audio/transcriptions" || call.Body["model"] != config.DefaultSTTModel || call.Body["language"] != "nl" {
		t.Fatalf("upstream-body: %v", call.Body["model"])
	}
	if ia := call.Body["input_audio"].(map[string]any); ia["data"] != audio || ia["format"] != "wav" {
		t.Fatal("audio niet ongewijzigd doorgegeven")
	}
	u := w.usage(t)
	if len(u) != 1 || u[0].Purpose != PurposeTranscription || *u[0].AudioMS != 1500 || u[0].Cost != 0.00012 {
		t.Fatalf("kosten: %+v", u)
	}
	// Te lang, geen wav, verkeerde taal.
	long := base64.StdEncoding.EncodeToString(makeWAV(61))
	if rec := w.do(t, "POST", "/v1/device/ai/transcribe", w.devToken, map[string]any{"input_audio": map[string]any{"data": long, "format": "wav"}}); rec.Code != 413 {
		t.Fatalf("te lang: %d %s", rec.Code, rec.Body.String())
	}
	if rec := w.do(t, "POST", "/v1/device/ai/transcribe", w.devToken, map[string]any{"input_audio": map[string]any{"data": "bm9nZWVud2F2", "format": "wav"}}); rec.Code != 422 {
		t.Fatalf("geen wav: %d", rec.Code)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/transcribe", w.devToken, map[string]any{"input_audio": map[string]any{"data": audio, "format": "wav"}, "language": "de"}); rec.Code != 422 {
		t.Fatalf("taal: %d", rec.Code)
	}
	if w.up.count() != 1 {
		t.Fatal("ongeldige verzoeken mogen niet naar buiten")
	}
}

func TestSpeechAndFillers(t *testing.T) {
	w := newWorld(t)
	pcm := bytes.Repeat([]byte{1, 2, 3, 4}, 20000)
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "audio/pcm")
		_, _ = rw.Write(pcm)
	})
	rec := w.do(t, "POST", "/v1/device/ai/speech", w.devToken, map[string]any{"input": "Even nadenken.", "purpose": "vulzin", "speed": 0.9})
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "audio/pcm" || !bytes.Equal(rec.Body.Bytes(), pcm) {
		t.Fatalf("spraak: %d %s", rec.Code, rec.Header())
	}
	call := w.up.last(t)
	checkPolicy(t, call)
	if call.Path != "/audio/speech" || call.Body["voice"] != "Achird" || call.Body["response_format"] != "pcm" ||
		call.Body["model"] != config.DefaultTTSModel || call.Body["speed"] != 0.9 {
		t.Fatalf("upstream-body: %v", call.Body)
	}
	// Spraak kost ook geld: het eindpunt geeft geen kosten terug, dus telt de gateway de schatting
	// per teken (standaard 15 dollar per miljoen tekens) mee. Eerder stond hier 0.
	if u := w.usage(t); len(u) != 1 || u[0].Purpose != PurposeFiller || *u[0].Chars != 14 || u[0].Status != StatusOK ||
		u[0].Cost != 0.00021 {
		t.Fatalf("kosten: %+v", u)
	}
	if got := speechPrice(func(string) string { return "4.5" }); got != 4.5 {
		t.Fatalf("AI_SPEECH_USD_PER_1M_CHARS: %v", got)
	}
	if got := speechPrice(func(string) string { return "-1" }); got != DefaultSpeechUSDPerMChar {
		t.Fatalf("ongeldige prijs: %v", got)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/speech", w.devToken, map[string]any{"input": "x", "speed": 2}); rec.Code != 422 {
		t.Fatalf("snelheid: %d", rec.Code)
	}

	rec = w.do(t, "GET", "/v1/device/ai/fillers", w.devToken, nil)
	var f struct {
		Version int                 `json:"version"`
		Phrases map[string][]string `json:"phrases"`
		DelayMS int                 `json:"delay_ms"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &f); err != nil || f.Version != FillersVersion || f.DelayMS != 1200 {
		t.Fatalf("vulzinnen: %s", rec.Body.String())
	}
	joined := strings.Join(f.Phrases["nl"], "|")
	if !strings.Contains(joined, "Ik ben het voor je aan het uitzoeken.") || !strings.Contains(joined, "Even nadenken.") || len(f.Phrases["en"]) == 0 {
		t.Fatalf("vulzinnen: %v", f.Phrases)
	}
	for _, p := range append(f.Phrases["nl"], f.Phrases["en"]...) {
		if len([]rune(p)) > 80 {
			t.Fatalf("vulzin te lang: %q", p)
		}
	}
}

func TestMemoryUsesMemoryModel(t *testing.T) {
	w := newWorld(t)
	fixture, _ := os.ReadFile("testdata/memory.json")
	w.up.set(func(rw http.ResponseWriter, r *http.Request, body map[string]any) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(fixture)
	})
	// Het gespreksmodel naar Haiku zetten verandert het geheugenmodel niet.
	if rec := w.do(t, "PUT", "/v1/ai/settings", w.staffToken(t, auth.RoleAdmin), map[string]any{"chat_model": ModelHaiku}); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	rec := w.do(t, "POST", "/v1/device/ai/memory", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "user", "content": "Werk de herinneringen bij."}}})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"content":"{\"herinneringen\"`) {
		t.Fatalf("geheugen: %d %s", rec.Code, rec.Body.String())
	}
	call := w.up.last(t)
	checkPolicy(t, call)
	if call.Body["model"] != ModelSonnet || call.Body["response_format"].(map[string]any)["type"] != "json_object" {
		t.Fatalf("upstream-body: %v", call.Body)
	}
	if u := w.usage(t); len(u) != 1 || u[0].Purpose != PurposeMemory || u[0].Cost != 0.0068 || *u[0].In != 2100 {
		t.Fatalf("kosten: %+v", u)
	}
	if rec := w.do(t, "POST", "/v1/device/ai/memory", w.devToken, map[string]any{
		"messages": []map[string]any{{"role": "assistant", "content": "x"}}}); rec.Code != 422 {
		t.Fatalf("assistant-bericht: %d", rec.Code)
	}
}

func TestUsageReportIsOrgScoped(t *testing.T) {
	w := newWorld(t)
	org2, _, _, device2 := seed(t, w.db, "zorg-b")
	ctx := context.Background()
	for _, r := range []struct {
		org, device, purpose, model string
		cost                        float64
	}{
		{w.org, w.device, "gesprek", ModelSonnet, 0.01},
		{w.org, w.device, "gesprek", ModelHaiku, 0.002},
		{w.org, w.device, "spraak", config.DefaultTTSModel, 0.001},
		{org2, device2, "gesprek", ModelSonnet, 5},
	} {
		if _, err := w.db.Admin.Exec(ctx, `INSERT INTO ai_usage (org_id, device_id, purpose, model, cost_usd, latency_ms, input_tokens)
			VALUES ($1, $2, $3, $4, $5, 100, 10)`, r.org, r.device, r.purpose, r.model, r.cost); err != nil {
			t.Fatal(err)
		}
	}
	rec := w.do(t, "GET", "/v1/ai/usage?group_by=doel", w.staffToken(t, auth.RoleAdmin), nil)
	var rep UsageReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if len(rep.Rows) != 2 || rep.Rows[0].Key != "gesprek" || rep.Rows[0].Calls != 2 || rep.Rows[1].Key != "spraak" {
		t.Fatalf("rijen: %+v", rep.Rows)
	}
	if rep.TotalCostUSD < 0.0129 || rep.TotalCostUSD > 0.0131 {
		t.Fatalf("totaal %.4f: andere organisatie telt mee?", rep.TotalCostUSD)
	}
	rec = w.do(t, "GET", "/v1/ai/usage?group_by=dag", w.staffToken(t, auth.RoleAdmin), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), time.Now().In(mustLoc(t)).Format("2006-01-02")) {
		t.Fatalf("per dag: %s", rec.Body.String())
	}
	if rec := w.do(t, "GET", "/v1/ai/usage?group_by=alles", w.staffToken(t, auth.RoleAdmin), nil); rec.Code != 422 {
		t.Fatalf("onbekende groep: %d", rec.Code)
	}
	if rec := w.do(t, "GET", "/v1/ai/usage", w.staffToken(t, auth.RoleReadOnly), nil); rec.Code != 403 {
		t.Fatalf("kosten zijn voor beheerders: %d", rec.Code)
	}
	rec = w.do(t, "GET", "/v1/ai/models", w.staffToken(t, auth.RoleReadOnly), nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), ModelHaiku) {
		t.Fatalf("modellen: %s", rec.Body.String())
	}
}

func mustLoc(t *testing.T) *time.Location {
	loc, err := time.LoadLocation(DefaultTimeZone)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}
