// Package req bevat kleine hulpmiddelen voor handlers van org, templates en clients:
// id's uit het pad lezen, optionele velden in PATCH-verzoeken en querywaarden.
package req

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsUUID meldt of s een UUID in tekstvorm is.
func IsUUID(s string) bool { return uuidPattern.MatchString(s) }

// PathUUID leest een UUID uit het pad. Een ongeldige waarde is voor de API "niet gevonden"
// (net als een id van een andere organisatie), met de gegeven melding.
func PathUUID(r *http.Request, name, notFound string) (string, error) {
	v := r.PathValue(name)
	if !IsUUID(v) {
		return "", httpx.NotFound(notFound)
	}
	return strings.ToLower(v), nil
}

// QueryBool leest een booleaanse querywaarde; leeg of ongeldig geeft def.
func QueryBool(r *http.Request, name string, def bool) bool {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

// Optional is een veld in een PATCH-verzoek dat kan ontbreken, null kan zijn of een waarde heeft.
// Geneste objecten worden streng gelezen: onbekende velden zijn een fout.
type Optional[T any] struct {
	Set   bool // het veld stond in het verzoek
	Null  bool // het veld was null
	Value T
}

// UnmarshalJSON implementeert json.Unmarshaler.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if bytes.Equal(bytes.TrimSpace(b), []byte("null")) {
		o.Null = true
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(&o.Value)
}

// Ptr geeft de waarde als pointer: nil als het veld null was.
func (o Optional[T]) Ptr() *T {
	if o.Null {
		return nil
	}
	v := o.Value
	return &v
}

// Fields verzamelt validatiefouten per veld.
type Fields map[string]string

// Add zet een melding voor een veld (de eerste melding per veld blijft staan).
func (f Fields) Add(field, msg string) {
	if _, ok := f[field]; !ok {
		f[field] = msg
	}
}

// Err geeft een validatiefout (422) als er meldingen zijn, anders nil.
func (f Fields) Err() error {
	if len(f) == 0 {
		return nil
	}
	return httpx.Validation(f)
}

// NeedDB laat een handler 503 geven als de API (in dev) zonder database draait.
func NeedDB(hasDB func() bool, fn httpx.HandlerFunc) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		if !hasDB() {
			return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
		}
		return fn(w, r)
	}
}

// Scope geeft de databasescope van de ingelogde identiteit.
func Scope(r *http.Request) db.Scope { return auth.MustFromContext(r.Context()).Scope() }
