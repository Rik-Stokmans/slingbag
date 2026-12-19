package sync

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Deze controles volgen slingbag/config.py (validate) voor de sleutels die in de payload zitten,
// met dezelfde Nederlandse meldingen. Zo ondertekent de cloud nooit iets wat de Pi weigert.

var (
	timePattern = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,39}$`)
)

const kortMax = 200

var timeLimits = []struct {
	key       string
	low, high int64
}{{"uitstel_min", 1, 240}, {"pauze_max_min", 1, 240}, {"sessie_max_min", 5, 480}}

// ValidatePayload geeft de fouten die de Pi bij deze payload zou melden; leeg is geldig.
func ValidatePayload(p Payload) []string {
	raw, err := json.Marshal(p)
	if err != nil {
		return []string{"De payload kan niet worden gemaakt."}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cfg map[string]any
	if err := dec.Decode(&cfg); err != nil {
		return []string{"De payload kan niet worden gemaakt."}
	}
	return validateConfig(cfg)
}

// isInt meldt of v een geheel JSON-getal is (zoals isinstance(v, int) in Python).
func isInt(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok || strings.ContainsAny(string(n), ".eE") {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}

// isNumber meldt of v een JSON-getal is (geheel of met breuk).
func isNumber(v any) (float64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := n.Float64()
	return f, err == nil
}

func isBool(v any) bool { _, ok := v.(bool); return ok }

func str(v any) (string, bool) { s, ok := v.(string); return s, ok }

func chars(s string) int { return utf8.RuneCountInString(s) }

func validDays(v any) bool {
	list, ok := v.([]any)
	if !ok || len(list) == 0 {
		return false
	}
	for _, d := range list {
		n, ok := isInt(d)
		if !ok || n < 1 || n > 7 {
			return false
		}
	}
	return true
}

func checkItem(item any, where string, errs *[]string, required bool) {
	m, ok := item.(map[string]any)
	if !ok {
		*errs = append(*errs, where+": ontbreekt.")
		return
	}
	tekst, ok := str(m["tekst"])
	opname := m["opname"]
	hasOpname := opname != nil && opname != "" && opname != false
	if !ok || (required && strings.TrimSpace(tekst) == "" && !hasOpname) {
		*errs = append(*errs, where+": vul een tekst in of voeg een opname toe.")
	}
	if opname != nil {
		if s, ok := str(opname); !ok || !idPattern.MatchString(s) {
			*errs = append(*errs, where+": ongeldige verwijzing naar opname.")
		}
	}
}

func checkShort(step any, where string, errs *[]string) {
	m, ok := step.(map[string]any)
	if !ok || m["kort"] == nil {
		return
	}
	if s, ok := str(m["kort"]); !ok || chars(s) > kortMax {
		*errs = append(*errs, fmt.Sprintf("%s: korte versie moet tekst zijn van hooguit %d tekens.", where, kortMax))
	}
}

func checkEnglish(en any, name string, errs *[]string) {
	if en == nil {
		return
	}
	m, ok := en.(map[string]any)
	if !ok {
		*errs = append(*errs, name+": Engelse versie is ongeldig.")
		return
	}
	if n, present := m["naam"]; present {
		if _, ok := str(n); !ok {
			*errs = append(*errs, name+": Engelse naam moet tekst zijn.")
		}
	}
	for _, k := range []string{"uitnodiging", "afsluiting"} {
		if v := m[k]; v != nil {
			checkItem(v, fmt.Sprintf("%s, Engelse %s", name, k), errs, false)
		}
	}
	steps, present := m["stappen"]
	if !present {
		return
	}
	list, ok := steps.([]any)
	if !ok {
		*errs = append(*errs, name+": Engelse stappen moeten een lijst zijn.")
		return
	}
	for i, s := range list {
		checkItem(s, fmt.Sprintf("%s, Engelse stap %d", name, i+1), errs, false)
	}
}

func validateProfiles(cfg map[string]any, errs *[]string) {
	list, ok := cfg["profielen"].([]any)
	if !ok || len(list) == 0 {
		*errs = append(*errs, "Voeg minstens één gebruikersprofiel toe.")
		return
	}
	ids := map[string]bool{}
	for i, item := range list {
		prof, ok := item.(map[string]any)
		if !ok {
			*errs = append(*errs, fmt.Sprintf("Profiel %d is ongeldig.", i+1))
			continue
		}
		name, _ := str(prof["naam"])
		where := fmt.Sprintf("Profiel %d", i+1)
		if strings.TrimSpace(name) != "" {
			where = fmt.Sprintf("Profiel '%s'", name)
		}
		if strings.TrimSpace(name) == "" || chars(name) > 40 {
			*errs = append(*errs, where+": geef een naam van hooguit 40 tekens.")
		}
		id, ok := str(prof["id"])
		switch {
		case !ok || !idPattern.MatchString(id):
			*errs = append(*errs, where+": ongeldige id.")
		case ids[id]:
			*errs = append(*errs, fmt.Sprintf("%s: id '%s' komt dubbel voor.", where, id))
		}
		ids[id] = true
		if f, ok := isNumber(prof["spreeksnelheid"]); !ok || f < 0.7 || f > 1.3 {
			*errs = append(*errs, where+": spreeksnelheid moet tussen 0.7 en 1.3 liggen.")
		}
		if n, ok := isInt(prof["antwoord_wachttijd_s"]); !ok || n < 10 || n > 600 {
			*errs = append(*errs, where+": wachten op antwoord moet tussen 10 en 600 seconden liggen.")
		}
		for _, k := range []string{"knopuitleg", "korte_stappen"} {
			if !isBool(prof[k]) {
				*errs = append(*errs, fmt.Sprintf("%s: '%s' moet aan of uit zijn.", where, k))
			}
		}
		if v, present := prof["spreekpauze_s"]; present && v != nil {
			if f, ok := isNumber(v); !ok || f < 0.6 || f > 5 {
				*errs = append(*errs, where+": spreekpauze moet leeg zijn of tussen 0.6 en 5 seconden liggen.")
			}
		}
	}
	if id, _ := str(cfg["profiel"]); !ids[id] {
		*errs = append(*errs, "Kies een bestaand gebruikersprofiel.")
	}
}

func validateConfig(cfg map[string]any) []string {
	errs := []string{}
	if n, ok := isInt(cfg["volume"]); !ok || n < 0 || n > 100 {
		errs = append(errs, "Volume moet een geheel getal van 0 tot en met 100 zijn.")
	}
	if t, _ := str(cfg["taal"]); t != "nl" && t != "en" {
		errs = append(errs, "Kies Nederlands of Engels als taal.")
	}
	if l, _ := str(cfg["lampje"]); l != "normaal" && l != "discreet" && l != "uit" {
		errs = append(errs, "Statuslampje: kies normaal, discreet of uit.")
	}
	validateProfiles(cfg, &errs)
	if tijden, ok := cfg["tijden"].(map[string]any); !ok {
		errs = append(errs, "Tijden ontbreken.")
	} else {
		for _, l := range timeLimits {
			if n, ok := isInt(tijden[l.key]); !ok || n < l.low || n > l.high {
				errs = append(errs, fmt.Sprintf("Tijd '%s' moet tussen %d en %d liggen.", l.key, l.low, l.high))
			}
		}
	}

	ids := map[string]bool{}
	acts, ok := cfg["activiteiten"].([]any)
	if !ok || len(acts) == 0 {
		errs = append(errs, "Voeg minstens één activiteit toe.")
	}
	for i, item := range acts {
		act, ok := item.(map[string]any)
		if !ok {
			errs = append(errs, fmt.Sprintf("Activiteit %d is ongeldig.", i+1))
			continue
		}
		name, _ := str(act["naam"])
		if name == "" {
			name = fmt.Sprintf("activiteit %d", i+1)
		}
		id, ok := str(act["id"])
		switch {
		case !ok || !idPattern.MatchString(id):
			errs = append(errs, name+": ongeldige id (kleine letters, cijfers, - of _).")
		case ids[id]:
			errs = append(errs, fmt.Sprintf("%s: id '%s' komt dubbel voor.", name, id))
		}
		ids[id] = true
		if n, ok := str(act["naam"]); !ok || strings.TrimSpace(n) == "" {
			errs = append(errs, fmt.Sprintf("Activiteit %d: naam ontbreekt.", i+1))
		}
		checkItem(act["uitnodiging"], name+", uitnodiging", &errs, true)
		steps, ok := act["stappen"].([]any)
		if !ok || len(steps) == 0 {
			errs = append(errs, name+": voeg minstens één stap toe.")
		} else {
			for n, s := range steps {
				where := fmt.Sprintf("%s, stap %d", name, n+1)
				checkItem(s, where, &errs, true)
				checkShort(s, where, &errs)
			}
		}
		if v := act["afsluiting"]; v != nil {
			checkItem(v, name+", afsluiting", &errs, false)
		}
		checkEnglish(act["en"], name, &errs)
	}

	plan, ok := cfg["planning"].([]any)
	if !ok {
		errs = append(errs, "Planning moet een lijst zijn.")
	}
	for i, item := range plan {
		where := fmt.Sprintf("Planningsmoment %d", i+1)
		entry, ok := item.(map[string]any)
		if !ok {
			errs = append(errs, where+" is ongeldig.")
			continue
		}
		if a, _ := str(entry["activiteit"]); !ids[a] {
			errs = append(errs, where+": kies een bestaande activiteit.")
		}
		if t, ok := str(entry["tijd"]); !ok || !timePattern.MatchString(t) {
			errs = append(errs, where+": tijd moet de vorm UU:MM hebben.")
		}
		if !validDays(entry["dagen"]) {
			errs = append(errs, where+": kies minstens één dag.")
		}
		if !isBool(entry["actief"]) {
			errs = append(errs, where+": 'actief' moet aan of uit zijn.")
		}
	}
	validateHelp(cfg["hulpknop"], &errs)
	return errs
}

// validateHelp controleert alleen wat in de payload zit: de rest (modellen, stem) blijft op de Pi.
func validateHelp(v any, errs *[]string) {
	h, ok := v.(map[string]any)
	if !ok {
		*errs = append(*errs, "Instellingen van de hulpknop ontbreken.")
		return
	}
	for _, k := range []string{"actief", "geheugen_bijwerken", "gesprekken_bewaren"} {
		if x, present := h[k]; present && !isBool(x) {
			*errs = append(*errs, fmt.Sprintf("Hulpknop: '%s' moet aan of uit zijn.", k))
		}
	}
	numbers := []struct {
		key       string
		low, high float64
	}{{"spreekpauze_s", 0.6, 5}, {"stilte_s", 4, 60}, {"gesprek_max_min", 2, 60}, {"bewaartermijn_dagen", 1, 90}}
	for _, n := range numbers {
		x, present := h[n.key]
		if !present {
			continue
		}
		if f, ok := isNumber(x); !ok || f < n.low || f > n.high {
			*errs = append(*errs, fmt.Sprintf("Hulpknop: '%s' moet tussen %s en %s liggen.", n.key, pyNum(n.low), pyNum(n.high)))
		}
	}
	user, ok := h["gebruiker"].(map[string]any)
	if !ok {
		*errs = append(*errs, "Hulpknop: gegevens van de gebruiker ontbreken.")
	} else {
		for _, l := range []struct {
			key   string
			limit int
		}{{"naam", 60}, {"over", 3000}, {"noodplan", 500}} {
			if s, ok := str(user[l.key]); !ok || chars(s) > l.limit {
				*errs = append(*errs, fmt.Sprintf("Hulpknop: '%s' moet tekst zijn van hooguit %d tekens.", l.key, l.limit))
			}
		}
		if a, _ := str(user["aanspreekvorm"]); a != "je" && a != "u" {
			*errs = append(*errs, "Hulpknop: aanspreekvorm moet 'je' of 'u' zijn.")
		}
	}
	ct, ok := h["begeleider"].(map[string]any)
	if !ok {
		*errs = append(*errs, "Hulpknop: gegevens van de begeleider ontbreken.")
		return
	}
	for _, k := range []string{"naam", "relatie"} {
		if s, ok := str(ct[k]); !ok || chars(s) > 60 {
			*errs = append(*errs, fmt.Sprintf("Begeleider: '%s' moet tekst zijn van hooguit 60 tekens.", k))
		}
	}
	if !isBool(ct["bereikbaar"]) {
		*errs = append(*errs, "Begeleider: 'bereikbaar' moet aan of uit zijn.")
	}
	windows, ok := ct["tijden"].([]any)
	if !ok {
		*errs = append(*errs, "Begeleider: bereikbare tijden moeten een lijst zijn.")
	}
	for i, item := range windows {
		where := fmt.Sprintf("Begeleider, tijdvak %d", i+1)
		w, ok := item.(map[string]any)
		if !ok {
			*errs = append(*errs, where+" is ongeldig.")
			continue
		}
		for _, k := range []string{"van", "tot"} {
			if s, ok := str(w[k]); !ok || !timePattern.MatchString(s) {
				*errs = append(*errs, fmt.Sprintf("%s: '%s' moet de vorm UU:MM hebben.", where, k))
			}
		}
		van, ok1 := str(w["van"])
		tot, ok2 := str(w["tot"])
		if (ok1 && ok2 && van == tot) || (w["van"] == nil && w["tot"] == nil) {
			*errs = append(*errs, where+": begin en einde zijn gelijk.")
		}
		if !validDays(w["dagen"]) {
			*errs = append(*errs, where+": kies minstens één dag.")
		}
	}
}

// pyNum schrijft een grens zoals Python dat in de foutmelding doet (4 of 0.6).
func pyNum(f float64) string {
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%g", f)
}
