package sync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/signing"
)

// Payload is het deel van config.json dat de cloud naar de Pi stuurt (docs/protocol.md, 5.3).
// Ingebedde objecten uit jsonb blijven generiek (json.Number voor getallen), zodat waarden als
// 1.6 ongewijzigd en canoniek meegaan.
type Payload struct {
	Taal         string           `json:"taal"`
	Volume       int              `json:"volume"`
	Lampje       string           `json:"lampje"`
	Tijden       map[string]any   `json:"tijden"`
	Profiel      string           `json:"profiel"`
	Profielen    []PayloadProfile `json:"profielen"`
	Activiteiten []map[string]any `json:"activiteiten"`
	Planning     []PayloadPlan    `json:"planning"`
	Hulpknop     map[string]any   `json:"hulpknop"`
}

// PayloadProfile is één gebruikersprofiel (config.json profielen[]).
type PayloadProfile struct {
	ID                 string  `json:"id"`
	Naam               string  `json:"naam"`
	Spreeksnelheid     float64 `json:"spreeksnelheid"`
	AntwoordWachttijdS int     `json:"antwoord_wachttijd_s"`
	Knopuitleg         bool    `json:"knopuitleg"`
	KorteStappen       bool    `json:"korte_stappen"`
	// SpreekpauzeS is de stilte (s) waarna de hulpknop de beurt als klaar ziet. Leeg in de cloud
	// = niet meesturen: de Pi houdt dan zijn eigen waarde voor dit profiel (docs/protocol.md 5.3).
	SpreekpauzeS *float64 `json:"spreekpauze_s,omitempty"`
}

// PayloadPlan is één planningsmoment (config.json planning[]).
type PayloadPlan struct {
	ID         string `json:"id"`
	Activiteit string `json:"activiteit"`
	Tijd       string `json:"tijd"`
	Dagen      []int  `json:"dagen"`
	Actief     bool   `json:"actief"`
}

// DefaultNoodplan is het noodplan van de Pi (slingbag/config.py) als de cliënt er geen heeft.
const DefaultNoodplan = "Bel 112 bij direct gevaar, zoals een val waarbij je niet kunt opstaan, pijn op de borst of brand."

// defaultProfile is het standaardprofiel van de Pi, voor een cliënt zonder profielen.
var defaultProfile = PayloadProfile{ID: "standaard", Naam: "Standaard", Spreeksnelheid: 1.0, AntwoordWachttijdS: 60,
	Knopuitleg: true, KorteStappen: false}

// helpSettingKeys gaan alleen mee als ze bij de cliënt zijn ingevuld.
var helpSettingKeys = []string{"actief", "geheugen_bijwerken", "gesprekken_bewaren", "bewaartermijn_dagen",
	"spreekpauze_s", "stilte_s", "gesprek_max_min"}

// ErrClientNotFound: de cliënt bestaat niet in deze organisatie.
var ErrClientNotFound = errors.New("sync: cliënt niet gevonden")

func decodeObject(raw []byte) (map[string]any, error) {
	out := map[string]any{}
	if len(raw) == 0 {
		return out, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

// BuildPayload maakt de payload voor een cliënt uit de huidige gegevens, binnen tx (scope van
// de organisatie). Het tweede resultaat zijn de fouten die de Pi bij config.validate() zou geven;
// een payload met fouten wordt nooit ondertekend.
func BuildPayload(ctx context.Context, tx pgx.Tx, clientID string) (Payload, []string, error) {
	var p Payload
	var (
		displayName                                  string
		activeProfile                                *string
		timing, helpProfile, caretaker, helpSettings []byte
		transcripts                                  bool
	)
	err := tx.QueryRow(ctx, `SELECT display_name, language, volume, led_mode, timing, help_profile, caretaker,
		help_settings, active_profile_id::text, transcripten_delen FROM clients WHERE id = $1`, clientID).
		Scan(&displayName, &p.Taal, &p.Volume, &p.Lampje, &timing, &helpProfile, &caretaker, &helpSettings, &activeProfile, &transcripts)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil, ErrClientNotFound
	}
	if err != nil {
		return p, nil, err
	}

	t, err := decodeObject(timing)
	if err != nil {
		return p, nil, fmt.Errorf("timing: %w", err)
	}
	p.Tijden = map[string]any{}
	for _, k := range []string{"uitstel_min", "pauze_max_min", "sessie_max_min"} {
		if v, ok := t[k]; ok {
			p.Tijden[k] = v
		}
	}

	// Profielen
	rows, err := tx.Query(ctx, `SELECT id::text, key, name, speech_rate::float8, answer_wait_s, button_explanation, short_steps,
		speech_pause_s::float8 FROM profiles WHERE client_id = $1 ORDER BY created_at, key`, clientID)
	if err != nil {
		return p, nil, err
	}
	activeKey := ""
	p.Profielen = []PayloadProfile{}
	for rows.Next() {
		var id string
		var pr PayloadProfile
		if err := rows.Scan(&id, &pr.ID, &pr.Naam, &pr.Spreeksnelheid, &pr.AntwoordWachttijdS, &pr.Knopuitleg, &pr.KorteStappen, &pr.SpreekpauzeS); err != nil {
			rows.Close()
			return p, nil, err
		}
		if activeProfile != nil && *activeProfile == id {
			activeKey = pr.ID
		}
		p.Profielen = append(p.Profielen, pr)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, nil, err
	}
	if len(p.Profielen) == 0 {
		p.Profielen = []PayloadProfile{defaultProfile}
	}
	if activeKey == "" {
		activeKey = p.Profielen[0].ID
	}
	p.Profiel = activeKey

	// Activiteiten: alleen ingeschakelde, met de vastgepinde sjabloonversie en de aanpassingen.
	rows, err = tx.Query(ctx, `SELECT ca.key, tv.content, ca.overrides FROM client_activities ca
		JOIN template_versions tv ON tv.id = ca.template_version_id
		WHERE ca.client_id = $1 AND ca.enabled ORDER BY ca.created_at, ca.key`, clientID)
	if err != nil {
		return p, nil, err
	}
	p.Activiteiten = []map[string]any{}
	for rows.Next() {
		var key string
		var content, overrides []byte
		if err := rows.Scan(&key, &content, &overrides); err != nil {
			rows.Close()
			return p, nil, err
		}
		c, err1 := decodeObject(content)
		o, err2 := decodeObject(overrides)
		if err := errors.Join(err1, err2); err != nil {
			rows.Close()
			return p, nil, fmt.Errorf("activiteit %s: %w", key, err)
		}
		p.Activiteiten = append(p.Activiteiten, ResolveActivity(key, c, o))
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, nil, err
	}

	// Planning: alleen momenten van ingeschakelde activiteiten.
	rows, err = tx.Query(ctx, `SELECT s.key, ca.key, s.time_of_day, s.days, s.active FROM schedules s
		JOIN client_activities ca ON ca.id = s.client_activity_id
		WHERE s.client_id = $1 AND ca.enabled ORDER BY s.time_of_day, s.key`, clientID)
	if err != nil {
		return p, nil, err
	}
	p.Planning = []PayloadPlan{}
	for rows.Next() {
		var pl PayloadPlan
		var days []int16
		if err := rows.Scan(&pl.ID, &pl.Activiteit, &pl.Tijd, &days, &pl.Actief); err != nil {
			rows.Close()
			return p, nil, err
		}
		pl.Dagen = make([]int, len(days))
		for i, d := range days {
			pl.Dagen[i] = int(d)
		}
		p.Planning = append(p.Planning, pl)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, nil, err
	}

	// Hulpknop
	hp, err1 := decodeObject(helpProfile)
	ct, err2 := decodeObject(caretaker)
	hs, err3 := decodeObject(helpSettings)
	if err := errors.Join(err1, err2, err3); err != nil {
		return p, nil, fmt.Errorf("hulpknop: %w", err)
	}
	p.Hulpknop = buildHelp(displayName, hp, ct, hs)
	// Altijd meesturen, ook als het uit staat: de Pi vervangt alleen meegestuurde subsleutels van
	// hulpknop, dus zonder deze sleutel zou een eerder "aan" blijven staan.
	p.Hulpknop["transcripten_delen"] = transcripts

	return p, ValidatePayload(p), nil
}

// buildHelp stelt hulpknop samen. gebruiker en begeleider vervangen op de Pi het hele
// subobject (behalve pushmelding), dus ontbrekende velden krijgen de standaard van de Pi.
func buildHelp(displayName string, hp, ct, hs map[string]any) map[string]any {
	h := map[string]any{}
	for _, k := range helpSettingKeys {
		if v, ok := hs[k]; ok && v != nil {
			h[k] = v
		}
	}
	or := func(m map[string]any, k string, def any) any {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
		return def
	}
	h["gebruiker"] = map[string]any{
		// De Pi accepteert hooguit 60 tekens; de cloud staat 120 toe voor de weergavenaam.
		"naam":          truncateRunes(strings.TrimSpace(displayName), MaxUserNameChars),
		"aanspreekvorm": or(hp, "aanspreekvorm", "je"),
		"over":          or(hp, "over", ""),
		"noodplan":      or(hp, "noodplan", DefaultNoodplan),
	}
	h["begeleider"] = map[string]any{
		"naam":       or(ct, "naam", ""),
		"relatie":    or(ct, "relatie", ""),
		"bereikbaar": or(ct, "bereikbaar", true),
		"tijden":     or(ct, "tijden", []any{}),
	}
	return h
}

// MaxUserNameChars is de langste naam die de Pi in hulpknop.gebruiker.naam accepteert.
const MaxUserNameChars = 60

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}

// activityFields zijn de velden van een activiteit die een override per veld vervangt.
var activityFields = []string{"naam", "uitnodiging", "stappen", "afsluiting", "en"}

// ResolveActivity maakt één activiteit voor config.json: de sjablooninhoud met per veld de
// overrides eroverheen, id = key, en opname altijd null (opnames bestaan in de cloud niet).
func ResolveActivity(key string, content, overrides map[string]any) map[string]any {
	merged := map[string]any{}
	for _, f := range activityFields {
		if v, ok := content[f]; ok {
			merged[f] = v
		}
		if v, ok := overrides[f]; ok {
			merged[f] = v
		}
	}
	out := map[string]any{"id": key, "naam": merged["naam"], "uitnodiging": spoken(merged["uitnodiging"])}
	if steps, ok := merged["stappen"].([]any); ok {
		list := make([]any, 0, len(steps))
		for _, s := range steps {
			item := spoken(s)
			if m, ok := s.(map[string]any); ok {
				if kort, ok := m["kort"]; ok && kort != nil {
					item.(map[string]any)["kort"] = kort
				}
			}
			list = append(list, item)
		}
		out["stappen"] = list
	} else {
		out["stappen"] = merged["stappen"]
	}
	if v, ok := merged["afsluiting"]; ok {
		if v == nil {
			out["afsluiting"] = nil
		} else {
			out["afsluiting"] = spoken(v)
		}
	}
	if v, ok := merged["en"]; ok && v != nil {
		out["en"] = english(v)
	}
	return out
}

// spoken maakt van een uitgesproken onderdeel {tekst, opname: null}; iets anders blijft zoals
// het is (de validatie meldt het dan).
func spoken(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	return map[string]any{"tekst": m["tekst"], "opname": nil}
}

func english(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	if n, ok := m["naam"]; ok {
		out["naam"] = n
	}
	for _, k := range []string{"uitnodiging", "afsluiting"} {
		if x, ok := m[k]; ok && x != nil {
			out[k] = spoken(x)
		}
	}
	if steps, ok := m["stappen"]; ok {
		if list, ok := steps.([]any); ok {
			norm := make([]any, len(list))
			for i, s := range list {
				norm[i] = spoken(s)
			}
			out["stappen"] = norm
		} else {
			out["stappen"] = steps
		}
	}
	return out
}

// Canonical geeft de canonieke JSON van de payload (zoals hij in het pakket ondertekend wordt).
func (p Payload) Canonical() ([]byte, error) { return signing.Marshal(p) }
