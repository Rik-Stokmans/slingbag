package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/auth"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/config"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// DefaultSpeechUSDPerMChar is de standaardschatting voor tekst naar spraak: 15 dollar per miljoen
// tekens. Het is een voorzichtige schatting, geen prijs van een bepaald model; een organisatie die
// een ander spraakmodel gebruikt zet AI_SPEECH_USD_PER_1M_CHARS op de prijs van dat model.
const DefaultSpeechUSDPerMChar = 15.0

func speechPrice(getenv func(string) string) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(getenv("AI_SPEECH_USD_PER_1M_CHARS")), 64); err == nil && v >= 0 && v <= 1000 {
		return v
	}
	return DefaultSpeechUSDPerMChar
}

// speechCost schat de kosten van één spraakaanroep uit het aantal tekens.
func (s *Service) speechCost(chars int) float64 {
	return float64(chars) * s.SpeechUSDPerMChar / 1e6
}

// DefaultTimeZone is de tijdzone voor overzichten per dag (REPORT_TIMEZONE).
const DefaultTimeZone = "Europe/Amsterdam"

// Service bevat de AI-gateway en de AI-instellingen.
type Service struct {
	DB            db.Beginner // nil = geen database
	Upstream      *OpenRouter // nil = geen OPENROUTER_API_KEY: de gateway geeft 503
	Defaults      Settings
	Catalog       []Model
	Limiter       *Limiter // per apparaat, voor alle /v1/device/ai/*-routes
	TimeZone      string
	FillerDelayMS int
	USDEURRate    float64 // omrekenkoers voor het maandbudget (USD_EUR_RATE)
	// SpeechUSDPerMChar is de geschatte prijs van tekst naar spraak per miljoen tekens
	// (AI_SPEECH_USD_PER_1M_CHARS). Het spraakeindpunt geeft alleen audio terug, zonder kosten;
	// daarom telt de gateway deze schatting mee in ai_usage en dus in het maandbudget.
	SpeechUSDPerMChar float64
	Now               func() time.Time
	Log               *slog.Logger
}

// NewService bouwt de service uit de gedeelde afhankelijkheden en de omgeving:
//
//	AI_DEVICE_RATE_PER_MIN  verzoeken per minuut per apparaat (standaard 60)
//	AI_DEVICE_BURST         buffer per apparaat (standaard 20)
//	AI_FILLER_DELAY_MS      na zoveel ms zonder antwoord een vulzin (standaard 1200)
//	REPORT_TIMEZONE         tijdzone voor overzichten per dag (standaard Europe/Amsterdam)
//	AI_SPEECH_USD_PER_1M_CHARS  geschatte prijs van tekst naar spraak per miljoen tekens
//	                        (standaard 15; zet dit op de prijs van het gekozen spraakmodel)
func NewService(d *app.Deps, getenv func(string) string) *Service {
	if getenv == nil {
		getenv = os.Getenv
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	defaults := DefaultSettings(d.Config)
	s := &Service{
		Defaults:          defaults,
		Catalog:           Catalog(defaults),
		Limiter:           NewLimiter(config.Int(getenv, "AI_DEVICE_RATE_PER_MIN", 60), config.Int(getenv, "AI_DEVICE_BURST", 20), now),
		TimeZone:          TimeZoneFromEnv(getenv),
		FillerDelayMS:     config.Int(getenv, "AI_FILLER_DELAY_MS", 1200),
		USDEURRate:        d.Config.USDEURRate,
		SpeechUSDPerMChar: speechPrice(getenv),
		Now:               now,
		Log:               d.Log,
	}
	if d.DB != nil {
		s.DB = d.DB
	}
	if d.Config.OpenRouterKey != "" {
		s.Upstream = NewOpenRouter(d.Config.OpenRouterBaseURL, d.Config.OpenRouterKey)
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
	return s
}

// TimeZoneFromEnv leest REPORT_TIMEZONE en valt terug op Europe/Amsterdam als die onbekend is.
func TimeZoneFromEnv(getenv func(string) string) string {
	tz := strings.TrimSpace(getenv("REPORT_TIMEZONE"))
	if tz == "" {
		return DefaultTimeZone
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return DefaultTimeZone
	}
	return tz
}

// Routes zet alle routes van de AI-gateway en de instellingen op mux.
func (s *Service) Routes(mux *http.ServeMux, d *app.Deps) {
	mux.Handle("POST /v1/device/ai/chat", d.Device(s.chat))
	mux.Handle("POST /v1/device/ai/transcribe", d.Device(s.transcribe))
	mux.Handle("POST /v1/device/ai/speech", d.Device(s.speech))
	mux.Handle("POST /v1/device/ai/memory", d.Device(s.memory))
	mux.Handle("GET /v1/device/ai/fillers", d.Device(s.fillers))
	mux.Handle("GET /v1/ai/settings", d.Staff(s.getSettings))
	mux.Handle("PUT /v1/ai/settings", d.Admin(s.putSettings))
	mux.Handle("GET /v1/ai/models", d.Staff(s.listModels))
	mux.Handle("GET /v1/ai/usage", d.Admin(s.usage))
	mux.Handle("GET /v1/ai/budget", d.Staff(s.budget))
}

func errNoDB() *httpx.Error {
	return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable, "Er is geen database ingesteld.")
}

func errNoAI() *httpx.Error {
	return httpx.NewError(http.StatusServiceUnavailable, httpx.CodeUnavailable,
		"De AI-dienst is nu niet beschikbaar. De slingbag valt terug op zijn eigen spraak.")
}

// withScope draait fn in een transactie met de organisatie van de ingelogde identiteit.
func (s *Service) withScope(ctx context.Context, fn func(pgx.Tx) error) error {
	if s.DB == nil {
		return errNoDB()
	}
	return db.WithOrgTx(ctx, s.DB, auth.MustFromContext(ctx).Scope(), fn)
}

// settingsFor leest de instellingen van de organisatie van de ingelogde identiteit.
func (s *Service) settingsFor(ctx context.Context) (Settings, error) {
	var out Settings
	err := s.withScope(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = LoadSettings(ctx, tx, s.Defaults)
		return err
	})
	return out, err
}

// record legt de kosten van een aanroep vast, ook als het verzoek van de client al afgebroken is.
func (s *Service) record(ctx context.Context, r UsageRecord) {
	if s.DB == nil {
		return
	}
	id := auth.MustFromContext(ctx)
	if id.Kind == auth.KindDevice {
		r.DeviceID, r.ClientID = id.DeviceID, id.ClientID
	} else {
		r.UserID = id.UserID
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := db.WithOrgTx(ctx, s.DB, id.Scope(), func(tx pgx.Tx) error { return RecordUsage(ctx, tx, r) })
	if err != nil {
		httpx.Logger(ctx).Error("AI-kosten vastleggen mislukt", "fout", err, "doel", r.Purpose)
	}
}

// limit past de limiet per apparaat toe.
func (s *Service) limit(w http.ResponseWriter, deviceID string) error {
	if s.Limiter == nil {
		return nil
	}
	ok, wait := s.Limiter.Allow("apparaat:" + deviceID)
	if ok {
		return nil
	}
	secs := int(wait/time.Second) + 1
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	return httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited,
		"Deze slingbag doet te veel AI-verzoeken achter elkaar. Probeer het zo opnieuw.")
}

// upstreamError zet een fout van OpenRouter om in een antwoord voor het apparaat.
func upstreamError(err error) error {
	var up *UpstreamError
	if errors.As(err, &up) && up.Status == http.StatusTooManyRequests {
		e := httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited, "De AI-dienst is even overbelast.")
		e.Err = err
		return e
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	e := errNoAI()
	e.Err = err
	return e
}

// decodeLimited is httpx.DecodeJSON met een eigen groottelimiet (voor audio).
func decodeLimited(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return httpx.NewError(http.StatusUnsupportedMediaType, httpx.CodeBadRequest, "Stuur de gegevens als JSON.")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		switch {
		case errors.As(err, &tooLarge):
			return httpx.NewError(http.StatusRequestEntityTooLarge, httpx.CodeTooLarge, "Het verzoek is te groot.")
		case errors.Is(err, io.EOF):
			return httpx.BadRequest("Het verzoek is leeg.")
		default:
			return httpx.BadRequest("Het verzoek is geen geldige JSON: " + err.Error())
		}
	}
	if dec.More() {
		return httpx.BadRequest("Het verzoek bevat meer dan één JSON-waarde.")
	}
	return nil
}
