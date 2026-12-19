// Package httpx bevat gedeelde HTTP-hulpmiddelen: JSON lezen en schrijven, het
// foutformaat, request-id's, logging en herstel na een panic.
//
// Foutformaat (ook in openapi.yaml als Error):
//
//	{"error": {"code": "niet_gevonden", "message": "Deze cliënt bestaat niet.", "request_id": "…", "details": {…}}}
package httpx

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"
)

// MaxBodyBytes is de standaardlimiet voor een JSON-verzoek.
const MaxBodyBytes = 1 << 20

// Foutcodes. De code is stabiel en machineleesbaar; de melding is Nederlands voor mensen.
const (
	CodeBadRequest   = "ongeldig_verzoek"
	CodeValidation   = "validatie"
	CodeUnauthorized = "niet_ingelogd"
	CodeForbidden    = "geen_toegang"
	CodeNotFound     = "niet_gevonden"
	CodeConflict     = "conflict"
	CodeTooLarge     = "te_groot"
	CodeRateLimited  = "te_veel_verzoeken"
	CodeInternal     = "interne_fout"
	CodeUnavailable  = "niet_beschikbaar"
	CodeNotImpl      = "niet_gebouwd"
)

// Error is een fout die als JSON naar de client gaat.
type Error struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details,omitempty"`
	Err     error          `json:"-"` // interne oorzaak, alleen voor het log
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Err)
	}
	return e.Code + ": " + e.Message
}

func (e *Error) Unwrap() error { return e.Err }

// NewError maakt een fout met status, code en melding.
func NewError(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// Veelgebruikte fouten.
func BadRequest(msg string) *Error   { return NewError(http.StatusBadRequest, CodeBadRequest, msg) }
func NotFound(msg string) *Error     { return NewError(http.StatusNotFound, CodeNotFound, msg) }
func Forbidden(msg string) *Error    { return NewError(http.StatusForbidden, CodeForbidden, msg) }
func Unauthorized(msg string) *Error { return NewError(http.StatusUnauthorized, CodeUnauthorized, msg) }
func Conflict(msg string) *Error     { return NewError(http.StatusConflict, CodeConflict, msg) }

// Validation geeft 422 met per veld een melding.
func Validation(fields map[string]string) *Error {
	details := map[string]any{"fields": fields}
	return &Error{Status: http.StatusUnprocessableEntity, Code: CodeValidation,
		Message: "Niet alle velden zijn goed ingevuld.", Details: details}
}

// Internal verpakt een onverwachte fout; de oorzaak komt alleen in het log.
func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal,
		Message: "Er ging iets mis aan onze kant.", Err: err}
}

// WriteJSON schrijft v als JSON met de gegeven status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// WriteError schrijft een fout in het vaste formaat en logt interne fouten.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	var e *Error
	if !errors.As(err, &e) {
		e = Internal(err)
	}
	id := RequestID(r.Context())
	if e.Status >= 500 {
		Logger(r.Context()).Error("verzoek mislukt", "fout", err, "code", e.Code)
	}
	body := map[string]any{"code": e.Code, "message": e.Message, "request_id": id}
	if len(e.Details) > 0 {
		body["details"] = e.Details
	}
	WriteJSON(w, e.Status, map[string]any{"error": body})
}

// DecodeJSON leest een JSON-body met grootte-limiet en weigert onbekende velden.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return NewError(http.StatusUnsupportedMediaType, CodeBadRequest, "Stuur de gegevens als JSON.")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			return NewError(http.StatusRequestEntityTooLarge, CodeTooLarge, "Het verzoek is te groot.")
		case errors.Is(err, io.EOF):
			return BadRequest("Het verzoek is leeg.")
		default:
			return BadRequest("Het verzoek is geen geldige JSON: " + err.Error())
		}
	}
	if dec.More() {
		return BadRequest("Het verzoek bevat meer dan één JSON-waarde.")
	}
	return nil
}

// HandlerFunc is een handler die een fout kan teruggeven; Handle zet die om in een antwoord.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Handle maakt van een HandlerFunc een http.Handler.
func Handle(fn HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			WriteError(w, r, err)
		}
	})
}

// --- context: request-id en logger ---------------------------------------------------------

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyLogger
)

// HeaderRequestID is de header voor het request-id (in en uit).
const HeaderRequestID = "X-Request-Id"

// RequestID geeft het request-id uit de context.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(keyRequestID).(string)
	return id
}

// Logger geeft de logger met request-id uit de context (of slog.Default).
func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(keyLogger).(*slog.Logger); ok {
		return l
	}
	return slog.Default()
}

// WithLogger zet een logger in de context.
func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, keyLogger, l)
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c == '-' || c == '_' || c == '.' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

// Middleware is een http-middleware.
type Middleware func(http.Handler) http.Handler

// Chain past middleware toe; de eerste in de lijst is de buitenste.
func Chain(h http.Handler, mws ...Middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// RequestIDs neemt een geldig binnenkomend X-Request-Id over of maakt een nieuw.
func RequestIDs(base *slog.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get(HeaderRequestID)
			if !validID(id) {
				id = newID()
			}
			w.Header().Set(HeaderRequestID, id)
			ctx := context.WithValue(r.Context(), keyRequestID, id)
			ctx = WithLogger(ctx, base.With("request_id", id))
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

// Unwrap laat http.ResponseController (en WebSockets) bij de onderliggende writer.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// AccessLog logt per verzoek methode, pad (zonder query), status en duur.
// Bodies en querystrings worden nooit gelogd (privacy).
func AccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		Logger(r.Context()).Info("verzoek", "methode", r.Method, "pad", r.URL.Path, "patroon", r.Pattern,
			"status", rec.status, "bytes", rec.bytes, "duur_ms", time.Since(start).Milliseconds())
	})
}

// Recover vangt een panic op, logt de stack en geeft een 500 in het vaste formaat.
func Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				Logger(r.Context()).Error("panic", "waarde", fmt.Sprint(v), "stack", string(debug.Stack()))
				WriteError(w, r, Internal(fmt.Errorf("panic: %v", v)))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// CORS staat de opgegeven origins toe (voor de PWA op een ander domein).
func CORS(origins []string) Middleware {
	allowed := map[string]bool{}
	for _, o := range origins {
		allowed[o] = true
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" && (allowed[origin] || allowed["*"]) {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Add("Vary", "Origin")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Request-Id, X-Org-Id")
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
				h.Set("Access-Control-Expose-Headers", "X-Request-Id")
				h.Set("Access-Control-Max-Age", "600")
				if r.Method == http.MethodOptions {
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// NotImplemented is een handler voor routes die in het contract staan maar nog niet gebouwd zijn.
func NotImplemented(w http.ResponseWriter, r *http.Request) {
	WriteError(w, r, NewError(http.StatusNotImplemented, CodeNotImpl, "Dit onderdeel is nog niet gebouwd."))
}
