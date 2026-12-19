package templates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Grenzen, gelijk aan slingbag/config.py en openapi.yaml (ActivityContent).
const (
	NameMax  = 80
	TextMax  = 500
	KortMax  = 200
	StepsMax = 40
)

// Spoken is tekst die de slingbag uitspreekt (config.json: {tekst, opname}). Opnames zijn in de
// cloud niet mogelijk; opname is altijd null.
type Spoken struct {
	Tekst  string  `json:"tekst"`
	Opname *string `json:"opname"`
}

// Step is één stap van een activiteit, met een optionele korte versie.
type Step struct {
	Tekst  string  `json:"tekst"`
	Opname *string `json:"opname"`
	Kort   *string `json:"kort,omitempty"`
}

// ContentEn is de optionele Engelse versie; lege velden vallen terug op het Nederlands.
type ContentEn struct {
	Naam        string   `json:"naam,omitempty"`
	Uitnodiging *Spoken  `json:"uitnodiging,omitempty"`
	Stappen     []Spoken `json:"stappen,omitempty"`
	Afsluiting  *Spoken  `json:"afsluiting,omitempty"`
}

// Content is één activiteit zoals in config.json, zonder id (openapi: ActivityContent).
type Content struct {
	Naam        string     `json:"naam"`
	Uitnodiging Spoken     `json:"uitnodiging"`
	Stappen     []Step     `json:"stappen"`
	Afsluiting  *Spoken    `json:"afsluiting,omitempty"`
	En          *ContentEn `json:"en,omitempty"`
}

// ParseContent leest inhoud streng (onbekende velden zijn een fout).
func ParseContent(raw []byte) (Content, error) {
	var c Content
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("inhoud is ongeldig: %w", err)
	}
	return c, nil
}

// Normalize haalt overbodige spaties weg en zet lege korte versies op nil.
func (c *Content) Normalize() {
	c.Naam = strings.TrimSpace(c.Naam)
	c.Uitnodiging.Tekst = strings.TrimSpace(c.Uitnodiging.Tekst)
	for i := range c.Stappen {
		c.Stappen[i].Tekst = strings.TrimSpace(c.Stappen[i].Tekst)
		if k := c.Stappen[i].Kort; k != nil {
			t := strings.TrimSpace(*k)
			if t == "" {
				c.Stappen[i].Kort = nil
			} else {
				c.Stappen[i].Kort = &t
			}
		}
	}
	if c.Afsluiting != nil {
		c.Afsluiting.Tekst = strings.TrimSpace(c.Afsluiting.Tekst)
	}
	if c.En != nil {
		c.En.Naam = strings.TrimSpace(c.En.Naam)
		if c.En.Uitnodiging != nil {
			c.En.Uitnodiging.Tekst = strings.TrimSpace(c.En.Uitnodiging.Tekst)
		}
		for i := range c.En.Stappen {
			c.En.Stappen[i].Tekst = strings.TrimSpace(c.En.Stappen[i].Tekst)
		}
		if c.En.Afsluiting != nil {
			c.En.Afsluiting.Tekst = strings.TrimSpace(c.En.Afsluiting.Tekst)
		}
	}
}

// Validate controleert de inhoud met dezelfde regels als slingbag/config.py, plus de grenzen uit
// het contract. De sleutels van het resultaat beginnen met prefix (bijv. "content").
func (c Content) Validate(prefix string) map[string]string {
	f := map[string]string{}
	add := func(field, msg string) {
		if _, ok := f[field]; !ok {
			f[field] = msg
		}
	}
	p := func(s string) string { return prefix + "." + s }
	if c.Naam == "" || utf8.RuneCountInString(c.Naam) > NameMax {
		add(p("naam"), fmt.Sprintf("Geef de activiteit een naam van 1 tot %d tekens.", NameMax))
	}
	checkSpoken(c.Uitnodiging.Tekst, c.Uitnodiging.Opname, true, p("uitnodiging"), add)
	switch {
	case len(c.Stappen) == 0:
		add(p("stappen"), "Voeg minstens één stap toe.")
	case len(c.Stappen) > StepsMax:
		add(p("stappen"), fmt.Sprintf("Gebruik hooguit %d stappen.", StepsMax))
	}
	for i, s := range c.Stappen {
		where := p(fmt.Sprintf("stappen[%d]", i))
		checkSpoken(s.Tekst, s.Opname, true, where, add)
		if s.Kort != nil && utf8.RuneCountInString(*s.Kort) > KortMax {
			add(where+".kort", fmt.Sprintf("De korte versie mag hooguit %d tekens hebben.", KortMax))
		}
	}
	if c.Afsluiting != nil {
		checkSpoken(c.Afsluiting.Tekst, c.Afsluiting.Opname, false, p("afsluiting"), add)
	}
	if c.En != nil {
		if utf8.RuneCountInString(c.En.Naam) > NameMax {
			add(p("en.naam"), fmt.Sprintf("De Engelse naam mag hooguit %d tekens hebben.", NameMax))
		}
		if c.En.Uitnodiging != nil {
			checkSpoken(c.En.Uitnodiging.Tekst, c.En.Uitnodiging.Opname, false, p("en.uitnodiging"), add)
		}
		if len(c.En.Stappen) > StepsMax {
			add(p("en.stappen"), fmt.Sprintf("Gebruik hooguit %d Engelse stappen.", StepsMax))
		}
		for i, s := range c.En.Stappen {
			checkSpoken(s.Tekst, s.Opname, false, p(fmt.Sprintf("en.stappen[%d]", i)), add)
		}
		if c.En.Afsluiting != nil {
			checkSpoken(c.En.Afsluiting.Tekst, c.En.Afsluiting.Opname, false, p("en.afsluiting"), add)
		}
	}
	return f
}

func checkSpoken(tekst string, opname *string, required bool, where string, add func(string, string)) {
	if opname != nil {
		add(where+".opname", "Opnames kunnen (nog) niet vanuit de cloud worden ingesteld.")
	}
	if required && tekst == "" {
		add(where+".tekst", "Vul een tekst in.")
	}
	if utf8.RuneCountInString(tekst) > TextMax {
		add(where+".tekst", fmt.Sprintf("Gebruik hooguit %d tekens.", TextMax))
	}
}

// JSON geeft de genormaliseerde inhoud als JSON (vaste veldvolgorde, opname altijd null).
func (c Content) JSON() []byte {
	b, err := json.Marshal(c)
	if err != nil {
		panic(err) // kan niet: alleen strings, pointers en slices
	}
	return b
}
