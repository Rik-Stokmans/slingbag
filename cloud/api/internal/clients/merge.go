package clients

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/templates"
)

// Aanpassingen (overrides) per cliënt zijn een gedeeltelijke activiteit: elk veld vervangt het
// veld uit de vastgepinde sjabloonversie (docs/protocol.md: "per veld de overrides eroverheen").
// Een gewijzigde staptekst, een andere korte versie of een extra stap staan dus in een eigen,
// volledige lijst "stappen". Bij bijwerken naar een nieuwe sjabloonversie voegt MergeUpgrade die
// lijst per stap samen met de wijzigingen in het sjabloon (driewegsamenvoeging met de vastgepinde
// versie als basis), zodat alleen echte botsingen als conflict terugkomen.

// overrideFields zijn de velden die een aanpassing mag vervangen, in vaste volgorde.
var overrideFields = []string{"naam", "uitnodiging", "stappen", "afsluiting", "en"}

func isOverrideField(k string) bool {
	for _, f := range overrideFields {
		if f == k {
			return true
		}
	}
	return false
}

// decodeObject leest een JSON-object als map; leeg of null geeft een lege map.
func decodeObject(raw []byte) (map[string]json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return m, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]json.RawMessage{}
	}
	return m, nil
}

// resolve legt de aanpassingen over de inhoud en geeft de genormaliseerde, nog niet
// gevalideerde inhoud terug.
func resolve(base, overrides []byte) (templates.Content, error) {
	m, err := decodeObject(base)
	if err != nil {
		return templates.Content{}, fmt.Errorf("sjablooninhoud: %w", err)
	}
	o, err := decodeObject(overrides)
	if err != nil {
		return templates.Content{}, fmt.Errorf("aanpassingen: %w", err)
	}
	for k, v := range o {
		if !isOverrideField(k) {
			return templates.Content{}, fmt.Errorf("aanpassingen: onbekend veld %q", k)
		}
		m[k] = v
	}
	merged, err := json.Marshal(m)
	if err != nil {
		return templates.Content{}, err
	}
	c, err := templates.ParseContent(merged)
	if err != nil {
		return c, err
	}
	c.Normalize()
	return c, nil
}

// ResolveContent geeft de uiteindelijke inhoud van een cliëntactiviteit: de vastgepinde
// sjabloonversie (content) met per veld de aanpassingen (overrides) eroverheen, genormaliseerd
// zoals in config.json. Bedoeld voor internal/sync bij het opbouwen van een instellingenpakket.
func ResolveContent(content, overrides []byte) (json.RawMessage, error) {
	c, err := resolve(content, overrides)
	if err != nil {
		return nil, err
	}
	return c.JSON(), nil
}

// fields geeft de velden van genormaliseerde inhoud als JSON; een ontbrekend veld is null.
func fields(c templates.Content) map[string]json.RawMessage {
	m, _ := decodeObject(c.JSON())
	for _, f := range overrideFields {
		if _, ok := m[f]; !ok {
			m[f] = json.RawMessage("null")
		}
	}
	return m
}

func jsonEqual(a, b json.RawMessage) bool {
	var x, y any
	if len(bytes.TrimSpace(a)) == 0 {
		a = json.RawMessage("null")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		b = json.RawMessage("null")
	}
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	return reflect.DeepEqual(x, y)
}

// NormalizeOverrides controleert aanpassingen tegen de basisinhoud en geeft ze genormaliseerd
// terug: overbodige velden (gelijk aan de basis) vallen weg. fieldErrs bevat validatiefouten van
// de uiteindelijke inhoud, met "overrides." als voorvoegsel.
func NormalizeOverrides(base, overrides []byte) (normalized json.RawMessage, effective templates.Content, fieldErrs map[string]string, err error) {
	o, err := decodeObject(overrides)
	if err != nil {
		return nil, effective, nil, fmt.Errorf("aanpassingen: %w", err)
	}
	effective, err = resolve(base, overrides)
	if err != nil {
		return nil, effective, nil, err
	}
	fieldErrs = effective.Validate("overrides")
	baseContent, err := resolve(base, nil)
	if err != nil {
		return nil, effective, nil, err
	}
	bf, ef := fields(baseContent), fields(effective)
	out := map[string]json.RawMessage{}
	for _, k := range overrideFields {
		if _, ok := o[k]; !ok {
			continue
		}
		if !jsonEqual(ef[k], bf[k]) {
			out[k] = ef[k]
		}
	}
	normalized, err = json.Marshal(out)
	return normalized, effective, fieldErrs, err
}

// Conflict is een onderdeel dat zowel de cliënt als het sjabloon heeft veranderd
// (openapi: ActivityUpgradeConflict). Step is 1-based in de vastgepinde versie.
type Conflict struct {
	Field    string `json:"field"`
	Step     int    `json:"step,omitempty"`
	Base     any    `json:"base"`
	Override any    `json:"override"`
	Template any    `json:"template"`
}

// Strategieën bij conflicten (upgrade: on_conflict).
const (
	ConflictRefuse   = "weigeren"
	ConflictOverride = "aanpassing"
	ConflictTemplate = "sjabloon"
)

// MergeUpgrade voegt aanpassingen die op oldContent zijn gebaseerd samen met newContent.
// Per veld: heeft alleen de cliënt iets veranderd, dan blijft de aanpassing; heeft alleen het
// sjabloon iets veranderd, dan komt de nieuwe sjabloontekst; hebben beide hetzelfde veranderd,
// dan is dat geen conflict. Stappen worden per stap samengevoegd. Bij een echt conflict kiest
// preferTemplate de kant: false = aanpassing van de cliënt, true = nieuwe sjabloonversie.
// Het resultaat is genormaliseerd ten opzichte van newContent.
func MergeUpgrade(oldContent, newContent, overrides []byte, preferTemplate bool) (json.RawMessage, []Conflict, error) {
	x, err := decodeObject(overrides)
	if err != nil {
		return nil, nil, fmt.Errorf("aanpassingen: %w", err)
	}
	oldC, err := resolve(oldContent, nil)
	if err != nil {
		return nil, nil, err
	}
	newC, err := resolve(newContent, nil)
	if err != nil {
		return nil, nil, err
	}
	// Aanpassingen eerst normaliseren tegen de oude versie, zodat alle velden dezelfde vorm hebben.
	ownC, err := resolve(oldContent, overrides)
	if err != nil {
		return nil, nil, err
	}
	of, nf, xf := fields(oldC), fields(newC), fields(ownC)
	conflicts := []Conflict{}
	out := map[string]json.RawMessage{}
	for _, k := range overrideFields {
		if _, ok := x[k]; !ok {
			continue
		}
		if k == "stappen" {
			merged, cs := mergeSteps(oldC.Stappen, ownC.Stappen, newC.Stappen, preferTemplate)
			conflicts = append(conflicts, cs...)
			raw, err := json.Marshal(merged)
			if err != nil {
				return nil, nil, err
			}
			if !jsonEqual(raw, nf[k]) {
				out[k] = raw
			}
			continue
		}
		switch {
		case jsonEqual(xf[k], nf[k]):
			// Het sjabloon heeft nu zelf deze tekst: de aanpassing is overbodig.
		case jsonEqual(of[k], nf[k]):
			out[k] = xf[k]
		default:
			conflicts = append(conflicts, Conflict{Field: k, Base: decodeAny(of[k]), Override: decodeAny(xf[k]), Template: decodeAny(nf[k])})
			if !preferTemplate {
				out[k] = xf[k]
			}
		}
	}
	raw, err := json.Marshal(out)
	return raw, conflicts, err
}

func decodeAny(raw json.RawMessage) any {
	var v any
	_ = json.Unmarshal(raw, &v)
	return v
}

func stepKeys(steps []templates.Step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		b, _ := json.Marshal(s)
		out[i] = string(b)
	}
	return out
}

// mergeSteps is een driewegsamenvoeging (diff3) van stappenlijsten: base is de vastgepinde
// versie, own de lijst van de cliënt, theirs de nieuwe sjabloonversie.
func mergeSteps(base, own, theirs []templates.Step, preferTemplate bool) ([]templates.Step, []Conflict) {
	O, A, B := stepKeys(base), stepKeys(own), stepKeys(theirs)
	byKey := map[string]templates.Step{}
	for i, k := range O {
		byKey[k] = base[i]
	}
	for i, k := range A {
		byKey[k] = own[i]
	}
	for i, k := range B {
		byKey[k] = theirs[i]
	}
	merged := []string{}
	conflicts := []Conflict{}
	for _, c := range diff3(O, A, B) {
		if c.stable {
			merged = append(merged, c.o...)
			continue
		}
		switch {
		case equalStrings(c.a, c.o):
			merged = append(merged, c.b...)
		case equalStrings(c.b, c.o), equalStrings(c.a, c.b):
			merged = append(merged, c.a...)
		case len(c.o) == len(c.a) && len(c.o) == len(c.b):
			// Zelfde aantal stappen: per stap samenvoegen, zodat aangrenzende wijzigingen in
			// verschillende stappen geen conflict geven.
			for i := range c.o {
				switch {
				case c.a[i] == c.o[i]:
					merged = append(merged, c.b[i])
				case c.b[i] == c.o[i], c.a[i] == c.b[i]:
					merged = append(merged, c.a[i])
				default:
					conflicts = append(conflicts, stepConflict(c.oStart+i, c.o[i:i+1], c.a[i:i+1], c.b[i:i+1], byKey))
					if preferTemplate {
						merged = append(merged, c.b[i])
					} else {
						merged = append(merged, c.a[i])
					}
				}
			}
		default:
			if out, ok := refine(c); ok {
				merged = append(merged, out...)
				continue
			}
			conflicts = append(conflicts, stepConflict(c.oStart, c.o, c.a, c.b, byKey))
			if preferTemplate {
				merged = append(merged, c.b...)
			} else {
				merged = append(merged, c.a...)
			}
		}
	}
	out := make([]templates.Step, len(merged))
	for i, k := range merged {
		out[i] = byKey[k]
	}
	return out, conflicts
}

// refine probeert een onstabiel blok toch samen te voegen als één kant de stappen alleen ter
// plekke heeft veranderd (zelfde aantal als de basis) en de andere kant stappen heeft toegevoegd
// of weggehaald. Voorbeeld: de cliënt voegt na de laatste stap een stap toe en het sjabloon
// verandert de tekst van die laatste stap; dan komen beide wijzigingen in het resultaat.
// Raakt de ene kant een stap die de andere kant heeft weggehaald of vervangen, dan lukt het niet.
func refine(c chunk) ([]string, bool) {
	switch {
	case len(c.b) == len(c.o):
		return applyInPlace(c.o, c.a, c.b)
	case len(c.a) == len(c.o):
		return applyInPlace(c.o, c.b, c.a)
	}
	return nil, false
}

// applyInPlace loopt door changed (stappen toegevoegd of weggehaald t.o.v. base) en vervangt
// elke ongewijzigde basisstap door de versie uit inPlace (zelfde posities als base).
func applyInPlace(base, changed, inPlace []string) ([]string, bool) {
	m := lcsMatch(base, changed)
	kept := make([]bool, len(base))
	pos := map[int]int{} // index in changed -> index in base
	for i, j := range m {
		if j >= 0 {
			kept[i] = true
			pos[j] = i
		}
	}
	for i := range base {
		if !kept[i] && inPlace[i] != base[i] {
			return nil, false // weggehaald of vervangen door de ene kant, veranderd door de andere
		}
	}
	out := make([]string, 0, len(changed))
	for j, s := range changed {
		if i, ok := pos[j]; ok {
			out = append(out, inPlace[i])
		} else {
			out = append(out, s)
		}
	}
	return out, true
}

func stepConflict(start int, o, a, b []string, byKey map[string]templates.Step) Conflict {
	conv := func(keys []string) []templates.Step {
		out := make([]templates.Step, len(keys))
		for i, k := range keys {
			out[i] = byKey[k]
		}
		return out
	}
	return Conflict{Field: "stappen", Step: start + 1, Base: conv(o), Override: conv(a), Template: conv(b)}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

type chunk struct {
	stable  bool
	oStart  int
	o, a, b []string
}

// diff3 deelt drie reeksen op in stabiele en onstabiele blokken (Khanna, Kuber en Pierce,
// "A Formal Investigation of Diff3"), met LCS-koppelingen van base naar a en van base naar b.
func diff3(o, a, b []string) []chunk {
	ma, mb := lcsMatch(o, a), lcsMatch(o, b)
	var out []chunk
	lo, la, lb := 0, 0, 0
	for {
		i := 0
		for lo+i < len(o) && ma[lo+i] == la+i && mb[lo+i] == lb+i {
			i++
		}
		if i > 0 {
			out = append(out, chunk{stable: true, oStart: lo, o: o[lo : lo+i]})
			lo, la, lb = lo+i, la+i, lb+i
			continue
		}
		if lo == len(o) && la == len(a) && lb == len(b) {
			return out
		}
		n := lo
		for n < len(o) && (ma[n] < 0 || mb[n] < 0) {
			n++
		}
		if n == len(o) {
			out = append(out, chunk{oStart: lo, o: o[lo:], a: a[la:], b: b[lb:]})
			return out
		}
		out = append(out, chunk{oStart: lo, o: o[lo:n], a: a[la:ma[n]], b: b[lb:mb[n]]})
		lo, la, lb = n, ma[n], mb[n]
	}
}

// lcsMatch geeft voor elk element van x de index in y waarmee het in een langste gemeenschappelijke
// deelreeks is gekoppeld, of -1.
func lcsMatch(x, y []string) []int {
	n, m := len(x), len(y)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if x[i] == y[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	match := make([]int, n)
	for i := range match {
		match[i] = -1
	}
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case x[i] == y[j]:
			match[i] = j
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	return match
}
