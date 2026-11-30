package config

import "testing"

func TestBudgetRateAndTrustedIssuers(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.USDEURRate != 0.92 || len(c.OIDCTrustEmailIssuers) != 0 {
		t.Fatalf("standaard: %v %v %v", c.USDEURRate, c.OIDCTrustEmailIssuers, err)
	}
	c, err = Load(env(map[string]string{"USD_EUR_RATE": "0.95",
		"OIDC_TRUST_EMAIL_ISSUERS": "https://a.example/v2.0, https://b.example/v2.0"}))
	if err != nil || c.USDEURRate != 0.95 || len(c.OIDCTrustEmailIssuers) != 2 || c.OIDCTrustEmailIssuers[1] != "https://b.example/v2.0" {
		t.Fatalf("ingesteld: %v %v %v", c.USDEURRate, c.OIDCTrustEmailIssuers, err)
	}
	for _, bad := range []string{"nul", "0", "-1", "11"} {
		if _, err := Load(env(map[string]string{"USD_EUR_RATE": bad})); err == nil {
			t.Errorf("USD_EUR_RATE=%s geaccepteerd", bad)
		}
	}
}
