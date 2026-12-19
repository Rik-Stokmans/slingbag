// Package config leest de instellingen van de API uit omgevingsvariabelen.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Omgevingen.
const (
	EnvDev  = "dev"
	EnvTest = "test"
	EnvProd = "prod"
)

// Config bevat alle instellingen. Elke waarde komt uit een omgevingsvariabele (zie Load).
type Config struct {
	Env         string        // API_ENV: dev, test of prod
	HTTPAddr    string        // HTTP_ADDR, standaard :8080
	DatabaseURL string        // DATABASE_URL (inlog als app-rol, onder RLS)
	MigrateURL  string        // MIGRATE_DATABASE_URL (eigenaar van het schema); leeg = niet migreren bij start
	LogLevel    slog.Level    // LOG_LEVEL: debug, info, warn, error
	LogFormat   string        // LOG_FORMAT: json of text
	ShutdownTTL time.Duration // SHUTDOWN_TIMEOUT, standaard 15s
	CORSOrigins []string      // CORS_ORIGINS, kommagescheiden

	// Inloggen van medewerkers via OIDC (Entra External ID).
	OIDCIssuer   string // OIDC_ISSUER
	OIDCAudience string // OIDC_AUDIENCE (client-id van de API)
	OIDCJWKSURL  string // OIDC_JWKS_URL; leeg = <issuer>/discovery/v2.0/keys
	// Issuers waarvan het e-mailadres ook zonder email_verified=true geldt als geverifieerd
	// (bijvoorbeeld Entra External ID, dat e-mail bij het aanmelden controleert).
	OIDCTrustEmailIssuers []string // OIDC_TRUST_EMAIL_ISSUERS, kommagescheiden

	// Alleen in dev: lokaal uitgegeven tokens.
	DevTokenSecret string // DEV_TOKEN_SECRET; leeg = willekeurig per start

	// Demo-omgeving (alleen met API_ENV=dev of test): een gedeeld wachtwoord voor de ontwikkel-login.
	// Gezet = inloggen kan alleen nog als bestaande medewerker met dat wachtwoord (geen eigen
	// organisaties of rollen meer). DEMO_SEED=1 maakt bij de start de demo-organisatie en -medewerkers.
	DemoPassword string // DEMO_PASSWORD
	DemoSeed     bool   // DEMO_SEED

	// Ondertekenen van instellingenpakketten, opdrachten en apparaattokens.
	SigningKeySeed string // CLOUD_SIGNING_KEY: seed van 32 bytes (base64url of hex)
	SigningKeyID   string // CLOUD_SIGNING_KEY_ID
	// Oudere publieke sleutels die nog geldig zijn: "id=base64url,id2=base64url".
	ExtraPublicKeys map[string]string // CLOUD_PUBLIC_KEYS

	// AI-gateway (OpenRouter). De sleutel staat alleen in de cloud, nooit op de Pi of in de browser.
	OpenRouterKey      string // OPENROUTER_API_KEY
	OpenRouterBaseURL  string // OPENROUTER_BASE_URL
	DefaultChatModel   string // AI_CHAT_MODEL
	DefaultMemoryModel string // AI_MEMORY_MODEL
	DefaultSTTModel    string // AI_TRANSCRIPTION_MODEL
	DefaultTTSModel    string // AI_SPEECH_MODEL
	DefaultTrendsModel string // AI_TRENDS_MODEL
	// Omrekenkoers van de AI-kosten (OpenRouter rekent in dollars) naar euro's voor het
	// maandbudget van een organisatie.
	USDEURRate float64 // USD_EUR_RATE, standaard 0.92

	DeviceTokenTTL  time.Duration // DEVICE_TOKEN_TTL, standaard 15m
	CommandTokenTTL time.Duration // COMMAND_TOKEN_TTL, standaard 60s
	PairingCodeTTL  time.Duration // PAIRING_CODE_TTL, standaard 15m
}

// Standaardmodellen. Het gespreksmodel blijft Sonnet tot Rik een betaalde vergelijking goedkeurt;
// anthropic/claude-haiku-5.5 is per organisatie te kiezen.
const (
	DefaultChatModel   = "anthropic/claude-sonnet-5.5"
	DefaultMemoryModel = "anthropic/claude-sonnet-5.5"
	DefaultSTTModel    = "mistralai/voxtral-mini-transcribe-3-0"
	DefaultTTSModel    = "google/gemini-3.8-flash-lite-tts"
	DefaultTrendsModel = "anthropic/claude-sonnet-5.5"
)

// DefaultUSDEURRate is de standaardkoers van dollar naar euro (USD_EUR_RATE) voor het AI-budget.
const DefaultUSDEURRate = 0.92

// Load leest de configuratie met getenv (os.Getenv in productie, een map in tests).
func Load(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	var errs []error
	duration := func(key string, def time.Duration) time.Duration {
		v := get(key, "")
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, fmt.Errorf("%s: ongeldige duur %q", key, v))
			return def
		}
		return d
	}

	c := Config{
		Env:                get("API_ENV", EnvDev),
		HTTPAddr:           get("HTTP_ADDR", ":8080"),
		DatabaseURL:        get("DATABASE_URL", ""),
		MigrateURL:         get("MIGRATE_DATABASE_URL", ""),
		LogFormat:          get("LOG_FORMAT", "json"),
		ShutdownTTL:        duration("SHUTDOWN_TIMEOUT", 15*time.Second),
		CORSOrigins:        splitList(get("CORS_ORIGINS", "")),
		OIDCIssuer:         get("OIDC_ISSUER", ""),
		OIDCAudience:       get("OIDC_AUDIENCE", ""),
		OIDCJWKSURL:        get("OIDC_JWKS_URL", ""),
		DevTokenSecret:     get("DEV_TOKEN_SECRET", ""),
		DemoPassword:       get("DEMO_PASSWORD", ""),
		DemoSeed:           truthy(get("DEMO_SEED", "")),
		SigningKeySeed:     get("CLOUD_SIGNING_KEY", ""),
		SigningKeyID:       get("CLOUD_SIGNING_KEY_ID", ""),
		OpenRouterKey:      get("OPENROUTER_API_KEY", ""),
		OpenRouterBaseURL:  get("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"),
		DefaultChatModel:   get("AI_CHAT_MODEL", DefaultChatModel),
		DefaultMemoryModel: get("AI_MEMORY_MODEL", DefaultMemoryModel),
		DefaultSTTModel:    get("AI_TRANSCRIPTION_MODEL", DefaultSTTModel),
		DefaultTTSModel:    get("AI_SPEECH_MODEL", DefaultTTSModel),
		DefaultTrendsModel: get("AI_TRENDS_MODEL", DefaultTrendsModel),
		DeviceTokenTTL:     duration("DEVICE_TOKEN_TTL", 15*time.Minute),
		CommandTokenTTL:    duration("COMMAND_TOKEN_TTL", 60*time.Second),
		PairingCodeTTL:     duration("PAIRING_CODE_TTL", 15*time.Minute),
		USDEURRate:         DefaultUSDEURRate,
	}
	c.OIDCTrustEmailIssuers = splitList(get("OIDC_TRUST_EMAIL_ISSUERS", ""))
	if v := get("USD_EUR_RATE", ""); v != "" {
		rate, err := strconv.ParseFloat(v, 64)
		if err != nil || rate <= 0 || rate > 10 {
			errs = append(errs, fmt.Errorf("USD_EUR_RATE: geef een koers groter dan 0, bijvoorbeeld 0.92 (kreeg %q)", v))
		} else {
			c.USDEURRate = rate
		}
	}
	if c.OIDCJWKSURL == "" && c.OIDCIssuer != "" {
		c.OIDCJWKSURL = strings.TrimSuffix(c.OIDCIssuer, "/") + "/discovery/v2.0/keys"
	}

	switch c.Env {
	case EnvDev, EnvTest, EnvProd:
	default:
		errs = append(errs, fmt.Errorf("API_ENV: kies dev, test of prod (kreeg %q)", c.Env))
	}
	level, err := parseLevel(get("LOG_LEVEL", "info"))
	if err != nil {
		errs = append(errs, err)
	}
	c.LogLevel = level
	if c.LogFormat != "json" && c.LogFormat != "text" {
		errs = append(errs, fmt.Errorf("LOG_FORMAT: kies json of text"))
	}
	keys, err := parseKeyList(get("CLOUD_PUBLIC_KEYS", ""))
	if err != nil {
		errs = append(errs, err)
	}
	c.ExtraPublicKeys = keys

	if c.Env == EnvProd {
		if c.DatabaseURL == "" {
			errs = append(errs, errors.New("DATABASE_URL is verplicht in prod"))
		}
		if c.OIDCIssuer == "" || c.OIDCAudience == "" {
			errs = append(errs, errors.New("OIDC_ISSUER en OIDC_AUDIENCE zijn verplicht in prod"))
		}
		if c.SigningKeySeed == "" || c.SigningKeyID == "" {
			errs = append(errs, errors.New("CLOUD_SIGNING_KEY en CLOUD_SIGNING_KEY_ID zijn verplicht in prod"))
		}
		if c.DevTokenSecret != "" {
			errs = append(errs, errors.New("DEV_TOKEN_SECRET mag niet gezet zijn in prod"))
		}
		if c.DemoPassword != "" || c.DemoSeed {
			errs = append(errs, errors.New("DEMO_PASSWORD en DEMO_SEED mogen niet gezet zijn in prod"))
		}
	}
	if c.DemoPassword != "" && len(c.DemoPassword) < 12 {
		errs = append(errs, errors.New("DEMO_PASSWORD: gebruik minstens 12 tekens"))
	}
	if c.DemoSeed && c.DemoPassword == "" {
		errs = append(errs, errors.New("DEMO_SEED vraagt om DEMO_PASSWORD (anders kan iedereen inloggen)"))
	}
	return c, errors.Join(errs...)
}

// IsDev meldt of lokaal uitgegeven ontwikkeltokens zijn toegestaan.
func (c Config) IsDev() bool { return c.Env == EnvDev || c.Env == EnvTest }

func parseLevel(s string) (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(s)); err != nil {
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL: ongeldig niveau %q", s)
	}
	return l, nil
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "ja", "aan", "yes":
		return true
	}
	return false
}

func splitList(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseKeyList(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range splitList(s) {
		id, key, ok := strings.Cut(item, "=")
		if !ok || id == "" || key == "" {
			return nil, fmt.Errorf("CLOUD_PUBLIC_KEYS: verwacht id=sleutel, kreeg %q", item)
		}
		out[id] = key
	}
	return out, nil
}

// Int leest een geheel getal uit de omgeving; handig voor eigen pakketinstellingen.
func Int(getenv func(string) string, key string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(getenv(key))); err == nil {
		return v
	}
	return def
}
