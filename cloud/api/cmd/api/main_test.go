package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestHandlerWithoutDatabase(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{"API_ENV": "test"}))
	if err != nil {
		t.Fatal(err)
	}
	d, cleanup, err := setup(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	h := buildHandler(d)

	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		return rec
	}
	if rec := get("/healthz"); rec.Code != 200 || rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("healthz: %d %v", rec.Code, rec.Header())
	}
	if rec := get("/readyz"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "niet_beschikbaar") {
		t.Fatalf("readyz zonder database: %d %s", rec.Code, rec.Body.String())
	}
	rec := get("/v1/cloud-keys")
	var keys struct {
		Keys []struct {
			KeyID     string `json:"key_id"`
			PublicKey string `json:"public_key"`
			Current   bool   `json:"current"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keys); err != nil || len(keys.Keys) != 1 || !keys.Keys[0].Current {
		t.Fatalf("cloud-keys: %s %v", rec.Body.String(), err)
	}
	if rec := get("/v1/auth/me"); rec.Code != 401 {
		t.Fatalf("me zonder token: %d", rec.Code)
	}
}

func TestRunWithDatabaseAndGracefulShutdown(t *testing.T) {
	d := testdb.New(t)
	port := freePort(t)
	vars := map[string]string{
		"API_ENV": "dev", "HTTP_ADDR": fmt.Sprintf("127.0.0.1:%d", port),
		"DATABASE_URL": d.AppURL, "MIGRATE_DATABASE_URL": d.AdminURL,
		"CLOUD_SIGNING_KEY":    "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
		"CLOUD_SIGNING_KEY_ID": "cloud-test-1", "LOG_FORMAT": "text", "SHUTDOWN_TIMEOUT": "5s",
	}
	ctx, cancel := context.WithCancel(context.Background())
	var logs bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- run(ctx, env(vars), &logs) }()

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	waitFor(t, base+"/readyz")

	// Ontwikkel-login, daarna /v1/auth/me met het token.
	body := `{"email":"rik@example.org","org_slug":"test-zorg","role":"admin"}`
	resp, err := http.Post(base+"/v1/auth/dev/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	var login auth.DevLoginResponse
	_ = json.NewDecoder(resp.Body).Decode(&login)
	resp.Body.Close()
	if resp.StatusCode != 200 || login.Token == "" {
		t.Fatalf("dev-login: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", base+"/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+login.Token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("me: %d", resp.StatusCode)
	}

	resp, err = http.Get(base + "/v1/cloud-keys")
	if err != nil {
		t.Fatal(err)
	}
	var keys struct {
		Keys []struct {
			KeyID     string `json:"key_id"`
			PublicKey string `json:"public_key"`
		} `json:"keys"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&keys)
	resp.Body.Close()
	// Zelfde seed als de testvectoren, dus dezelfde publieke sleutel.
	if len(keys.Keys) != 1 || keys.Keys[0].KeyID != "cloud-test-1" || keys.Keys[0].PublicKey != "A6EHv_POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg" {
		t.Fatalf("sleutels: %+v", keys)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v\n%s", err, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("afsluiten duurde te lang")
	}
	for _, want := range []string{"api luistert", "afgesloten", "pad=/v1/auth/me"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log mist %q", want)
		}
	}
	if strings.Contains(logs.String(), login.Token) {
		t.Error("token staat in het log")
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func waitFor(t *testing.T, url string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s werd niet bereikbaar", url)
}
