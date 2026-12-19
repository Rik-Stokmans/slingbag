package config

import (
	"log/slog"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Env != EnvDev || c.HTTPAddr != ":8080" || !c.IsDev() {
		t.Fatalf("standaardwaarden: %+v", c)
	}
	if c.DefaultChatModel != "anthropic/claude-sonnet-5.5" || c.DefaultMemoryModel != "anthropic/claude-sonnet-5.5" {
		t.Fatalf("modellen: %s %s", c.DefaultChatModel, c.DefaultMemoryModel)
	}
	if c.CommandTokenTTL != time.Minute || c.LogLevel != slog.LevelInfo {
		t.Fatalf("duur/niveau: %v %v", c.CommandTokenTTL, c.LogLevel)
	}
}

func TestProdRequiresSettings(t *testing.T) {
	_, err := Load(env(map[string]string{"API_ENV": "prod", "DEV_TOKEN_SECRET": "x"}))
	if err == nil {
		t.Fatal("prod zonder instellingen moet falen")
	}
	for _, want := range []string{"DATABASE_URL", "OIDC_ISSUER", "CLOUD_SIGNING_KEY", "DEV_TOKEN_SECRET"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("melding mist %s: %v", want, err)
		}
	}
}

func TestDemoSettings(t *testing.T) {
	c, err := Load(env(map[string]string{"DEMO_PASSWORD": "een-lang-wachtwoord", "DEMO_SEED": "1"}))
	if err != nil || c.DemoPassword != "een-lang-wachtwoord" || !c.DemoSeed {
		t.Fatalf("demo: %+v %v", c, err)
	}
	mustFail := func(name string, vars map[string]string) {
		t.Helper()
		if _, err := Load(env(vars)); err == nil || !strings.Contains(err.Error(), "DEMO_") {
			t.Errorf("%s moet falen met een DEMO_-melding: %v", name, err)
		}
	}
	mustFail("te kort wachtwoord", map[string]string{"DEMO_PASSWORD": "kort"})
	mustFail("seed zonder wachtwoord", map[string]string{"DEMO_SEED": "1"})
	mustFail("demo in prod", map[string]string{"API_ENV": "prod", "DEMO_PASSWORD": "een-lang-wachtwoord"})
}

func TestParsing(t *testing.T) {
	c, err := Load(env(map[string]string{
		"API_ENV": "prod", "DATABASE_URL": "postgres://x", "OIDC_ISSUER": "https://login.example/tenant/v2.0/",
		"OIDC_AUDIENCE": "api", "CLOUD_SIGNING_KEY": "seed", "CLOUD_SIGNING_KEY_ID": "k1",
		"CORS_ORIGINS": "https://a.example, https://b.example", "CLOUD_PUBLIC_KEYS": "k0=abc",
		"LOG_LEVEL": "debug", "DEVICE_TOKEN_TTL": "5m",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.CORSOrigins) != 2 || c.ExtraPublicKeys["k0"] != "abc" || c.LogLevel != slog.LevelDebug {
		t.Fatalf("%+v", c)
	}
	if c.OIDCJWKSURL != "https://login.example/tenant/v2.0/discovery/v2.0/keys" {
		t.Fatalf("jwks: %s", c.OIDCJWKSURL)
	}
	if c.DeviceTokenTTL != 5*time.Minute || c.IsDev() {
		t.Fatalf("%v %v", c.DeviceTokenTTL, c.IsDev())
	}
	if _, err := Load(env(map[string]string{"DEVICE_TOKEN_TTL": "soms", "API_ENV": "x"})); err == nil {
		t.Fatal("ongeldige waarden moeten falen")
	}
}
