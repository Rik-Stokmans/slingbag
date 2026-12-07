package clients_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/clients"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/orgtest"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

// Wijzigingen die de Pi raken, worden doorgegeven (voor internal/sync).
var (
	changesMu sync.Mutex
	changes   = map[string]int{}
)

func init() {
	clients.OnChange(func(_ context.Context, orgID, clientID string) {
		changesMu.Lock()
		changes[clientID]++
		changesMu.Unlock()
	})
}

func changeCount(id string) int {
	changesMu.Lock()
	defer changesMu.Unlock()
	return changes[id]
}

func steps(texts ...string) []any {
	out := []any{}
	for _, s := range texts {
		out = append(out, map[string]any{"tekst": s})
	}
	return out
}

func activity(naam string, stepTexts ...string) map[string]any {
	return map[string]any{"naam": naam, "uitnodiging": map[string]any{"tekst": "Zullen we beginnen?"}, "stappen": steps(stepTexts...)}
}

func newTemplate(t *testing.T, e *orgtest.Env, u orgtest.User, slug string, stepTexts ...string) string {
	t.Helper()
	return e.Do("POST", "/v1/templates", u, map[string]any{"slug": slug, "title": slug, "content": activity("Koffie zetten", stepTexts...)}).
		Expect(t, 201).Map(t)["id"].(string)
}

func newClient(t *testing.T, e *orgtest.Env, u orgtest.User, code, name string) map[string]any {
	t.Helper()
	return e.Do("POST", "/v1/clients", u, map[string]any{"code": code, "display_name": name}).Expect(t, 201).Map(t)
}

func stepTexts(t *testing.T, a map[string]any) []string {
	t.Helper()
	out := []string{}
	for _, s := range a["content"].(map[string]any)["stappen"].([]any) {
		out = append(out, s.(map[string]any)["tekst"].(string))
	}
	return out
}

func TestClientCRUD(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")

	e.Do("POST", "/v1/clients", reader, map[string]any{"code": "C-1", "display_name": "Jan"}).Expect(t, 403)
	e.Do("POST", "/v1/clients", coach, map[string]any{"code": "C 1", "display_name": ""}).Expect(t, 422)
	c := newClient(t, e, coach, "C-0042", "Jan Jansen")
	id := c["id"].(string)
	if c["language"] != "nl" || c["volume"] != float64(70) || c["led_mode"] != "normaal" || c["active_profile_id"] == nil ||
		len(c["devices"].([]any)) != 0 {
		t.Fatalf("nieuwe cliënt: %v", c)
	}
	timing := c["timing"].(map[string]any)
	if timing["uitstel_min"] != float64(15) {
		t.Fatalf("standaardtijden: %v", timing)
	}
	e.Do("POST", "/v1/clients", coach, map[string]any{"code": "C-0042", "display_name": "Ander"}).Expect(t, 409)
	if changeCount(id) != 1 {
		t.Fatalf("wijziging niet doorgegeven: %d", changeCount(id))
	}

	// Het profiel "standaard" is actief.
	profiles := e.Do("GET", "/v1/clients/"+id+"/profiles", reader, nil).Expect(t, 200).Items(t)
	if len(profiles) != 1 || profiles[0]["key"] != "standaard" || profiles[0]["active"] != true || profiles[0]["speech_rate"] != float64(1) {
		t.Fatalf("profielen: %v", profiles)
	}

	loc := e.Do("POST", "/v1/locations", admin, map[string]any{"name": "Oost"}).Expect(t, 201).Map(t)["id"].(string)
	patch := map[string]any{
		"display_name": "Jan J.", "location_id": loc, "language": "en", "volume": 55, "led_mode": "discreet",
		"timing":        map[string]any{"uitstel_min": 10, "pauze_max_min": 20, "sessie_max_min": 60},
		"help_profile":  map[string]any{"aanspreekvorm": "u", "over": "Houdt van tuinieren.", "noodplan": "Bel de zorgcentrale."},
		"caretaker":     map[string]any{"naam": "Petra", "relatie": "dochter", "bereikbaar": true, "tijden": []any{map[string]any{"van": "09:00", "tot": "17:00", "dagen": []int{5, 1, 3}}}},
		"help_settings": map[string]any{"actief": true, "spreekpauze_s": 1.6, "stilte_s": 8},
	}
	e.Do("PATCH", "/v1/clients/"+id, reader, patch).Expect(t, 403)
	got := e.Do("PATCH", "/v1/clients/"+id, coach, patch).Expect(t, 200).Map(t)
	if got["display_name"] != "Jan J." || got["location_id"] != loc || got["volume"] != float64(55) || got["language"] != "en" {
		t.Fatalf("na wijzigen: %v", got)
	}
	days := got["caretaker"].(map[string]any)["tijden"].([]any)[0].(map[string]any)["dagen"].([]any)
	if days[0] != float64(1) || days[2] != float64(5) {
		t.Fatalf("dagen gesorteerd: %v", days)
	}
	got = e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"location_id": nil}).Expect(t, 200).Map(t)
	if got["location_id"] != nil || got["volume"] != float64(55) {
		t.Fatalf("locatie leegmaken: %v", got)
	}

	bad := []map[string]any{
		{"volume": 101},
		{"led_mode": "fel"},
		{"language": "de"},
		{"timing": map[string]any{"uitstel_min": 0, "pauze_max_min": 20, "sessie_max_min": 60}},
		{"timing": map[string]any{"uitstel_min": 10}},
		{"timing": nil},
		{"help_profile": map[string]any{"aanspreekvorm": "jij"}},
		{"caretaker": map[string]any{"tijden": []any{map[string]any{"van": "09:00", "tot": "09:00", "dagen": []int{1}}}}},
		{"caretaker": map[string]any{"tijden": []any{map[string]any{"van": "09:00", "tot": "10:00", "dagen": []int{8}}}}},
		{"help_settings": map[string]any{"stilte_s": 2}},
		{"active_profile_id": "00000000-0000-0000-0000-000000000000"},
		{"location_id": "00000000-0000-0000-0000-000000000000"},
	}
	for _, b := range bad {
		if res := e.Do("PATCH", "/v1/clients/"+id, coach, b); res.Code != 422 {
			t.Errorf("%v: %d %s", b, res.Code, res.Body)
		}
	}
	e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"help_settings": map[string]any{"onbekend": 1}}).Expect(t, 400)

	// Zoeken op code of naam en filter op locatie.
	newClient(t, e, coach, "C-0043", "Marie de Vries")
	if items := e.Do("GET", "/v1/clients?q=vries", reader, nil).Expect(t, 200).Items(t); len(items) != 1 || items[0]["code"] != "C-0043" {
		t.Fatalf("zoeken: %v", items)
	}
	if items := e.Do("GET", "/v1/clients?q=%25", reader, nil).Expect(t, 200).Items(t); len(items) != 0 {
		t.Fatalf("zoeken met %%: %v", items)
	}

	// Archiveren: daarna niet meer te wijzigen en niet in de standaardlijst.
	e.Do("POST", "/v1/clients/"+id+"/archive", reader, nil).Expect(t, 403)
	e.Do("POST", "/v1/clients/"+id+"/archive", coach, nil).Expect(t, 200)
	e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"volume": 10}).Expect(t, 409)
	e.Do("POST", "/v1/clients/"+id+"/profiles", coach, map[string]any{"name": "Avond"}).Expect(t, 409)
	if items := e.Do("GET", "/v1/clients", reader, nil).Expect(t, 200).Items(t); len(items) != 1 {
		t.Fatalf("lijst zonder archief: %v", items)
	}
	if items := e.Do("GET", "/v1/clients?include_archived=true", reader, nil).Expect(t, 200).Items(t); len(items) != 2 {
		t.Fatalf("lijst met archief: %v", items)
	}
	e.Do("GET", "/v1/clients/"+id, reader, nil).Expect(t, 200)
}

func TestProfiles(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	c := newClient(t, e, coach, "C-1", "Jan")
	id := c["id"].(string)
	base := "/v1/clients/" + id + "/profiles"

	e.Do("POST", base, reader, map[string]any{"name": "Avond"}).Expect(t, 403)
	for _, b := range []map[string]any{
		{"name": ""}, {"name": "x", "speech_rate": 1.5}, {"name": "x", "speech_rate": 0.6}, {"name": "x", "answer_wait_s": 5},
		{"name": "x", "speech_pause_s": 0.5}, {"name": "x", "key": "Hoofd"},
	} {
		if res := e.Do("POST", base, coach, b); res.Code != 422 {
			t.Errorf("%v: %d %s", b, res.Code, res.Body)
		}
	}
	p := e.Do("POST", base, coach, map[string]any{"name": "Avond rustig", "speech_rate": 0.85, "answer_wait_s": 120,
		"button_explanation": false, "short_steps": true, "speech_pause_s": 2.4}).Expect(t, 201).Map(t)
	if p["key"] != "avond-rustig" || p["speech_rate"] != 0.85 || p["answer_wait_s"] != float64(120) || p["short_steps"] != true ||
		p["button_explanation"] != false || p["speech_pause_s"] != 2.4 || p["active"] != false {
		t.Fatalf("profiel: %v", p)
	}
	pid := p["id"].(string)
	p2 := e.Do("POST", base, coach, map[string]any{"name": "Avond rustig"}).Expect(t, 201).Map(t)
	if p2["key"] != "avond-rustig-2" || p2["speech_pause_s"] != nil {
		t.Fatalf("tweede profiel: %v", p2)
	}
	e.Do("POST", base, coach, map[string]any{"name": "Dubbel", "key": "standaard"}).Expect(t, 409)

	upd := e.Do("PATCH", base+"/"+pid, coach, map[string]any{"speech_rate": 1.1, "speech_pause_s": nil}).Expect(t, 200).Map(t)
	if upd["speech_rate"] != 1.1 || upd["speech_pause_s"] != nil || upd["answer_wait_s"] != float64(120) {
		t.Fatalf("na wijzigen: %v", upd)
	}
	e.Do("PATCH", base+"/"+pid, coach, map[string]any{"speech_rate": 2}).Expect(t, 422)
	e.Do("PATCH", base+"/"+pid, reader, map[string]any{"speech_rate": 1}).Expect(t, 403)

	// Actief profiel wisselen en verwijderen.
	e.Do("PATCH", "/v1/clients/"+id, coach, map[string]any{"active_profile_id": pid}).Expect(t, 200)
	e.Do("DELETE", base+"/"+pid, coach, nil).Expect(t, 409) // actief
	e.Do("DELETE", base+"/"+p2["id"].(string), coach, nil).Expect(t, 204)
	std := c["active_profile_id"].(string)
	e.Do("DELETE", base+"/"+std, coach, nil).Expect(t, 204)
	e.Do("DELETE", base+"/"+pid, coach, nil).Expect(t, 409) // actief én laatste
	items := e.Do("GET", base, reader, nil).Expect(t, 200).Items(t)
	if len(items) != 1 || items[0]["id"] != pid || items[0]["active"] != true {
		t.Fatalf("over: %v", items)
	}
}

func TestActivitiesAndUpgrade(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	tpl := newTemplate(t, e, coach, "koffie", "Vul de waterkoker.", "Zet hem aan.", "Pak een beker.", "Schenk in.")
	cid := newClient(t, e, coach, "C-1", "Jan")["id"].(string)
	base := "/v1/clients/" + cid + "/activities"

	e.Do("POST", base, reader, map[string]any{"template_id": tpl}).Expect(t, 403)
	e.Do("POST", base, coach, map[string]any{"template_id": "00000000-0000-0000-0000-000000000000"}).Expect(t, 422)
	e.Do("POST", base, coach, map[string]any{"template_id": tpl, "version": 9}).Expect(t, 422)
	a := e.Do("POST", base, coach, map[string]any{"template_id": tpl}).Expect(t, 201).Map(t)
	aid := a["id"].(string)
	if a["key"] != "koffie" || a["template_version"] != float64(1) || a["update_available"] != false || a["enabled"] != true ||
		a["template_title"] != "koffie" {
		t.Fatalf("activiteit: %v", a)
	}
	// Tweede keer hetzelfde sjabloon krijgt een eigen sleutel.
	a2 := e.Do("POST", base, coach, map[string]any{"template_id": tpl, "enabled": false}).Expect(t, 201).Map(t)
	if a2["key"] != "koffie-2" || a2["enabled"] != false {
		t.Fatalf("tweede activiteit: %v", a2)
	}
	e.Do("POST", base, coach, map[string]any{"template_id": tpl, "key": "koffie"}).Expect(t, 409)

	// Aanpassingen per cliënt: een andere staptekst, een korte versie en een extra stap.
	own := map[string]any{"stappen": []any{
		map[string]any{"tekst": "Vul de rode waterkoker.", "kort": "Water erin."},
		map[string]any{"tekst": "Zet hem aan."},
		map[string]any{"tekst": "Pak een beker."},
		map[string]any{"tekst": "Schenk in."},
		map[string]any{"tekst": "Neem een koekje."},
	}}
	e.Do("PATCH", base+"/"+aid, reader, map[string]any{"overrides": own}).Expect(t, 403)
	e.Do("PATCH", base+"/"+aid, coach, map[string]any{"overrides": map[string]any{"id": "x"}}).Expect(t, 422)
	e.Do("PATCH", base+"/"+aid, coach, map[string]any{"overrides": map[string]any{"stappen": []any{}}}).Expect(t, 422)
	upd := e.Do("PATCH", base+"/"+aid, coach, map[string]any{"overrides": own}).Expect(t, 200).Map(t)
	if got := stepTexts(t, upd); len(got) != 5 || got[0] != "Vul de rode waterkoker." || got[4] != "Neem een koekje." {
		t.Fatalf("met aanpassingen: %v", got)
	}

	// Nieuwe sjabloonversie: update beschikbaar, de cliënt blijft op versie 1.
	e.Do("POST", "/v1/templates/"+tpl+"/versions", coach, map[string]any{"content": activity("Koffie zetten",
		"Vul de waterkoker.", "Zet hem aan.", "Pak een beker.", "Schenk voorzichtig in.")}).Expect(t, 201)
	cur := e.Do("GET", base+"/"+aid, reader, nil).Expect(t, 200).Map(t)
	if cur["update_available"] != true || cur["template_version"] != float64(1) || cur["latest_version"] != float64(2) {
		t.Fatalf("update beschikbaar: %v", cur)
	}
	if got := stepTexts(t, cur); got[3] != "Schenk in." {
		t.Fatalf("vastgepinde versie veranderd: %v", got)
	}

	// Voorbeeld en bijwerken zonder conflict: wijzigingen van beide kanten blijven.
	prev := e.Do("GET", base+"/"+aid+"/upgrade-preview", reader, nil).Expect(t, 200).Map(t)
	if prev["from_version"] != float64(1) || prev["to_version"] != float64(2) || len(prev["conflicts"].([]any)) != 0 {
		t.Fatalf("voorbeeld: %v", prev)
	}
	e.Do("POST", base+"/"+aid+"/upgrade", reader, nil).Expect(t, 403)
	up := e.Do("POST", base+"/"+aid+"/upgrade", coach, nil).Expect(t, 200).Map(t)
	got := stepTexts(t, up)
	if up["template_version"] != float64(2) || up["update_available"] != false || len(got) != 5 ||
		got[0] != "Vul de rode waterkoker." || got[3] != "Schenk voorzichtig in." || got[4] != "Neem een koekje." {
		t.Fatalf("na bijwerken: %v %v", up, got)
	}
	e.Do("POST", base+"/"+aid+"/upgrade", coach, nil).Expect(t, 409) // al nieuwste

	// Conflict: het sjabloon en de cliënt veranderen dezelfde stap.
	e.Do("POST", "/v1/templates/"+tpl+"/versions", coach, map[string]any{"content": activity("Koffie zetten",
		"Vul de waterkoker tot de streep.", "Zet hem aan.", "Pak een beker.", "Schenk voorzichtig in.")}).Expect(t, 201)
	res := e.Do("POST", base+"/"+aid+"/upgrade", coach, map[string]any{}).Expect(t, 409)
	var conflict struct {
		Error struct {
			Details struct {
				Conflicts []clients.Conflict `json:"conflicts"`
			} `json:"details"`
		} `json:"error"`
	}
	res.Decode(t, &conflict)
	cs := conflict.Error.Details.Conflicts
	if len(cs) != 1 || cs[0].Field != "stappen" || cs[0].Step != 1 {
		t.Fatalf("conflicten: %s", res.Body)
	}
	if v := e.Do("GET", base+"/"+aid, reader, nil).Expect(t, 200).Map(t); v["template_version"] != float64(2) {
		t.Fatalf("na geweigerd bijwerken: %v", v)
	}
	e.Do("POST", base+"/"+aid+"/upgrade", coach, map[string]any{"on_conflict": "misschien"}).Expect(t, 422)
	// Kies de tekst van het sjabloon: de korte versie van de cliënt vervalt met die stap, de extra stap blijft.
	up = e.Do("POST", base+"/"+aid+"/upgrade", coach, map[string]any{"on_conflict": "sjabloon"}).Expect(t, 200).Map(t)
	got = stepTexts(t, up)
	if up["template_version"] != float64(3) || got[0] != "Vul de waterkoker tot de streep." || got[4] != "Neem een koekje." {
		t.Fatalf("sjabloon gekozen: %v", got)
	}

	// Naar een oudere versie met aanpassing van de cliënt en zonder aanpassingen.
	up = e.Do("POST", base+"/"+aid+"/upgrade", coach, map[string]any{"version": 1, "keep_overrides": false}).Expect(t, 200).Map(t)
	if up["template_version"] != float64(1) || len(stepTexts(t, up)) != 4 || string(mustJSON(up["overrides"])) != "{}" {
		t.Fatalf("zonder aanpassingen: %v", up)
	}
	e.Do("POST", base+"/"+aid+"/upgrade", coach, map[string]any{"version": 7}).Expect(t, 422)

	// Het sjabloon telt de cliëntactiviteiten.
	if d := e.Do("GET", "/v1/templates/"+tpl, reader, nil).Expect(t, 200).Map(t); d["clients_using"] != float64(2) {
		t.Fatalf("clients_using: %v", d["clients_using"])
	}
	// Een gearchiveerd sjabloon kan niet meer worden toegevoegd, bestaande activiteiten werken door.
	e.Do("POST", "/v1/templates/"+tpl+"/archive", coach, nil).Expect(t, 200)
	e.Do("POST", base, coach, map[string]any{"template_id": tpl}).Expect(t, 422)
	if items := e.Do("GET", base, reader, nil).Expect(t, 200).Items(t); len(items) != 2 {
		t.Fatalf("activiteiten: %v", items)
	}

	// Verwijderen haalt ook de planning weg.
	e.Do("POST", "/v1/clients/"+cid+"/schedules", coach, map[string]any{"client_activity_id": aid, "time": "10:30", "days": []int{1}}).Expect(t, 201)
	e.Do("DELETE", base+"/"+aid, reader, nil).Expect(t, 403)
	e.Do("DELETE", base+"/"+aid, coach, nil).Expect(t, 204)
	e.Do("GET", base+"/"+aid, reader, nil).Expect(t, 404)
	if items := e.Do("GET", "/v1/clients/"+cid+"/schedules", reader, nil).Expect(t, 200).Items(t); len(items) != 0 {
		t.Fatalf("planning van verwijderde activiteit: %v", items)
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestSchedules(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	tpl := newTemplate(t, e, coach, "koffie", "Stap.")
	cid := newClient(t, e, coach, "C-1", "Jan")["id"].(string)
	other := newClient(t, e, coach, "C-2", "Piet")["id"].(string)
	aid := e.Do("POST", "/v1/clients/"+cid+"/activities", coach, map[string]any{"template_id": tpl}).Expect(t, 201).Map(t)["id"].(string)
	otherAct := e.Do("POST", "/v1/clients/"+other+"/activities", coach, map[string]any{"template_id": tpl}).Expect(t, 201).Map(t)["id"].(string)
	base := "/v1/clients/" + cid + "/schedules"

	for _, b := range []map[string]any{
		{"client_activity_id": aid, "time": "25:00", "days": []int{1}},
		{"client_activity_id": aid, "time": "10:00", "days": []int{}},
		{"client_activity_id": aid, "time": "10:00", "days": []int{1, 1}},
		{"client_activity_id": aid, "time": "10:00", "days": []int{0}},
		{"client_activity_id": otherAct, "time": "10:00", "days": []int{1}}, // activiteit van een andere cliënt
	} {
		if res := e.Do("POST", base, coach, b); res.Code != 422 {
			t.Errorf("%v: %d %s", b, res.Code, res.Body)
		}
	}
	e.Do("POST", base, reader, map[string]any{"client_activity_id": aid, "time": "10:30", "days": []int{1}}).Expect(t, 403)
	s := e.Do("POST", base, coach, map[string]any{"client_activity_id": aid, "time": "10:30", "days": []int{7, 1, 3}}).Expect(t, 201).Map(t)
	if s["key"] != "koffie-1030" || s["active"] != true || s["days"].([]any)[0] != float64(1) {
		t.Fatalf("planning: %v", s)
	}
	sid := s["id"].(string)
	upd := e.Do("PATCH", base+"/"+sid, coach, map[string]any{"time": "11:00", "active": false}).Expect(t, 200).Map(t)
	if upd["time"] != "11:00" || upd["active"] != false || len(upd["days"].([]any)) != 3 {
		t.Fatalf("na wijzigen: %v", upd)
	}
	e.Do("PATCH", base+"/"+sid, coach, map[string]any{"client_activity_id": otherAct}).Expect(t, 422)
	e.Do("PATCH", base+"/"+sid, reader, map[string]any{"active": true}).Expect(t, 403)
	// Een planningsmoment van cliënt 1 bestaat niet onder cliënt 2.
	e.Do("PATCH", "/v1/clients/"+other+"/schedules/"+sid, coach, map[string]any{"active": true}).Expect(t, 404)
	e.Do("DELETE", "/v1/clients/"+other+"/schedules/"+sid, coach, nil).Expect(t, 404)
	if items := e.Do("GET", base, reader, nil).Expect(t, 200).Items(t); len(items) != 1 {
		t.Fatalf("planning: %v", items)
	}
	e.Do("DELETE", base+"/"+sid, coach, nil).Expect(t, 204)
	e.Do("DELETE", base+"/"+sid, coach, nil).Expect(t, 404)
}

func TestReadsAreAuditedWithoutNames(t *testing.T) {
	e := orgtest.New(t)
	admin := e.Login("anna@example.org", "de-linde", "admin")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	const name = "Wilhelmina Zonnebloem"
	cid := newClient(t, e, admin, "C-77", name)["id"].(string)
	tpl := newTemplate(t, e, admin, "koffie", "Stap.")
	e.Do("POST", "/v1/clients/"+cid+"/activities", admin, map[string]any{"template_id": tpl}).Expect(t, 201)
	e.Do("PATCH", "/v1/clients/"+cid, admin, map[string]any{"display_name": name + " Jr."}).Expect(t, 200)

	for _, p := range []string{"", "/activities", "/profiles", "/schedules"} {
		e.Do("GET", "/v1/clients/"+cid+p, reader, nil).Expect(t, 200)
	}
	e.Do("GET", "/v1/clients?q=Wilhelmina", reader, nil).Expect(t, 200)

	var page struct {
		Items []map[string]any `json:"items"`
	}
	e.Do("GET", "/v1/audit-log?limit=200", admin, nil).Expect(t, 200).Decode(t, &page)
	seen := map[string]bool{}
	for _, it := range page.Items {
		if it["actor_user_id"] == reader.Identity.UserID {
			seen[it["action"].(string)] = true
		}
	}
	for _, action := range []string{"client.viewed", "client.activities_viewed", "client.profiles_viewed", "client.schedules_viewed", "client.listed"} {
		if !seen[action] {
			t.Errorf("geen auditregel %s voor het lezen (gezien: %v)", action, seen)
		}
	}
	raw, _ := json.Marshal(page.Items)
	if strings.Contains(string(raw), "Wilhelmina") || strings.Contains(string(raw), "Zonnebloem") {
		t.Fatalf("naam van de cliënt in het auditlog: %s", raw)
	}
	if logs := e.Logs.String(); strings.Contains(logs, "Wilhelmina") || strings.Contains(logs, "Zonnebloem") {
		t.Fatalf("naam van de cliënt in het log: %s", logs)
	}
	if !strings.Contains(e.Logs.String(), `"msg":"verzoek"`) {
		t.Fatal("het toegangslog is niet getest (geen regels)")
	}
}

// TestClientsAreIsolated bewijst via de HTTP-API dat organisatie B niets van organisatie A ziet
// of kan wijzigen, voor elke route van cliënten, activiteiten, profielen en planning.
func TestClientsAreIsolated(t *testing.T) {
	e := orgtest.New(t)
	a := e.Login("anna@example.org", "org-a", "admin")
	b := e.Login("ben@example.org", "org-b", "admin")
	tplA := newTemplate(t, e, a, "koffie", "Stap A.")
	tplB := newTemplate(t, e, b, "koffie", "Stap B.")
	clientA := newClient(t, e, a, "C-1", "Cliënt van A")
	cid := clientA["id"].(string)
	pid := clientA["active_profile_id"].(string)
	aid := e.Do("POST", "/v1/clients/"+cid+"/activities", a, map[string]any{"template_id": tplA}).Expect(t, 201).Map(t)["id"].(string)
	sid := e.Do("POST", "/v1/clients/"+cid+"/schedules", a, map[string]any{"client_activity_id": aid, "time": "09:00", "days": []int{1}}).
		Expect(t, 201).Map(t)["id"].(string)
	clientB := newClient(t, e, b, "C-1", "Cliënt van B") // zelfde code mag in een andere organisatie
	cidB := clientB["id"].(string)

	if items := e.Do("GET", "/v1/clients?include_archived=true", b, nil).Expect(t, 200).Items(t); len(items) != 1 || items[0]["id"] != cidB {
		t.Fatalf("B ziet: %v", items)
	}
	c := "/v1/clients/" + cid
	routes := []struct {
		method, path string
		body         any
	}{
		{"GET", c, nil},
		{"PATCH", c, map[string]any{"volume": 1}},
		{"POST", c + "/archive", nil},
		{"GET", c + "/activities", nil},
		{"POST", c + "/activities", map[string]any{"template_id": tplB}},
		{"GET", c + "/activities/" + aid, nil},
		{"PATCH", c + "/activities/" + aid, map[string]any{"enabled": false}},
		{"DELETE", c + "/activities/" + aid, nil},
		{"POST", c + "/activities/" + aid + "/upgrade", nil},
		{"GET", c + "/activities/" + aid + "/upgrade-preview", nil},
		{"GET", c + "/profiles", nil},
		{"POST", c + "/profiles", map[string]any{"name": "Gekaapt"}},
		{"PATCH", c + "/profiles/" + pid, map[string]any{"name": "Gekaapt"}},
		{"DELETE", c + "/profiles/" + pid, nil},
		{"GET", c + "/schedules", nil},
		{"POST", c + "/schedules", map[string]any{"client_activity_id": aid, "time": "09:00", "days": []int{1}}},
		{"PATCH", c + "/schedules/" + sid, map[string]any{"active": false}},
		{"DELETE", c + "/schedules/" + sid, nil},
	}
	for _, rt := range routes {
		if res := e.Do(rt.method, rt.path, b, rt.body); res.Code != 404 {
			t.Errorf("B %s %s: %d %s", rt.method, rt.path, res.Code, res.Body)
		}
	}
	// Ook via de eigen cliënt van B kan B niet bij de activiteit, het profiel of het sjabloon van A.
	cb := "/v1/clients/" + cidB
	e.Do("POST", cb+"/activities", b, map[string]any{"template_id": tplA}).Expect(t, 422)
	e.Do("GET", cb+"/activities/"+aid, b, nil).Expect(t, 404)
	e.Do("POST", cb+"/schedules", b, map[string]any{"client_activity_id": aid, "time": "09:00", "days": []int{1}}).Expect(t, 422)
	e.Do("PATCH", cb, b, map[string]any{"active_profile_id": pid}).Expect(t, 422)
	e.Do("PATCH", cb+"/profiles/"+pid, b, map[string]any{"name": "x"}).Expect(t, 404)

	// Bij A is niets veranderd.
	got := e.Do("GET", c, a, nil).Expect(t, 200).Map(t)
	if got["volume"] != float64(70) || got["archived_at"] != nil {
		t.Fatalf("A na pogingen van B: %v", got)
	}
	if acts := e.Do("GET", c+"/activities", a, nil).Expect(t, 200).Items(t); len(acts) != 1 || acts[0]["enabled"] != true {
		t.Fatalf("activiteiten van A: %v", acts)
	}
	if ps := e.Do("GET", c+"/profiles", a, nil).Expect(t, 200).Items(t); len(ps) != 1 || ps[0]["name"] != "Standaard" {
		t.Fatalf("profielen van A: %v", ps)
	}
	if ss := e.Do("GET", c+"/schedules", a, nil).Expect(t, 200).Items(t); len(ss) != 1 || ss[0]["active"] != true {
		t.Fatalf("planning van A: %v", ss)
	}
}

// TestReadOnlyCannotWrite controleert dat alleen_lezen elke schrijfroute van cliënten geweigerd krijgt.
func TestReadOnlyCannotWrite(t *testing.T) {
	e := orgtest.New(t)
	coach := e.Login("bea@example.org", "de-linde", "begeleider")
	reader := e.Login("rob@example.org", "de-linde", "alleen_lezen")
	tpl := newTemplate(t, e, coach, "koffie", "Stap.")
	cl := newClient(t, e, coach, "C-1", "Jan")
	cid, pid := cl["id"].(string), cl["active_profile_id"].(string)
	aid := e.Do("POST", "/v1/clients/"+cid+"/activities", coach, map[string]any{"template_id": tpl}).Expect(t, 201).Map(t)["id"].(string)
	sid := e.Do("POST", "/v1/clients/"+cid+"/schedules", coach, map[string]any{"client_activity_id": aid, "time": "09:00", "days": []int{1}}).
		Expect(t, 201).Map(t)["id"].(string)
	c := "/v1/clients/" + cid
	for _, rt := range []struct{ method, path string }{
		{"POST", "/v1/clients"}, {"PATCH", c}, {"POST", c + "/archive"},
		{"POST", c + "/activities"}, {"PATCH", c + "/activities/" + aid}, {"DELETE", c + "/activities/" + aid},
		{"POST", c + "/activities/" + aid + "/upgrade"},
		{"POST", c + "/profiles"}, {"PATCH", c + "/profiles/" + pid}, {"DELETE", c + "/profiles/" + pid},
		{"POST", c + "/schedules"}, {"PATCH", c + "/schedules/" + sid}, {"DELETE", c + "/schedules/" + sid},
	} {
		if res := e.Do(rt.method, rt.path, reader, map[string]any{}); res.Code != 403 {
			t.Errorf("alleen_lezen %s %s: %d", rt.method, rt.path, res.Code)
		}
	}
	if items := e.Do("GET", c+"/activities", reader, nil).Expect(t, 200).Items(t); len(items) != 1 {
		t.Fatalf("alleen_lezen kan niet lezen: %v", items)
	}
}
