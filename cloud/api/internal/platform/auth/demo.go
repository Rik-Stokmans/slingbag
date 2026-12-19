package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/httpx"
)

// Demo-omgeving. Entra External ID is nog niet gebouwd; voor een demo op een eigen server staat
// de ontwikkel-login met een gedeeld wachtwoord (DEMO_PASSWORD) aan. Zodra dat wachtwoord gezet is,
// maakt POST /v1/auth/dev/login geen organisaties of rollen meer aan: je logt alleen in als een
// medewerker die al bestaat (zie SeedDemo), met de rol die in de database staat.

// DemoOrgSlug en DemoOrgName zijn de demo-organisatie.
const (
	DemoOrgSlug = "demo-zorg"
	DemoOrgName = "Demo Zorg"
)

// DemoUser is een medewerker van de demo-organisatie.
type DemoUser struct {
	Email string
	Name  string
	Role  string
}

// DemoUsers zijn de medewerkers die SeedDemo aanmaakt: één per rol.
var DemoUsers = []DemoUser{
	{Email: "beheerder@demozorg.example", Name: "Demo Beheerder", Role: RoleAdmin},
	{Email: "begeleider@demozorg.example", Name: "Demo Begeleider", Role: RoleBegeleider},
	{Email: "lezer@demozorg.example", Name: "Demo Alleen-lezen", Role: RoleReadOnly},
}

// Zoveel mislukte pogingen per minuut zijn toegestaan (voor alle bezoekers samen); daarna 429.
const demoMaxFailures = 10

type demoState struct {
	hash [sha256.Size]byte

	mu          sync.Mutex
	windowStart time.Time
	failures    int
}

// EnableDemo zet de wachtwoordcontrole aan op de ontwikkel-login. Een leeg wachtwoord doet niets.
func (d *DevIssuer) EnableDemo(password string) {
	if password == "" {
		return
	}
	d.demo = &demoState{hash: sha256.Sum256([]byte(password))}
}

// DemoEnabled meldt of de ontwikkel-login met het demowachtwoord beveiligd is.
func (d *DevIssuer) DemoEnabled() bool { return d != nil && d.demo != nil }

func (s *demoState) blocked(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.windowStart) > time.Minute {
		s.windowStart, s.failures = now, 0
	}
	return s.failures >= demoMaxFailures
}

func (s *demoState) fail(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.windowStart) > time.Minute {
		s.windowStart, s.failures = now, 0
	}
	s.failures++
}

func (s *demoState) passwordOK(password string) bool {
	sum := sha256.Sum256([]byte(password))
	return subtle.ConstantTimeCompare(sum[:], s.hash[:]) == 1
}

const demoDenied = "Onbekend account of verkeerd wachtwoord."

// DemoLogin controleert het wachtwoord en zoekt de bestaande medewerker. De rol komt uit de
// database, niet uit het verzoek. orgSlug mag leeg zijn (dan geldt het eerste lidmaatschap).
func DemoLogin(ctx context.Context, pool db.BeginQuerier, dev *DevIssuer, email, orgSlug, password string) (Identity, error) {
	now := dev.Now()
	if dev.demo.blocked(now) {
		e := httpx.NewError(http.StatusTooManyRequests, httpx.CodeRateLimited, "Te veel mislukte pogingen. Probeer het over een minuut opnieuw.")
		return Identity{}, e
	}
	if !dev.demo.passwordOK(password) {
		dev.demo.fail(now)
		return Identity{}, httpx.Unauthorized(demoDenied)
	}
	email = strings.ToLower(strings.TrimSpace(email))
	list, err := DBMemberships{Pool: pool}.Memberships(ctx, DevIssuerName, email)
	if err != nil {
		return Identity{}, err
	}
	if orgSlug != "" {
		var orgID *string
		if err := pool.QueryRow(ctx, `SELECT slingbag_org_id_by_slug($1)::text`, orgSlug).Scan(&orgID); err != nil {
			return Identity{}, err
		}
		kept := list[:0]
		for _, m := range list {
			if orgID != nil && m.OrgID == *orgID {
				kept = append(kept, m)
			}
		}
		list = kept
	}
	if len(list) == 0 {
		dev.demo.fail(now)
		return Identity{}, httpx.Unauthorized(demoDenied)
	}
	m := list[0]
	name := ""
	for _, u := range DemoUsers {
		if u.Email == email {
			name = u.Name
		}
	}
	return Identity{Kind: KindStaff, UserID: m.UserID, OrgID: m.OrgID, Role: m.Role, Email: email, Name: name}, nil
}

// SeedDemo maakt de demo-organisatie en de demomedewerkers (één per rol) als ze nog niet bestaan.
// Bestaande gegevens blijven staan; opnieuw draaien is veilig.
func SeedDemo(ctx context.Context, pool db.BeginQuerier, log *slog.Logger) error {
	for _, u := range DemoUsers {
		_, err := DevLogin(ctx, pool, DevLoginRequest{
			Email: u.Email, Name: u.Name, OrgSlug: DemoOrgSlug, OrgName: DemoOrgName, Role: u.Role,
		}, "demo-seed")
		if err != nil {
			return err
		}
	}
	log.Info("demo-organisatie klaar", "organisatie", DemoOrgSlug, "medewerkers", len(DemoUsers))
	return nil
}
