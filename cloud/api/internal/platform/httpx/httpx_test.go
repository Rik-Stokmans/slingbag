package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)) }

func TestErrorFormatAndRequestID(t *testing.T) {
	h := Chain(Handle(func(w http.ResponseWriter, r *http.Request) error {
		return NotFound("Deze cliënt bestaat niet.")
	}), RequestIDs(quietLogger()), AccessLog, Recover)

	req := httptest.NewRequest("GET", "/x", nil)
	req.Header.Set(HeaderRequestID, "abc-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != 404 || rec.Header().Get(HeaderRequestID) != "abc-123" {
		t.Fatalf("status %d, id %q", rec.Code, rec.Header().Get(HeaderRequestID))
	}
	var body struct {
		Error struct{ Code, Message, RequestID string } `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code != CodeNotFound || body.Error.Message != "Deze cliënt bestaat niet." {
		t.Fatalf("%+v", body)
	}
	if !strings.Contains(rec.Body.String(), `"request_id":"abc-123"`) {
		t.Fatalf("request_id ontbreekt: %s", rec.Body.String())
	}
}

func TestInvalidRequestIDReplaced(t *testing.T) {
	h := RequestIDs(quietLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set(HeaderRequestID, "bad id\n")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if id := rec.Header().Get(HeaderRequestID); id == "" || strings.Contains(id, " ") {
		t.Fatalf("id: %q", id)
	}
}

func TestInternalErrorHidesCause(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, httptest.NewRequest("GET", "/", nil), errors.New("wachtwoord=geheim"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "geheim") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestRecover(t *testing.T) {
	h := Recover(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { panic("kapot") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), CodeInternal) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestDecodeJSON(t *testing.T) {
	type in struct {
		Naam string `json:"naam"`
	}
	cases := []struct {
		body string
		ok   bool
	}{
		{`{"naam":"x"}`, true},
		{`{"naam":"x","extra":1}`, false},
		{``, false},
		{`{"naam":"x"} {}`, false},
		{`{` + strings.Repeat(" ", MaxBodyBytes) + `}`, false},
	}
	for _, c := range cases {
		var v in
		req := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
		err := DecodeJSON(httptest.NewRecorder(), req, &v)
		if (err == nil) != c.ok {
			t.Errorf("body %.30q: err=%v", c.body, err)
		}
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "text/plain")
	var v in
	if err := DecodeJSON(httptest.NewRecorder(), req, &v); err == nil {
		t.Fatal("verkeerd content-type moet falen")
	}
}

func TestCORS(t *testing.T) {
	h := CORS([]string{"https://app.example"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
	}))
	req := httptest.NewRequest("OPTIONS", "/v1/clients", nil)
	req.Header.Set("Origin", "https://app.example")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "https://app.example" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("onbekende origin mag niet worden toegestaan")
	}
}
