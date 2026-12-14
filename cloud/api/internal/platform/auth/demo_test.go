package auth

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestDemoLogin(t *testing.T) {
	d := testdb.New(t)
	dev := NewDevIssuer("x")
	dev.EnableDemo("demo-wachtwoord-123")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	dev.Now = func() time.Time { return now }
	a := &StaffAuthenticator{Dev: dev, Memberships: DBMemberships{Pool: d.App}}
	mux := http.NewServeMux()
	Register(mux, d.App, a, dev)

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()
	// Twee keer seeden: de tweede keer verandert er niets.
	for range 2 {
		if err := SeedDemo(ctx, d.App, log); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	ms, err := DBMemberships{Pool: d.App}.Memberships(ctx, DevIssuerName, "beheerder@demozorg.example")
	if err != nil || len(ms) != 1 || ms[0].Role != RoleAdmin {
		t.Fatalf("demo-beheerder: %+v %v", ms, err)
	}

	login := func(email, org, role, password string) (int, DevLoginResponse) {
		t.Helper()
		rec := serve(mux, "POST", "/v1/auth/dev/login", "", DevLoginRequest{Email: email, OrgSlug: org, Role: role, Password: password})
		var resp DevLoginResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return rec.Code, resp
	}

	code, admin := login("beheerder@demozorg.example", DemoOrgSlug, RoleAdmin, "demo-wachtwoord-123")
	if code != 200 || admin.Identity.Role != RoleAdmin {
		t.Fatalf("beheerder: %d %+v", code, admin.Identity)
	}
	if rec := serve(mux, "GET", "/v1/auth/me", admin.Token, nil); rec.Code != 200 {
		t.Fatalf("me met demotoken: %d %s", rec.Code, rec.Body.String())
	}

	// De rol in het verzoek telt niet: de alleen-lezen medewerker blijft alleen-lezen.
	code, reader := login("lezer@demozorg.example", DemoOrgSlug, RoleAdmin, "demo-wachtwoord-123")
	if code != 200 || reader.Identity.Role != RoleReadOnly {
		t.Fatalf("lezer met rol admin in het verzoek: %d %+v", code, reader.Identity)
	}

	// Verkeerd wachtwoord en onbekende medewerker worden geweigerd, ook voor een nieuwe organisatie.
	if code, _ := login("beheerder@demozorg.example", DemoOrgSlug, RoleAdmin, "fout"); code != 401 {
		t.Fatalf("verkeerd wachtwoord: %d", code)
	}
	if code, _ := login("onbekend@example.org", "nieuwe-org", RoleAdmin, "demo-wachtwoord-123"); code != 401 {
		t.Fatalf("onbekende medewerker: %d", code)
	}
	var orgID *string
	if err := d.App.QueryRow(ctx, `SELECT slingbag_org_id_by_slug($1)::text`, "nieuwe-org").Scan(&orgID); err != nil || orgID != nil {
		t.Fatalf("er is toch een organisatie aangemaakt: %v %v", orgID, err)
	}

	// Na te veel mislukte pogingen volgt 429, ook met het goede wachtwoord; na een minuut kan het weer.
	limited := false
	for range 2 * demoMaxFailures {
		if code, _ := login("beheerder@demozorg.example", DemoOrgSlug, RoleAdmin, "fout"); code == 429 {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("geen 429 na veel mislukte pogingen")
	}
	if code, _ := login("beheerder@demozorg.example", DemoOrgSlug, RoleAdmin, "demo-wachtwoord-123"); code != 429 {
		t.Fatalf("goed wachtwoord tijdens blokkade: %d", code)
	}
	now = now.Add(2 * time.Minute)
	if code, _ := login("beheerder@demozorg.example", DemoOrgSlug, RoleAdmin, "demo-wachtwoord-123"); code != 200 {
		t.Fatalf("na een minuut: %d", code)
	}
}
