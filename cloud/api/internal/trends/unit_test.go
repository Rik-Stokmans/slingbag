package trends

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

func TestPeriodHelpers(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Amsterdam")
	// Maandag 00:30 in Amsterdam is in UTC nog zondag; de lokale datum telt.
	mondayEarly := time.Date(2026, 11, 30, 0, 30, 0, 0, loc)
	if d := dateOf(mondayEarly, loc); d.Format(DateFormat) != "2026-11-30" {
		t.Fatalf("lokale datum: %s", d)
	}
	if m := mondayOf(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)); m.Format(DateFormat) != "2026-11-30" {
		t.Fatalf("maandag van zondag 6 december: %s", m)
	}
	from, to := weekRange(time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC), loc)
	if from.UTC().Format(time.RFC3339) != "2026-11-22T23:00:00Z" || to.Sub(from) != 7*24*time.Hour {
		t.Fatalf("week: %s – %s", from, to)
	}
	if isoWeekday(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)) != 6 || dayPart(5) != "nacht" || dayPart(18) != "avond" {
		t.Fatal("weekdag of dagdeel")
	}
}

func TestGroupSimilar(t *testing.T) {
	base := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	items := []SummaryItem{
		{At: base, Category: "orientatie", Text: "Vroeg welke dag het is."},
		{At: base.Add(time.Hour), Category: "activiteit", Text: "Wilde koffie zetten."},
		{At: base.Add(2 * time.Hour), Category: "orientatie", Text: "Vraagt welke dag het vandaag is."},
		{At: base.Add(3 * time.Hour), Category: "gezelschap", Text: "Wilde graag even praten over vroeger."},
		{At: base.Add(4 * time.Hour), Category: "overig", Text: "Vroeg welke dag het is."},
		{At: base.Add(5 * time.Hour), Category: "activiteit", Text: "Wil koffie zetten en vroeg naar de stappen."},
	}
	groups := GroupSimilar(items, DefaultSimilarity, 2)
	if len(groups) != 2 {
		t.Fatalf("verwacht 2 groepen, kreeg %+v", groups)
	}
	g := groups[0]
	if g.Count != 3 || g.Text != "Vroeg welke dag het is." || g.Category != "orientatie" || !g.FirstAt.Equal(base) ||
		!g.LastAt.Equal(base.Add(4*time.Hour)) || len(g.Examples) != 1 {
		t.Fatalf("eerste groep: %+v", g)
	}
	if groups[1].Count != 2 || groups[1].Category != "activiteit" {
		t.Fatalf("tweede groep: %+v", groups[1])
	}
	if len(GroupSimilar(items[:2], DefaultSimilarity, 2)) != 0 {
		t.Fatal("losse vragen zijn geen herhaling")
	}
	if s := jaccard(tokens("De gebruiker vroeg iets."), tokens("Vroeg de begeleider iets")); s != 0 {
		t.Fatalf("alleen stopwoorden horen niets te matchen: %v", s)
	}
}

func testFigures() *figureSet {
	cur := *newSeries(time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC))
	cur.HelpConversations, cur.Urgent = 5, 1
	cur.ByHour[20], cur.ByHour[21], cur.ByHour[9] = 3, 1, 1
	cur.ByCategory["orientatie"] = 3
	cur.ByOutcomeGroup["opgelost_door_ai"] = 2
	prev := *newSeries(time.Date(2026, 11, 16, 0, 0, 0, 0, time.UTC))
	prev.HelpConversations = 2
	prev.ByHour[10] = 2
	return buildFigures(cur, prev, []RepeatedGroup{{Text: "Vroeg welke dag het is.", Count: 3}},
		[]StepHelp{{Activity: "koffie", Step: intp(2), Total: 2}})
}

func intp(i int) *int { return &i }

func TestFigureSet(t *testing.T) {
	f := testFigures()
	for k, want := range map[string]float64{"gesprekken": 5, "gesprekken_vorige_week": 2, "gesprekken_verandering_pct": 150,
		"dagdeel_avond": 4, "dagdeel_avond_vorige_week": 0, "categorie_orientatie": 3, "herhaalde_vraag_1": 3,
		"begeleiderhulp_koffie_stap_2": 2, "spoed": 1} {
		if got, ok := f.vals[k]; !ok || got != want {
			t.Errorf("%s = %v (bestaat: %v), verwacht %v", k, got, ok, want)
		}
	}
	if _, ok := f.vals["spoed_verandering_pct"]; ok {
		t.Error("geen percentage als de vorige week 0 was")
	}
	if ev := f.evidence([]string{"gesprekken"}); ev[0] != "Hulpknopgesprekken deze week: 5" {
		t.Errorf("onderbouwing: %v", ev)
	}
	cases := []struct {
		text string
		keys []string
		ok   bool
	}{
		{"Vaker hulp gevraagd in de avond (4 gesprekken, vorige week 0).", []string{"dagdeel_avond", "dagdeel_avond_vorige_week"}, true},
		{"150% meer gesprekken dan vorige week.", []string{"gesprekken_verandering_pct"}, true},
		{"Er waren 7 gesprekken.", []string{"gesprekken"}, false},
		{"Er waren 5 gesprekken.", []string{"bestaat_niet"}, false},
		{"Er waren 5 gesprekken.", nil, false},
		{"Dit wijst op cognitieve achteruitgang.", []string{"gesprekken"}, false},
		{"Past bij beginnende dementie (5 gesprekken).", []string{"gesprekken"}, false},
		{"Bij stap 2 van koffie hielp een begeleider 2 keer.", []string{"begeleiderhulp_koffie_stap_2"}, true},
		{"", []string{"gesprekken"}, false},
	}
	for _, c := range cases {
		if err := f.checkStatement(c.text, c.keys); (err == nil) != c.ok {
			t.Errorf("%q %v: fout=%v, verwacht ok=%v", c.text, c.keys, err, c.ok)
		}
	}
}

func TestApplyModelOutput(t *testing.T) {
	f := testFigures()
	raw := "```json\n" + `{"samenvatting":{"tekst":"Deze week 5 gesprekken, vorige week 2.","onderbouwing":["gesprekken","gesprekken_vorige_week"]},
	"signalen":[
	 {"soort":"meer","tekst":"Vaker hulp in de avond: 4 gesprekken.","onderbouwing":["dagdeel_avond"]},
	 {"soort":"slechter","tekst":"Onbekende soort.","onderbouwing":["gesprekken"]},
	 {"soort":"aandacht","tekst":"Er waren 9 spoedmeldingen.","onderbouwing":["spoed"]},
	 {"soort":"aandacht","tekst":"Een vraag kwam 3 keer terug.","onderbouwing":["herhaalde_vraag_1"]}
	]}` + "\n```"
	var c digestContent
	if err := applyModelOutput(raw, f, &c); err != nil {
		t.Fatal(err)
	}
	if c.Samenvatting != "Deze week 5 gesprekken, vorige week 2." || len(c.Signalen) != 2 || c.VerworpenSignalen != 2 {
		t.Fatalf("inhoud: %+v", c)
	}
	if c.Signalen[0].Onderbouwing[0] != "Gesprekken in de avond deze week: 4" {
		t.Fatalf("onderbouwing: %v", c.Signalen[0].Onderbouwing)
	}
	// Een samenvatting zonder geldige onderbouwing wordt vervangen door een vaste zin.
	var c2 digestContent
	_ = applyModelOutput(`{"samenvatting":{"tekst":"Het gaat achteruit.","onderbouwing":["gesprekken"]},"signalen":[]}`, f, &c2)
	if c2.Samenvatting != "Deze week 5 hulpknopgesprekken, vorige week 2." || len(c2.SamenvattingOnderbouwing) != 2 {
		t.Fatalf("terugval: %+v", c2)
	}
	if err := applyModelOutput("geen json", f, &digestContent{}); err == nil {
		t.Fatal("geen JSON hoort een fout te geven")
	}
	// Hooguit MaxSignals signalen.
	var many []string
	for i := 0; i < 8; i++ {
		many = append(many, `{"soort":"meer","tekst":"Meer gesprekken.","onderbouwing":["gesprekken"]}`)
	}
	var c3 digestContent
	_ = applyModelOutput(`{"samenvatting":{"tekst":"x","onderbouwing":["gesprekken"]},"signalen":[`+strings.Join(many, ",")+`]}`, f, &c3)
	if len(c3.Signalen) != MaxSignals || c3.VerworpenSignalen != 3 {
		t.Fatalf("maximum: %d signalen, %d verworpen", len(c3.Signalen), c3.VerworpenSignalen)
	}
}

func TestToolDefsAreValid(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range toolDefs() {
		var schema map[string]any
		if err := json.Unmarshal(tool.Function.Parameters, &schema); err != nil {
			t.Fatalf("%s: ongeldig schema: %v", tool.Function.Name, err)
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Fatalf("%s: schema moet een gesloten object zijn", tool.Function.Name)
		}
		names[tool.Function.Name] = true
	}
	for _, n := range []string{ToolListClients, ToolClientTrend, ToolComparePeriods, ToolTopCategories, ToolRepeated} {
		if !names[n] {
			t.Fatalf("tool %s ontbreekt", n)
		}
	}
	if len(names) != 5 {
		t.Fatalf("precies vijf vaste tools, kreeg %d", len(names))
	}
	var dst struct {
		Van string `json:"van"`
	}
	var te toolError
	if err := decodeArgs(`{"van":"2026-11-01","sql":"DROP TABLE clients"}`, &dst); !errors.As(err, &te) {
		t.Fatalf("onbekende argumenten horen geweigerd te worden: %v", err)
	}
}
