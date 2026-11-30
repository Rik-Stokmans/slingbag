package templates_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/orgtest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/templates"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func koffie(extra ...string) map[string]any {
	steps := []any{
		map[string]any{"tekst": "Pak de waterkoker en vul hem met water.", "kort": "Water in de waterkoker."},
		map[string]any{"tekst": "Zet de waterkoker aan."},
		map[string]any{"tekst": "Doe een schepje koffie in de beker.", "kort": nil},
	}
	for _, s := range extra {
		steps = append(steps, map[string]any{"tekst": s})
	}
	return map[string]any{
		"naam":        "Koffie zetten",
		"uitnodiging": map[string]any{"tekst": "Zullen we koffie zetten?", "opname": nil},
		"stappen":     steps,
		"afsluiting":  map[string]any{"tekst": "Lekker! Geniet ervan."},
		"en":          map[string]any{"naam": "Making coffee", "stappen": []any{map[string]any{"tekst": "Fill the kettle."}}},
	}
}

func TestTemplateLifecycle(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")

	body := map[string]any{"slug": "koffie", "title": "Koffie zetten", "category": "Keuken", "content": koffie()}
	e.Do("POST", "/v1/templates", reader, body).Expect(t, 403)
	tpl := e.Do("POST", "/v1/templates", coach, body).Expect(t, 201).Map(t)
	id := tpl["id"].(string)
	if tpl["latest_version"] != float64(1) || tpl["category"] != "keuken" || tpl["has_draft"] != false {
		t.Fatalf("nieuw sjabloon: %v", tpl)
	}
	e.Do("POST", "/v1/templates", coach, body).Expect(t, 409) // zelfde slug

	detail := e.Do("GET", "/v1/templates/"+id, reader, nil).Expect(t, 200).Map(t)
	latest := detail["latest"].(map[string]any)
	content := latest["content"].(map[string]any)
	steps := content["stappen"].([]any)
	if latest["version"] != float64(1) || len(steps) != 3 || detail["clients_using"] != float64(0) || detail["draft"] != nil {
		t.Fatalf("detail: %v", detail)
	}
	// opname is altijd null; een lege korte versie valt weg.
	first := steps[0].(map[string]any)
	if v, ok := first["opname"]; !ok || v != nil || first["kort"] != "Water in de waterkoker." {
		t.Fatalf("stap 1: %v", first)
	}
	if _, ok := steps[2].(map[string]any)["kort"]; ok {
		t.Fatalf("lege korte versie bewaard: %v", steps[2])
	}

	// Metadata wijzigen maakt geen nieuwe versie.
	upd := e.Do("PATCH", "/v1/templates/"+id, coach, map[string]any{"title": "Kopje koffie"}).Expect(t, 200).Map(t)
	if upd["title"] != "Kopje koffie" || upd["latest_version"] != float64(1) {
		t.Fatalf("na wijzigen: %v", upd)
	}
	e.Do("PATCH", "/v1/templates/"+id, reader, map[string]any{"title": "x"}).Expect(t, 403)

	// Nieuwe versie direct publiceren.
	v2 := e.Do("POST", "/v1/templates/"+id+"/versions", coach, map[string]any{"content": koffie("Roer goed."), "change_note": "Roeren erbij"}).
		Expect(t, 201).Map(t)
	if v2["version"] != float64(2) || v2["created_by"] != coach.Identity.UserID || v2["change_note"] != "Roeren erbij" {
		t.Fatalf("versie 2: %v", v2)
	}
	versions := e.Do("GET", "/v1/templates/"+id+"/versions", reader, nil).Expect(t, 200).Items(t)
	if len(versions) != 2 || versions[0]["version"] != float64(2) {
		t.Fatalf("versies: %v", versions)
	}
	v1 := e.Do("GET", "/v1/templates/"+id+"/versions/1", reader, nil).Expect(t, 200).Map(t)
	if len(v1["content"].(map[string]any)["stappen"].([]any)) != 3 {
		t.Fatalf("versie 1 is veranderd: %v", v1)
	}
	e.Do("GET", "/v1/templates/"+id+"/versions/3", reader, nil).Expect(t, 404)
	e.Do("GET", "/v1/templates/"+id+"/versions/nul", reader, nil).Expect(t, 404)

	// Lijst en filters.
	e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "wandelen", "title": "Wandelen", "content": koffie()}).Expect(t, 201)
	if items := e.Do("GET", "/v1/templates?category=keuken", reader, nil).Expect(t, 200).Items(t); len(items) != 1 {
		t.Fatalf("filter categorie: %v", items)
	}
	// Archiveren.
	e.Do("POST", "/v1/templates/"+id+"/archive", reader, nil).Expect(t, 403)
	arch := e.Do("POST", "/v1/templates/"+id+"/archive", coach, nil).Expect(t, 200).Map(t)
	if arch["archived_at"] == nil {
		t.Fatalf("archiveren: %v", arch)
	}
	if items := e.Do("GET", "/v1/templates", reader, nil).Expect(t, 200).Items(t); len(items) != 1 {
		t.Fatalf("zonder archief: %v", items)
	}
	if items := e.Do("GET", "/v1/templates?include_archived=true", reader, nil).Expect(t, 200).Items(t); len(items) != 2 {
		t.Fatalf("met archief: %v", items)
	}
	e.Do("POST", "/v1/templates/"+id+"/versions", coach, map[string]any{"content": koffie()}).Expect(t, 409)
}

func TestDraftAndPublish(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	id := e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "koffie", "title": "Koffie", "content": koffie()}).
		Expect(t, 201).Map(t)["id"].(string)

	e.Do("GET", "/v1/templates/"+id+"/draft", reader, nil).Expect(t, 404)
	e.Do("POST", "/v1/templates/"+id+"/draft/publish", coach, nil).Expect(t, 404)
	e.Do("PUT", "/v1/templates/"+id+"/draft", reader, map[string]any{"content": koffie("Roer.")}).Expect(t, 403)

	draft := e.Do("PUT", "/v1/templates/"+id+"/draft", coach, map[string]any{"content": koffie("Roer goed."), "change_note": "concept"}).
		Expect(t, 200).Map(t)
	if draft["base_version"] != float64(1) || draft["updated_by"] != coach.Identity.UserID {
		t.Fatalf("concept: %v", draft)
	}
	// Een concept verandert de gepubliceerde versie niet.
	detail := e.Do("GET", "/v1/templates/"+id, reader, nil).Expect(t, 200).Map(t)
	if detail["latest_version"] != float64(1) || detail["has_draft"] != true || detail["draft"] == nil {
		t.Fatalf("detail met concept: %v", detail)
	}
	e.Do("GET", "/v1/templates/"+id+"/draft", reader, nil).Expect(t, 200)

	pub := e.Do("POST", "/v1/templates/"+id+"/draft/publish", coach, nil).Expect(t, 201).Map(t)
	if pub["version"] != float64(2) || pub["change_note"] != "concept" ||
		len(pub["content"].(map[string]any)["stappen"].([]any)) != 4 {
		t.Fatalf("gepubliceerd: %v", pub)
	}
	e.Do("GET", "/v1/templates/"+id+"/draft", reader, nil).Expect(t, 404)

	// Concept gebaseerd op een oude versie: publiceren weigert.
	e.Do("PUT", "/v1/templates/"+id+"/draft", coach, map[string]any{"content": koffie("A.")}).Expect(t, 200)
	e.Do("POST", "/v1/templates/"+id+"/versions", coach, map[string]any{"content": koffie("B.")}).Expect(t, 201)
	res := e.Do("POST", "/v1/templates/"+id+"/draft/publish", coach, nil).Expect(t, 409)
	if !strings.Contains(string(res.Body), `"latest_version":3`) {
		t.Fatalf("conflict: %s", res.Body)
	}
	// Opnieuw opslaan zet de basis op de nieuwste versie.
	e.Do("PUT", "/v1/templates/"+id+"/draft", coach, map[string]any{"content": koffie("A.")}).Expect(t, 200)
	e.Do("POST", "/v1/templates/"+id+"/draft/publish", coach, nil).Expect(t, 201)

	// Weggooien.
	e.Do("PUT", "/v1/templates/"+id+"/draft", coach, map[string]any{"content": koffie("C.")}).Expect(t, 200)
	e.Do("DELETE", "/v1/templates/"+id+"/draft", reader, nil).Expect(t, 403)
	e.Do("DELETE", "/v1/templates/"+id+"/draft", coach, nil).Expect(t, 204)
	e.Do("DELETE", "/v1/templates/"+id+"/draft", coach, nil).Expect(t, 404)
	if d := e.Do("GET", "/v1/templates/"+id, reader, nil).Expect(t, 200).Map(t); d["latest_version"] != float64(4) || d["draft"] != nil {
		t.Fatalf("na weggooien: %v", d)
	}
}

func TestContentValidation(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	cases := map[string]struct {
		mutate func(map[string]any)
		field  string
	}{
		"geen stappen":   {func(c map[string]any) { c["stappen"] = []any{} }, "content.stappen"},
		"lege staptekst": {func(c map[string]any) { c["stappen"] = []any{map[string]any{"tekst": "  "}} }, "content.stappen[0].tekst"},
		"kort te lang": {func(c map[string]any) {
			c["stappen"] = []any{map[string]any{"tekst": "x", "kort": strings.Repeat("k", 201)}}
		}, "content.stappen[0].kort"},
		"opname":           {func(c map[string]any) { c["uitnodiging"] = map[string]any{"tekst": "x", "opname": "rec1"} }, "content.uitnodiging.opname"},
		"geen naam":        {func(c map[string]any) { c["naam"] = "" }, "content.naam"},
		"lege uitnodiging": {func(c map[string]any) { c["uitnodiging"] = map[string]any{"tekst": ""} }, "content.uitnodiging.tekst"},
		"te veel stappen":  {func(c map[string]any) { c["stappen"] = manySteps(41) }, "content.stappen"},
		"onbekend veld":    {func(c map[string]any) { c["id"] = "koffie" }, "content"},
		"engelse stap te lang": {func(c map[string]any) {
			c["en"] = map[string]any{"stappen": []any{map[string]any{"tekst": strings.Repeat("e", 501)}}}
		}, "content.en.stappen[0].tekst"},
	}
	for name, tc := range cases {
		c := koffie()
		tc.mutate(c)
		res := e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "s", "title": "T", "content": c})
		if res.Code != 422 || !strings.Contains(string(res.Body), `"`+tc.field+`"`) {
			t.Errorf("%s: %d %s", name, res.Code, res.Body)
		}
	}
	e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "Hoofd Letters", "title": "T", "content": koffie()}).Expect(t, 422)
	e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "ok", "title": "", "content": koffie()}).Expect(t, 422)
	e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "ok", "title": "T"}).Expect(t, 422)
}

func manySteps(n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = map[string]any{"tekst": fmt.Sprintf("Stap %d", i+1)}
	}
	return out
}

func TestVersionsAreImmutable(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	id := e.Do("POST", "/v1/templates", coach, map[string]any{"slug": "koffie", "title": "Koffie", "content": koffie()}).
		Expect(t, 201).Map(t)["id"].(string)
	ctx := context.Background()
	tx, err := e.DB.App.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT set_config('app.org_id', $1, true)`, coach.Identity.OrgID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE template_versions SET change_note = 'stiekem' WHERE template_id = $1`, id); err == nil {
		t.Fatal("een gepubliceerde versie kon worden gewijzigd")
	}
}

func TestTemplatesAreIsolatedAndRoles(t *testing.T) {
	e := orgtest.New(t)
	a := e.Login("anna@example.org", "org-a", "admin")
	b := e.Login("ben@example.org", "org-b", "admin")
	readerA := e.Login("rob@example.org", "org-a", "alleen_lezen")
	id := e.Do("POST", "/v1/templates", a, map[string]any{"slug": "koffie", "title": "Koffie", "content": koffie()}).
		Expect(t, 201).Map(t)["id"].(string)
	e.Do("PUT", "/v1/templates/"+id+"/draft", a, map[string]any{"content": koffie("x")}).Expect(t, 200)

	if items := e.Do("GET", "/v1/templates?include_archived=true", b, nil).Expect(t, 200).Items(t); len(items) != 0 {
		t.Fatalf("B ziet sjablonen van A: %v", items)
	}
	// Dezelfde slug mag in een andere organisatie.
	e.Do("POST", "/v1/templates", b, map[string]any{"slug": "koffie", "title": "Koffie B", "content": koffie()}).Expect(t, 201)
	for _, rt := range []struct{ method, path string }{
		{"GET", "/v1/templates/" + id},
		{"PATCH", "/v1/templates/" + id},
		{"POST", "/v1/templates/" + id + "/archive"},
		{"GET", "/v1/templates/" + id + "/versions"},
		{"POST", "/v1/templates/" + id + "/versions"},
		{"GET", "/v1/templates/" + id + "/versions/1"},
		{"GET", "/v1/templates/" + id + "/draft"},
		{"PUT", "/v1/templates/" + id + "/draft"},
		{"DELETE", "/v1/templates/" + id + "/draft"},
		{"POST", "/v1/templates/" + id + "/draft/publish"},
	} {
		var body any
		switch rt.method {
		case "PATCH":
			body = map[string]any{"title": "Gekaapt"}
		case "POST", "PUT":
			body = map[string]any{"content": koffie()}
		}
		if rt.path == "/v1/templates/"+id+"/archive" || rt.path == "/v1/templates/"+id+"/draft/publish" {
			body = nil
		}
		if res := e.Do(rt.method, rt.path, b, body); res.Code != 404 {
			t.Errorf("B %s %s: %d %s", rt.method, rt.path, res.Code, res.Body)
		}
		if rt.method != "GET" {
			if res := e.Do(rt.method, rt.path, readerA, body); res.Code != 403 {
				t.Errorf("alleen_lezen %s %s: %d", rt.method, rt.path, res.Code)
			}
		} else if res := e.Do(rt.method, rt.path, readerA, nil); res.Code != 200 {
			t.Errorf("alleen_lezen leest %s: %d", rt.path, res.Code)
		}
	}
	if d := e.Do("GET", "/v1/templates/"+id, a, nil).Expect(t, 200).Map(t); d["title"] != "Koffie" || d["latest_version"] != float64(1) || d["archived_at"] != nil {
		t.Fatalf("A na pogingen van B: %v", d)
	}
}

func TestContentUnit(t *testing.T) {
	c, err := templates.ParseContent([]byte(`{"naam":" Thee ","uitnodiging":{"tekst":"Thee?"},"stappen":[{"tekst":" Water ","kort":"  "}]}`))
	if err != nil {
		t.Fatal(err)
	}
	c.Normalize()
	if errs := c.Validate("content"); len(errs) != 0 {
		t.Fatalf("geldig: %v", errs)
	}
	want := `{"naam":"Thee","uitnodiging":{"tekst":"Thee?","opname":null},"stappen":[{"tekst":"Water","opname":null}]}`
	if got := string(c.JSON()); got != want {
		t.Fatalf("JSON:\n%s\n%s", got, want)
	}
}
