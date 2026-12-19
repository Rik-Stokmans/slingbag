package org_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/orgtest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func TestOrganisation(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")

	org := e.Do("GET", "/v1/org", reader, nil).Expect(t, 200).Map(t)
	if org["slug"] != "de-linde" || org["id"] != admin.Identity.OrgID {
		t.Fatalf("organisatie: %v", org)
	}
	e.Do("PATCH", "/v1/org", reader, map[string]any{"name": "Nieuw"}).Expect(t, 403)
	e.Do("PATCH", "/v1/org", admin, map[string]any{"name": ""}).Expect(t, 422)
	e.Do("PATCH", "/v1/org", admin, map[string]any{"slug": "anders"}).Expect(t, 400) // slug verandert niet
	got := e.Do("PATCH", "/v1/org", admin, map[string]any{"name": "  Zorggroep De Linde "}).Expect(t, 200).Map(t)
	if got["name"] != "Zorggroep De Linde" || got["slug"] != "de-linde" {
		t.Fatalf("na wijzigen: %v", got)
	}
	e.Do("GET", "/v1/org", orgtest.User{}, nil).Expect(t, 401)
}

func TestLocations(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")

	e.Do("POST", "/v1/locations", coach, map[string]any{"name": "Oost"}).Expect(t, 403)
	e.Do("POST", "/v1/locations", admin, map[string]any{"name": ""}).Expect(t, 422)
	loc := e.Do("POST", "/v1/locations", admin, map[string]any{"name": "Locatie Oost", "address": "Dorpsstraat 1"}).Expect(t, 201).Map(t)
	id := loc["id"].(string)
	e.Do("GET", "/v1/locations/"+id, coach, nil).Expect(t, 200)
	e.Do("GET", "/v1/locations/geen-uuid", coach, nil).Expect(t, 404)
	upd := e.Do("PATCH", "/v1/locations/"+id, admin, map[string]any{"name": "Oost", "address": nil}).Expect(t, 200).Map(t)
	if upd["name"] != "Oost" || upd["address"] != nil {
		t.Fatalf("na wijzigen: %v", upd)
	}
	e.Do("DELETE", "/v1/locations/"+id, coach, nil).Expect(t, 403)
	e.Do("DELETE", "/v1/locations/"+id, admin, nil).Expect(t, 204)
	if items := e.Do("GET", "/v1/locations", coach, nil).Expect(t, 200).Items(t); len(items) != 0 {
		t.Fatalf("gearchiveerde locatie staat nog in de lijst: %v", items)
	}
	items := e.Do("GET", "/v1/locations?include_archived=true", coach, nil).Expect(t, 200).Items(t)
	if len(items) != 1 || items[0]["archived_at"] == nil {
		t.Fatalf("met archief: %v", items)
	}
	// Een gearchiveerde locatie kan niet meer worden gekozen.
	e.Do("POST", "/v1/staff", admin, map[string]any{"email": "x@example.org", "role": "begeleider", "location_id": id}).Expect(t, 422)
}

func TestStaffInvitationsAndRoles(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")

	e.Do("POST", "/v1/staff", coach, map[string]any{"email": "nieuw@example.org", "role": "begeleider"}).Expect(t, 403)
	e.Do("POST", "/v1/staff", admin, map[string]any{"email": "geen-mail", "role": "baas"}).Expect(t, 422)
	inv := e.Do("POST", "/v1/staff", admin, map[string]any{"email": "Carla@Example.org", "display_name": "Carla", "role": "alleen_lezen"}).
		Expect(t, 201).Map(t)
	if inv["invited"] != true || inv["email"] != "carla@example.org" || inv["role"] != "alleen_lezen" {
		t.Fatalf("uitnodiging: %v", inv)
	}
	if res := e.Do("POST", "/v1/staff", admin, map[string]any{"email": "carla@example.org", "role": "admin"}); res.Code != 409 {
		t.Fatalf("dubbele uitnodiging: %d", res.Code)
	}
	e.Do("POST", "/v1/staff", admin, map[string]any{"email": "bea@example.org", "role": "admin"}).Expect(t, 409)

	// Iedere medewerker ziet de lijst; de uitgenodigde staat erin als uitnodiging.
	staff := e.Do("GET", "/v1/staff", coach, nil).Expect(t, 200).Items(t)
	if len(staff) != 3 {
		t.Fatalf("medewerkers: %v", staff)
	}

	// Eerste OIDC-login met het uitgenodigde (geverifieerde) e-mailadres koppelt de uitnodiging.
	carla := e.OIDCToken("oidc-sub-carla", "carla@example.org", nil)
	me := e.Do("GET", "/v1/auth/me", carla, nil).Expect(t, 200).Map(t)
	if me["role"] != "alleen_lezen" || me["user_id"] != inv["user_id"] || me["org_id"] != admin.Identity.OrgID {
		t.Fatalf("na eerste login: %v", me)
	}
	for _, s := range e.Do("GET", "/v1/staff", admin, nil).Expect(t, 200).Items(t) {
		if s["user_id"] == inv["user_id"] && s["invited"] != false {
			t.Fatalf("uitnodiging niet geaccepteerd: %v", s)
		}
	}
	// Een niet-geverifieerd e-mailadres pakt geen uitnodiging op.
	e.Do("POST", "/v1/staff", admin, map[string]any{"email": "dirk@example.org", "role": "begeleider"}).Expect(t, 201)
	unverified := e.OIDCToken("oidc-sub-dirk", "dirk@example.org", func(c jwt.MapClaims) { c["email_verified"] = false })
	e.Do("GET", "/v1/auth/me", unverified, nil).Expect(t, 403)
	// Zonder claim email_verified ook niet (de claim moet uitdrukkelijk true zijn).
	missing := e.OIDCToken("oidc-sub-dirk", "dirk@example.org", func(c jwt.MapClaims) { delete(c, "email_verified") })
	e.Do("GET", "/v1/auth/me", missing, nil).Expect(t, 403)
	// De lijst "emails" telt nooit, ook niet met email_verified=true.
	viaList := e.OIDCToken("oidc-sub-dirk", "", func(c jwt.MapClaims) {
		delete(c, "email")
		c["emails"] = []string{"dirk@example.org"}
	})
	e.Do("GET", "/v1/auth/me", viaList, nil).Expect(t, 403)
	// Een issuer in OIDC_TRUST_EMAIL_ISSUERS: dan geldt het e-mailadres zonder claim.
	e.OIDC.TrustEmailIssuers = []string{orgtest.Issuer}
	if me := e.Do("GET", "/v1/auth/me", missing, nil).Expect(t, 200).Map(t); me["role"] != "begeleider" {
		t.Fatalf("vertrouwde issuer: %v", me)
	}
	e.OIDC.TrustEmailIssuers = nil

	// Rol wijzigen werkt meteen, ook voor een al uitgegeven token.
	e.Do("PATCH", "/v1/staff/"+coach.Identity.UserID, admin, map[string]any{"role": "alleen_lezen"}).Expect(t, 200)
	e.Do("POST", "/v1/locations", coach, map[string]any{"name": "X"}).Expect(t, 403)
	if me := e.Do("GET", "/v1/auth/me", coach, nil).Expect(t, 200).Map(t); me["role"] != "alleen_lezen" {
		t.Fatalf("rol na wijzigen: %v", me)
	}

	// De laatste admin die heeft ingelogd mag zijn rol niet verliezen of verwijderd worden.
	e.Do("PATCH", "/v1/staff/"+admin.Identity.UserID, admin, map[string]any{"role": "begeleider"}).Expect(t, 409)
	e.Do("DELETE", "/v1/staff/"+admin.Identity.UserID, admin, nil).Expect(t, 409)
	// Een uitgenodigde admin telt niet mee.
	e.Do("POST", "/v1/staff", admin, map[string]any{"email": "eva@example.org", "role": "admin"}).Expect(t, 201)
	e.Do("DELETE", "/v1/staff/"+admin.Identity.UserID, admin, nil).Expect(t, 409)
	// Met een tweede actieve admin kan het wel.
	e.Do("PATCH", "/v1/staff/"+coach.Identity.UserID, admin, map[string]any{"role": "admin"}).Expect(t, 200)
	e.Do("PATCH", "/v1/staff/"+admin.Identity.UserID, admin, map[string]any{"role": "begeleider"}).Expect(t, 200)
	e.Do("GET", "/v1/audit-log", admin, nil).Expect(t, 403) // nu begeleider

	// Verwijderen: het token van de verwijderde medewerker werkt niet meer.
	e.Do("DELETE", "/v1/staff/"+admin.Identity.UserID, coach, nil).Expect(t, 204)
	e.Do("GET", "/v1/org", admin, nil).Expect(t, 403)
	e.Do("DELETE", "/v1/staff/"+admin.Identity.UserID, coach, nil).Expect(t, 404)
	e.Do("PATCH", "/v1/staff/00000000-0000-0000-0000-000000000000", coach, map[string]any{"role": "admin"}).Expect(t, 404)
}

func TestInvitationForExistingUserInOtherOrg(t *testing.T) {
	e := orgtest.New(t)
	// Fien bestaat al via OIDC in organisatie A (uitgenodigd en ingelogd).
	adminA := e.Login("anna@example.org", "org-a", "admin")
	adminB := e.Login("ben@example.org", "org-b", "admin")
	e.Do("POST", "/v1/staff", adminA, map[string]any{"email": "fien@example.org", "role": "begeleider"}).Expect(t, 201)
	fien := e.OIDCToken("sub-fien", "fien@example.org", nil)
	meA := e.Do("GET", "/v1/auth/me", fien, nil).Expect(t, 200).Map(t)

	// Organisatie B nodigt haar ook uit; bij de volgende login heeft ze twee lidmaatschappen.
	e.Do("POST", "/v1/staff", adminB, map[string]any{"email": "fien@example.org", "role": "alleen_lezen"}).Expect(t, 201)
	if code := e.Do("GET", "/v1/auth/me", fien, nil).ErrorCode(t); code != "kies_organisatie" {
		t.Fatalf("twee organisaties: %s", code)
	}
	// Met X-Org-Id kiest ze B; het is dezelfde medewerker (zelfde user_id).
	res := e.DoWithHeaders("GET", "/v1/auth/me", fien, nil, map[string]string{"X-Org-Id": adminB.Identity.OrgID}).Expect(t, 200).Map(t)
	if res["user_id"] != meA["user_id"] || res["role"] != "alleen_lezen" {
		t.Fatalf("in organisatie B: %v (A: %v)", res, meA)
	}
	// De uitnodigingsrij is samengevoegd: B ziet haar als gewone medewerker.
	for _, s := range e.Do("GET", "/v1/staff", adminB, nil).Expect(t, 200).Items(t) {
		if s["email"] == "fien@example.org" && (s["invited"] != false || s["user_id"] != meA["user_id"]) {
			t.Fatalf("medewerker in B: %v", s)
		}
	}
	var invites int
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE oidc_issuer = 'uitnodiging'`).Scan(&invites); err != nil || invites != 0 {
		t.Fatalf("open uitnodigingen: %d %v", invites, err)
	}
}

func TestAuditLog(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	for i := range 5 {
		e.Do("POST", "/v1/locations", admin, map[string]any{"name": fmt.Sprintf("Locatie %d", i)}).Expect(t, 201)
	}
	e.Do("GET", "/v1/audit-log", coach, nil).Expect(t, 403)

	var page struct {
		Items []struct {
			ID         int64   `json:"id"`
			Action     string  `json:"action"`
			EntityType string  `json:"entity_type"`
			Actor      *string `json:"actor_user_id"`
			RequestID  *string `json:"request_id"`
		} `json:"items"`
		Next *string `json:"next_cursor"`
	}
	e.Do("GET", "/v1/audit-log?limit=3&entity_type=location", admin, nil).Expect(t, 200).Decode(t, &page)
	if len(page.Items) != 3 || page.Next == nil || page.Items[0].ID < page.Items[1].ID {
		t.Fatalf("eerste pagina: %+v", page)
	}
	first := page.Items[0]
	if first.Action != "location.created" || first.Actor == nil || *first.Actor != admin.Identity.UserID || first.RequestID == nil {
		t.Fatalf("regel: %+v", first)
	}
	cursor := *page.Next
	page.Items, page.Next = nil, nil
	e.Do("GET", "/v1/audit-log?limit=3&entity_type=location&cursor="+cursor, admin, nil).Expect(t, 200).Decode(t, &page)
	if len(page.Items) != 2 || page.Next != nil {
		t.Fatalf("tweede pagina: %+v", page)
	}
	e.Do("GET", "/v1/audit-log?limit=0", admin, nil).Expect(t, 422)
	e.Do("GET", "/v1/audit-log?cursor=abc", admin, nil).Expect(t, 400)
}

func TestOrganisationsAreIsolated(t *testing.T) {
	e := orgtest.New(t)
	adminA := e.Login("anna@example.org", "org-a", "admin")
	adminB := e.Login("ben@example.org", "org-b", "admin")
	loc := e.Do("POST", "/v1/locations", adminA, map[string]any{"name": "Alleen van A"}).Expect(t, 201).Map(t)
	locID := loc["id"].(string)
	staffA := e.Do("POST", "/v1/staff", adminA, map[string]any{"email": "a2@example.org", "role": "begeleider"}).Expect(t, 201).Map(t)

	if items := e.Do("GET", "/v1/locations?include_archived=true", adminB, nil).Expect(t, 200).Items(t); len(items) != 0 {
		t.Fatalf("B ziet locaties van A: %v", items)
	}
	e.Do("GET", "/v1/locations/"+locID, adminB, nil).Expect(t, 404)
	e.Do("PATCH", "/v1/locations/"+locID, adminB, map[string]any{"name": "Gekaapt"}).Expect(t, 404)
	e.Do("DELETE", "/v1/locations/"+locID, adminB, nil).Expect(t, 404)
	for _, s := range e.Do("GET", "/v1/staff", adminB, nil).Expect(t, 200).Items(t) {
		if s["user_id"] != adminB.Identity.UserID {
			t.Fatalf("B ziet medewerker van A: %v", s)
		}
	}
	e.Do("PATCH", "/v1/staff/"+staffA["user_id"].(string), adminB, map[string]any{"role": "admin"}).Expect(t, 404)
	e.Do("DELETE", "/v1/staff/"+adminA.Identity.UserID, adminB, nil).Expect(t, 404)
	e.Do("POST", "/v1/staff", adminB, map[string]any{"email": "x@example.org", "role": "begeleider", "location_id": locID}).Expect(t, 422)
	if org := e.Do("GET", "/v1/org", adminB, nil).Expect(t, 200).Map(t); org["slug"] != "org-b" {
		t.Fatalf("B ziet: %v", org)
	}
	var page struct {
		Items []map[string]any `json:"items"`
	}
	e.Do("GET", "/v1/audit-log?limit=200", adminB, nil).Expect(t, 200).Decode(t, &page)
	for _, it := range page.Items {
		if it["entity_id"] == locID || it["actor_user_id"] == adminA.Identity.UserID {
			t.Fatalf("B ziet auditregel van A: %v", it)
		}
	}
	// Een token van A met de header X-Org-Id van B geeft geen toegang.
	e.DoWithHeaders("GET", "/v1/org", adminA, nil, map[string]string{"X-Org-Id": adminB.Identity.OrgID}).Expect(t, http.StatusForbidden)
}

func TestPathUUIDAndOptional(t *testing.T) {
	if !req.IsUUID("6f1c2a52-1b0e-4c6e-9d2a-3f4b5c6d7e8f") || req.IsUUID("6f1c2a52") || req.IsUUID("'; DROP TABLE x; --") {
		t.Fatal("IsUUID")
	}
	var in struct {
		A req.Optional[string] `json:"a"`
		B req.Optional[string] `json:"b"`
		C req.Optional[string] `json:"c"`
		D req.Optional[struct {
			X int `json:"x"`
		}] `json:"d"`
	}
	if err := jsonUnmarshal(`{"a": null, "b": "x"}`, &in); err != nil {
		t.Fatal(err)
	}
	if !in.A.Set || !in.A.Null || in.A.Ptr() != nil || !in.B.Set || in.B.Null || *in.B.Ptr() != "x" || in.C.Set {
		t.Fatalf("optional: %+v", in)
	}
	if err := jsonUnmarshal(`{"d": {"x": 1, "y": 2}}`, &in); err == nil {
		t.Fatal("onbekend veld in genest object geaccepteerd")
	}
}

func TestAuditLogIsAppendOnly(t *testing.T) {
	e := orgtest.New(t)
	a := e.Login("anna@example.org", "org-a", "admin")
	// Ook als de app-rol het probeert (met de juiste scope) kan een auditregel niet veranderen.
	tx, err := e.DB.App.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(context.Background(), `SELECT set_config('app.org_id', $1, true)`, a.Identity.OrgID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(context.Background(), `UPDATE audit_log SET action = 'x.y.z'`); err == nil {
		t.Fatal("auditlog kon worden gewijzigd")
	}
	var n int
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE org_id = $1`, a.Identity.OrgID).Scan(&n); err != nil || n == 0 {
		t.Fatalf("auditregels: %d %v", n, err)
	}
	if strings.Contains(e.Logs.String(), "Bearer") {
		t.Fatal("token in het log")
	}
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
