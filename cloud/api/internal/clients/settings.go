package clients

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"unicode/utf8"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/org/req"
)

// Instellingen per cliënt die als jsonb worden bewaard. De vormen en grenzen volgen config.json
// op de Pi (slingbag/config.py) en openapi.yaml (Timing, HelpProfile, Caretaker, HelpSettings).

var timePattern = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// Timing is config.json "tijden".
type Timing struct {
	UitstelMin   *int `json:"uitstel_min"`
	PauzeMaxMin  *int `json:"pauze_max_min"`
	SessieMaxMin *int `json:"sessie_max_min"`
}

func (t Timing) validate(f req.Fields) {
	check := func(name string, v *int, lo, hi int) {
		if v == nil || *v < lo || *v > hi {
			f.Add("timing."+name, fmt.Sprintf("Kies een waarde van %d tot en met %d minuten.", lo, hi))
		}
	}
	check("uitstel_min", t.UitstelMin, 1, 240)
	check("pauze_max_min", t.PauzeMaxMin, 1, 240)
	check("sessie_max_min", t.SessieMaxMin, 5, 480)
}

// HelpProfile is hulpknop.gebruiker zonder naam.
type HelpProfile struct {
	Aanspreekvorm *string `json:"aanspreekvorm,omitempty"`
	Over          *string `json:"over,omitempty"`
	Noodplan      *string `json:"noodplan,omitempty"`
}

func (h HelpProfile) validate(f req.Fields) {
	if h.Aanspreekvorm != nil && *h.Aanspreekvorm != "je" && *h.Aanspreekvorm != "u" {
		f.Add("help_profile.aanspreekvorm", "Kies 'je' of 'u'.")
	}
	if h.Over != nil && utf8.RuneCountInString(*h.Over) > 3000 {
		f.Add("help_profile.over", "Gebruik hooguit 3000 tekens.")
	}
	if h.Noodplan != nil && utf8.RuneCountInString(*h.Noodplan) > 500 {
		f.Add("help_profile.noodplan", "Gebruik hooguit 500 tekens.")
	}
}

// CaretakerWindow is een tijdvak waarin de begeleider bereikbaar is.
type CaretakerWindow struct {
	Van   string `json:"van"`
	Tot   string `json:"tot"`
	Dagen []int  `json:"dagen"`
}

// Caretaker is hulpknop.begeleider (zonder pushmelding; die blijft op de Pi).
type Caretaker struct {
	Naam       *string           `json:"naam,omitempty"`
	Relatie    *string           `json:"relatie,omitempty"`
	Bereikbaar *bool             `json:"bereikbaar,omitempty"`
	Tijden     []CaretakerWindow `json:"tijden,omitempty"`
}

func (c *Caretaker) validate(f req.Fields) {
	if c.Naam != nil && utf8.RuneCountInString(*c.Naam) > 60 {
		f.Add("caretaker.naam", "Gebruik hooguit 60 tekens.")
	}
	if c.Relatie != nil && utf8.RuneCountInString(*c.Relatie) > 60 {
		f.Add("caretaker.relatie", "Gebruik hooguit 60 tekens.")
	}
	for i := range c.Tijden {
		w := &c.Tijden[i]
		where := fmt.Sprintf("caretaker.tijden[%d]", i)
		if !timePattern.MatchString(w.Van) || !timePattern.MatchString(w.Tot) {
			f.Add(where, "Begin en einde moeten de vorm UU:MM hebben.")
		} else if w.Van == w.Tot {
			f.Add(where, "Begin en einde zijn gelijk.")
		}
		days, ok := normalizeDays(w.Dagen)
		if !ok {
			f.Add(where+".dagen", "Kies minstens één dag (1 = maandag … 7 = zondag).")
		}
		w.Dagen = days
	}
}

// HelpSettings zijn de hulpknopinstellingen per cliënt.
type HelpSettings struct {
	Actief             *bool    `json:"actief,omitempty"`
	GeheugenBijwerken  *bool    `json:"geheugen_bijwerken,omitempty"`
	GesprekkenBewaren  *bool    `json:"gesprekken_bewaren,omitempty"`
	BewaartermijnDagen *int     `json:"bewaartermijn_dagen,omitempty"`
	SpreekpauzeS       *float64 `json:"spreekpauze_s,omitempty"`
	StilteS            *float64 `json:"stilte_s,omitempty"`
	GesprekMaxMin      *float64 `json:"gesprek_max_min,omitempty"`
}

func (h HelpSettings) validate(f req.Fields) {
	num := func(name string, v *float64, lo, hi float64) {
		if v != nil && (*v < lo || *v > hi) {
			f.Add("help_settings."+name, fmt.Sprintf("Kies een waarde van %g tot en met %g.", lo, hi))
		}
	}
	if h.BewaartermijnDagen != nil && (*h.BewaartermijnDagen < 1 || *h.BewaartermijnDagen > 90) {
		f.Add("help_settings.bewaartermijn_dagen", "Kies 1 tot en met 90 dagen.")
	}
	num("spreekpauze_s", h.SpreekpauzeS, 0.6, 5)
	num("stilte_s", h.StilteS, 4, 60)
	num("gesprek_max_min", h.GesprekMaxMin, 2, 60)
}

// normalizeDays sorteert weekdagen en controleert ze (1..7, minstens één, geen dubbele).
func normalizeDays(days []int) ([]int, bool) {
	if len(days) == 0 || len(days) > 7 {
		return days, false
	}
	out := slices.Clone(days)
	slices.Sort(out)
	for i, d := range out {
		if d < 1 || d > 7 || (i > 0 && out[i-1] == d) {
			return days, false
		}
	}
	return out, true
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
