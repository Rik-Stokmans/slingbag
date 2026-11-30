package clients

import (
	"encoding/json"
	"strings"
	"testing"
)

// content maakt een activiteit met de gegeven stapteksten ("tekst|kort" voor een korte versie).
func content(naam string, steps ...string) []byte {
	type step struct {
		Tekst  string  `json:"tekst"`
		Opname *string `json:"opname"`
		Kort   *string `json:"kort,omitempty"`
	}
	list := []step{}
	for _, s := range steps {
		tekst, kort, ok := strings.Cut(s, "|")
		st := step{Tekst: tekst}
		if ok {
			st.Kort = &kort
		}
		list = append(list, st)
	}
	b, _ := json.Marshal(map[string]any{"naam": naam, "uitnodiging": map[string]any{"tekst": "Zullen we?", "opname": nil}, "stappen": list})
	return b
}

func stepsOf(t *testing.T, raw []byte) []string {
	t.Helper()
	var c struct {
		Stappen []struct {
			Tekst string  `json:"tekst"`
			Kort  *string `json:"kort"`
		} `json:"stappen"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, s := range c.Stappen {
		if s.Kort != nil {
			out = append(out, s.Tekst+"|"+*s.Kort)
		} else {
			out = append(out, s.Tekst)
		}
	}
	return out
}

func overridesWithSteps(steps ...string) []byte {
	var c map[string]json.RawMessage
	_ = json.Unmarshal(content("x", steps...), &c)
	b, _ := json.Marshal(map[string]json.RawMessage{"stappen": c["stappen"]})
	return b
}

func TestResolveContent(t *testing.T) {
	base := content("Koffie", "A", "B")
	got, err := ResolveContent(base, []byte(`{"naam": "Koffie voor Jan", "afsluiting": null}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"naam":"Koffie voor Jan","uitnodiging":{"tekst":"Zullen we?","opname":null},"stappen":[{"tekst":"A","opname":null},{"tekst":"B","opname":null}]}`
	if string(got) != want {
		t.Fatalf("resultaat:\n%s\n%s", got, want)
	}
	if _, err := ResolveContent(base, []byte(`{"id": "x"}`)); err == nil {
		t.Fatal("onbekend veld in aanpassingen geaccepteerd")
	}
}

func TestNormalizeOverrides(t *testing.T) {
	base := content("Koffie", "A", "B")
	// Een aanpassing die gelijk is aan het sjabloon valt weg; een echte blijft.
	norm, _, errs, err := NormalizeOverrides(base, []byte(`{"naam": " Koffie ", "stappen": [{"tekst": "A"}, {"tekst": "B", "kort": "b"}]}`))
	if err != nil || len(errs) != 0 {
		t.Fatal(err, errs)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(norm, &m)
	if _, ok := m["naam"]; ok || len(m) != 1 {
		t.Fatalf("genormaliseerd: %s", norm)
	}
	if got := stepsOf(t, []byte(`{"stappen":`+string(m["stappen"])+`}`)); strings.Join(got, ",") != "A,B|b" {
		t.Fatalf("stappen: %v", got)
	}
	_, _, errs, err = NormalizeOverrides(base, []byte(`{"stappen": [{"tekst": "A", "kort": "`+strings.Repeat("k", 201)+`"}]}`))
	if err != nil || errs["overrides.stappen[0].kort"] == "" {
		t.Fatalf("te lange korte versie: %v %v", errs, err)
	}
}

func TestMergeUpgradeSteps(t *testing.T) {
	cases := []struct {
		name          string
		old, new, own []string
		want          []string
		conflicts     int
		wantTemplate  []string // resultaat bij voorkeur voor het sjabloon (nil = gelijk aan want)
	}{
		{name: "sjabloon wijzigt een andere stap",
			old: []string{"A", "B", "C", "D"}, own: []string{"A", "B2", "C", "D"}, new: []string{"A", "B", "C", "D2"},
			want: []string{"A", "B2", "C", "D2"}},
		{name: "aangrenzende stappen", old: []string{"A", "B", "C"}, own: []string{"A", "B2", "C"}, new: []string{"A", "B", "C2"},
			want: []string{"A", "B2", "C2"}},
		{name: "extra stap van de cliënt blijft, sjabloon voegt stap toe",
			old: []string{"A", "B"}, own: []string{"A", "B", "X"}, new: []string{"A0", "A", "B"},
			want: []string{"A0", "A", "B", "X"}},
		{name: "cliënt voegt stap toe na een stap die het sjabloon verandert",
			old: []string{"A", "B"}, own: []string{"A", "B", "X"}, new: []string{"A", "B2"},
			want: []string{"A", "B2", "X"}},
		{name: "sjabloon voegt stap toe na een stap die de cliënt verandert",
			old: []string{"A", "B"}, own: []string{"A", "B2"}, new: []string{"A", "B", "Y"},
			want: []string{"A", "B2", "Y"}},
		{name: "cliënt haalt een stap weg die het sjabloon verandert",
			old: []string{"A", "B", "C"}, own: []string{"A", "C", "X"}, new: []string{"A", "B2", "C"},
			// De extra stap X staat los van het conflict en blijft in beide gevallen.
			want: []string{"A", "C", "X"}, conflicts: 1, wantTemplate: []string{"A", "B2", "C", "X"}},
		{name: "korte versie van de cliënt bij gewijzigde andere stap",
			old: []string{"A", "B"}, own: []string{"A|a", "B"}, new: []string{"A", "B2"},
			want: []string{"A|a", "B2"}},
		{name: "beide wijzigen dezelfde stap verschillend",
			old: []string{"A", "B", "C"}, own: []string{"A", "B-client", "C"}, new: []string{"A", "B-sjabloon", "C"},
			want: []string{"A", "B-client", "C"}, conflicts: 1, wantTemplate: []string{"A", "B-sjabloon", "C"}},
		{name: "beide wijzigen dezelfde stap gelijk",
			old: []string{"A", "B"}, own: []string{"A", "B2"}, new: []string{"A", "B2"}, want: []string{"A", "B2"}},
		{name: "sjabloon verwijdert een stap die de cliënt aanpaste",
			old: []string{"A", "B", "C"}, own: []string{"A", "B2", "C"}, new: []string{"A", "C"},
			want: []string{"A", "B2", "C"}, conflicts: 1, wantTemplate: []string{"A", "C"}},
		{name: "beide voegen op dezelfde plek iets toe",
			old: []string{"A", "B"}, own: []string{"A", "X", "B"}, new: []string{"A", "Y", "B"},
			want: []string{"A", "X", "B"}, conflicts: 1, wantTemplate: []string{"A", "Y", "B"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, preferTemplate := range []bool{false, true} {
				merged, conflicts, err := MergeUpgrade(content("K", tc.old...), content("K", tc.new...), overridesWithSteps(tc.own...), preferTemplate)
				if err != nil {
					t.Fatal(err)
				}
				if len(conflicts) != tc.conflicts {
					t.Fatalf("conflicten: %+v", conflicts)
				}
				want := tc.want
				if preferTemplate && tc.wantTemplate != nil {
					want = tc.wantTemplate
				}
				final, err := ResolveContent(content("K", tc.new...), merged)
				if err != nil {
					t.Fatal(err)
				}
				if got := stepsOf(t, final); strings.Join(got, ",") != strings.Join(want, ",") {
					t.Fatalf("voorkeur sjabloon=%v: kreeg %v, verwacht %v (aanpassingen %s)", preferTemplate, got, want, merged)
				}
			}
		})
	}
}

func TestMergeUpgradeFields(t *testing.T) {
	old, nieuw := content("Koffie", "A"), content("Koffie zetten", "A")
	// Alleen de cliënt veranderde de naam en het sjabloon niet: geen conflict.
	merged, cs, err := MergeUpgrade(old, content("Koffie", "A", "B"), []byte(`{"naam":"Koffie voor Jan"}`), false)
	if err != nil || len(cs) != 0 || !strings.Contains(string(merged), "Koffie voor Jan") {
		t.Fatalf("alleen cliënt: %s %+v %v", merged, cs, err)
	}
	// Beide veranderden de naam: conflict met de drie waarden.
	merged, cs, err = MergeUpgrade(old, nieuw, []byte(`{"naam":"Koffie voor Jan"}`), false)
	if err != nil || len(cs) != 1 || cs[0].Field != "naam" || cs[0].Base != "Koffie" || cs[0].Override != "Koffie voor Jan" || cs[0].Template != "Koffie zetten" {
		t.Fatalf("conflict naam: %+v %v", cs, err)
	}
	if !strings.Contains(string(merged), "Koffie voor Jan") {
		t.Fatalf("aanpassing gehouden: %s", merged)
	}
	merged, _, _ = MergeUpgrade(old, nieuw, []byte(`{"naam":"Koffie voor Jan"}`), true)
	if string(merged) != "{}" {
		t.Fatalf("sjabloon gekozen: %s", merged)
	}
	// Het sjabloon heeft nu zelf de tekst van de aanpassing: aanpassing vervalt zonder conflict.
	merged, cs, _ = MergeUpgrade(old, nieuw, []byte(`{"naam":"Koffie zetten"}`), false)
	if string(merged) != "{}" || len(cs) != 0 {
		t.Fatalf("overbodige aanpassing: %s %+v", merged, cs)
	}
}

func TestToKey(t *testing.T) {
	for in, want := range map[string]string{"Koffie zetten": "koffie-zetten", "Één été": "een-ete", "  ": "x", "Avond!!": "avond",
		strings.Repeat("a", 50): strings.Repeat("a", 40)} {
		if got := toKey(in, "x"); got != want || !keyPattern.MatchString(got) {
			t.Errorf("toKey(%q) = %q, verwacht %q", in, got, want)
		}
	}
}
