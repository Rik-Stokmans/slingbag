package trends

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Patronen: terugkerende onderwerpen per cliënt, uit gesprekssamenvattingen en hulpvragen.
//
// Alles in dit bestand is vaste code zonder database en zonder AI, zodat het te testen en uit te
// leggen is:
//
//  1. Kernwoorden: de tekst in kleine letters, zonder stopwoorden en algemene werkwoorden
//     ("vroeg", "zoek", "staan"), vervoegingen teruggebracht (lemmas) en meervoud eraf
//     ("borden" → "bord", "sleutels" → "sleutel"). De leesbare vorm blijft bewaard.
//  2. Onderwerp: een tekst hoort bij een groep met dezelfde categorie als meer dan de helft van
//     de kernwoorden van de kortste van de twee overeenkomt (vergeleken met elk lid van de groep).
//  3. Eén keer is één gebeurtenis: een hulpvraag binnen een uur na een gesprekssamenvatting in
//     dezelfde groep komt uit hetzelfde gesprek en telt niet dubbel.
//  4. Patroon: minstens MinCount keer binnen WindowDays dagen (instelbaar per organisatie).
//  5. Trend: de tweede helft van het venster vergeleken met de eerste helft.

// Bronnen van een tekst.
const (
	SourceConversation = "gesprek"
	SourceHelpRequest  = "hulpvraag"
)

// Trends en statussen van een patroon.
const (
	TrendRising  = "stijgend"
	TrendFalling = "dalend"
	TrendSteady  = "gelijk"

	PatternActive    = "actief"
	PatternDecreased = "afgenomen"
)

// PatternConfig zijn de drempels van een organisatie.
type PatternConfig struct {
	MinCount   int `json:"min_count"`
	WindowDays int `json:"window_days"`
}

// DefaultPatternConfig: minstens 3 keer in 14 dagen.
var DefaultPatternConfig = PatternConfig{MinCount: 3, WindowDays: 14}

// Grenzen van de instellingen (gelijk aan de CHECK in migratie 0003).
const (
	MinPatternCount  = 2
	MaxPatternCount  = 20
	MinPatternWindow = 7
	MaxPatternWindow = 90
)

// Valid meldt of de drempels binnen de grenzen vallen.
func (c PatternConfig) Valid() bool {
	return c.MinCount >= MinPatternCount && c.MinCount <= MaxPatternCount &&
		c.WindowDays >= MinPatternWindow && c.WindowDays <= MaxPatternWindow
}

// PatternMatchThreshold: welk deel van de kernwoorden van de kortste tekst moet overeenkomen.
// Strikt meer dan de helft: bij twee kernwoorden moeten ze allebei kloppen.
const PatternMatchThreshold = 0.6

// SameOccurrenceWindow: een hulpvraag zo kort na een samenvatting komt uit hetzelfde gesprek.
const SameOccurrenceWindow = time.Hour

// MaxPatternKeywords is het hoogste aantal kernwoorden van een patroon.
const MaxPatternKeywords = 3

// MaxPatternExamples is het hoogste aantal voorbeelden bij een patroon.
const MaxPatternExamples = 3

// MaxExampleRunes is de langste tekst van een voorbeeld.
const MaxExampleRunes = 160

// PatternItem is één samenvatting of hulpvraag van een cliënt.
type PatternItem struct {
	At       time.Time
	Category string
	Text     string
	Source   string
}

// patternStopwords zijn woorden die in bijna elke hulpvraag kunnen staan en dus niets zeggen over
// het onderwerp (bovenop de stopwoorden van similarity.go).
var patternStopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`zoek gezocht vraag gevraagd wil ga kom weet wist weten staan staat stond stonden
		ligt liggen lag lagen help hulp helpen hielp geholpen keer weer steeds opnieuw vandaag even welke welk wanneer
		waarom hier daar nou heel erg veel beetje terug zit zitten zat doen doet deed gedaan maken maakt maakte
		moeten kunnen willen hebben gehad ben bent mee alles niets niks kwijt uitgelegd gezegd verteld gesteld
		vertelde antwoord kreeg krijgen gekregen gebeld bellen belde nodig zelf soms vaak eerst daarna toen
		hulpknop slingbag knop gesprek samenvatting reden mijn jouw onze ons uw jullie`) {
		patternStopwords[w] = true
	}
}

// patternLemmas brengt extra vervoegingen terug (bovenop lemmas in similarity.go).
var patternLemmas = map[string]string{
	"zocht": "zoek", "zoekt": "zoek", "zoeken": "zoek", "lagen": "liggen", "stonden": "staan",
}

// stem haalt een meervoud eraf: -en ("borden" → "bord", "brillen" → "bril") en -s
// ("sleutels" → "sleutel"). Bewust eenvoudig; beide vormen van een woord komen zo op dezelfde stam.
func stem(w string) string {
	r := []rune(w)
	switch {
	case len(r) >= 5 && strings.HasSuffix(w, "en"):
		r = r[:len(r)-2]
		if n := len(r); n >= 2 && r[n-1] == r[n-2] && !isVowel(r[n-1]) {
			r = r[:n-1]
		}
	case len(r) >= 5 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		r = r[:len(r)-1]
	}
	return string(r)
}

func isVowel(r rune) bool { return strings.ContainsRune("aeiouy", r) }

// Keywords geeft de kernwoorden van een tekst: stam → leesbare vorm (de eerste vorm in de tekst).
func Keywords(text string) map[string]string {
	out := map[string]string{}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		if l, ok := lemmas[w]; ok {
			w = l
		}
		if l, ok := patternLemmas[w]; ok {
			w = l
		}
		if utf8.RuneCountInString(w) < 3 || stopwords[w] || patternStopwords[w] || isNumber(w) {
			continue
		}
		s := stem(w)
		if patternStopwords[s] {
			continue
		}
		if _, ok := out[s]; !ok {
			out[s] = w
		}
	}
	return out
}

func isNumber(w string) bool {
	for _, r := range w {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// keywordOverlap is het deel van de kernwoorden van de kleinste verzameling dat ook in de andere
// staat (0 als een van beide leeg is).
func keywordOverlap(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if len(b) < len(a) {
		a, b = b, a
	}
	shared := 0
	for w := range a {
		if b[w] {
			shared++
		}
	}
	return float64(shared) / float64(len(a))
}

func keySet[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

func sliceSet(words []string) map[string]bool {
	out := make(map[string]bool, len(words))
	for _, w := range words {
		out[w] = true
	}
	return out
}

// MatchesPattern meldt of een tekst over hetzelfde onderwerp gaat als een patroon.
func MatchesPattern(it PatternItem, category string, keywords []string) bool {
	return it.Category == category && keywordOverlap(keySet(Keywords(it.Text)), sliceSet(keywords)) >= PatternMatchThreshold
}

// TopicGroup is een groep teksten over hetzelfde onderwerp bij één cliënt.
type TopicGroup struct {
	Category    string
	Keywords    []string // stammen, vaakst eerst
	Labels      []string // leesbare vorm van Keywords
	Items       []PatternItem
	Occurrences int
	Recent      int // tweede helft van het venster
	Previous    int // eerste helft van het venster
	Trend       string
	FirstAt     time.Time
	LastAt      time.Time
	Examples    []string
	Sources     map[string]int
}

// IsPattern meldt of de groep vaak genoeg voorkwam.
func (g TopicGroup) IsPattern(cfg PatternConfig) bool { return g.Occurrences >= cfg.MinCount }

// TrendOf vergelijkt de tweede helft van het venster met de eerste.
func TrendOf(recent, previous int) string {
	switch {
	case recent > previous:
		return TrendRising
	case recent < previous:
		return TrendFalling
	default:
		return TrendSteady
	}
}

// windowMid is het midden van het venster dat eindigt op now.
func windowMid(now time.Time, windowDays int) time.Time {
	half := time.Duration(windowDays) * 24 * time.Hour / 2
	return now.Add(-half)
}

// sortItems zet teksten in een vaste volgorde (tijd, bron, tekst), zodat de uitkomst nooit van
// de volgorde uit de database afhangt.
func sortItems(items []PatternItem) []PatternItem {
	out := append([]PatternItem(nil), items...)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if !a.At.Equal(b.At) {
			return a.At.Before(b.At)
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		return a.Text < b.Text
	})
	return out
}

// GroupTopics groepeert de teksten van één cliënt per onderwerp. Alleen teksten in het venster
// [now − WindowDays, now) tellen mee. Alle groepen komen terug (ook die onder de drempel), de
// meeste keren eerst; met IsPattern zie je welke een patroon zijn.
func GroupTopics(items []PatternItem, now time.Time, cfg PatternConfig) []TopicGroup {
	from := now.AddDate(0, 0, -cfg.WindowDays)
	type group struct {
		category string
		members  []PatternItem
		kws      []map[string]string
	}
	var groups []*group
	for _, it := range sortItems(items) {
		if it.At.Before(from) || !it.At.Before(now) {
			continue
		}
		kw := Keywords(it.Text)
		if len(kw) == 0 {
			continue
		}
		set := keySet(kw)
		var best *group
		bestScore := 0.0
		for _, g := range groups {
			if g.category != it.Category {
				continue
			}
			for _, m := range g.kws {
				if s := keywordOverlap(set, keySet(m)); s > bestScore {
					best, bestScore = g, s
				}
			}
		}
		if best != nil && bestScore >= PatternMatchThreshold {
			best.members = append(best.members, it)
			best.kws = append(best.kws, kw)
			continue
		}
		groups = append(groups, &group{category: it.Category, members: []PatternItem{it}, kws: []map[string]string{kw}})
	}
	mid := windowMid(now, cfg.WindowDays)
	out := make([]TopicGroup, 0, len(groups))
	for _, g := range groups {
		tg := summarise(g.category, g.members, g.kws, mid)
		out = append(out, tg)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Occurrences != out[j].Occurrences {
			return out[i].Occurrences > out[j].Occurrences
		}
		if !out[i].FirstAt.Equal(out[j].FirstAt) {
			return out[i].FirstAt.Before(out[j].FirstAt)
		}
		return strings.Join(out[i].Keywords, " ") < strings.Join(out[j].Keywords, " ")
	})
	return out
}

// occurrenceTimes telt de keren in een groep (chronologische leden): een tekst van een andere
// bron binnen SameOccurrenceWindow na het begin van de vorige keer hoort bij die keer.
func occurrenceTimes(members []PatternItem) []time.Time {
	type occ struct {
		at      time.Time
		sources map[string]bool
	}
	var list []*occ
	for _, m := range members {
		if n := len(list); n > 0 {
			last := list[n-1]
			if !last.sources[m.Source] && m.At.Sub(last.at) <= SameOccurrenceWindow {
				last.sources[m.Source] = true
				continue
			}
		}
		list = append(list, &occ{at: m.At, sources: map[string]bool{m.Source: true}})
	}
	out := make([]time.Time, len(list))
	for i, o := range list {
		out[i] = o.at
	}
	return out
}

// CountOccurrences telt de keren in [from, to) van de teksten die bij een patroon horen.
func CountOccurrences(items []PatternItem, category string, keywords []string, from, to time.Time) int {
	var members []PatternItem
	for _, it := range sortItems(items) {
		if !it.At.Before(from) && it.At.Before(to) && MatchesPattern(it, category, keywords) {
			members = append(members, it)
		}
	}
	return len(occurrenceTimes(members))
}

func summarise(category string, members []PatternItem, kws []map[string]string, mid time.Time) TopicGroup {
	tg := TopicGroup{Category: category, Items: members, Sources: map[string]int{}}
	times := occurrenceTimes(members)
	tg.Occurrences = len(times)
	for _, t := range times {
		if t.Before(mid) {
			tg.Previous++
		} else {
			tg.Recent++
		}
	}
	tg.Trend = TrendOf(tg.Recent, tg.Previous)
	tg.FirstAt, tg.LastAt = members[0].At, members[len(members)-1].At
	for _, m := range members {
		tg.Sources[m.Source]++
	}
	tg.Keywords, tg.Labels = keyPhrases(kws)
	seen := map[string]bool{}
	for i := len(members) - 1; i >= 0 && len(tg.Examples) < MaxPatternExamples; i-- {
		text := shortText(members[i].Text, MaxExampleRunes)
		if k := strings.ToLower(text); text != "" && !seen[k] {
			seen[k] = true
			tg.Examples = append(tg.Examples, text)
		}
	}
	return tg
}

// keyPhrases kiest de kernwoorden van een groep: woorden die in minstens de helft van de leden
// staan (vaakst eerst, dan alfabetisch), hooguit MaxPatternKeywords. Staat geen enkel woord in de
// helft, dan het vaakst gebruikte. De leesbare vorm is de vorm die het vaakst voorkwam.
func keyPhrases(kws []map[string]string) ([]string, []string) {
	count := map[string]int{}
	forms := map[string]map[string]int{}
	for _, kw := range kws {
		for s, f := range kw {
			count[s]++
			if forms[s] == nil {
				forms[s] = map[string]int{}
			}
			forms[s][f]++
		}
	}
	stems := make([]string, 0, len(count))
	for s := range count {
		stems = append(stems, s)
	}
	sort.Slice(stems, func(i, j int) bool {
		if count[stems[i]] != count[stems[j]] {
			return count[stems[i]] > count[stems[j]]
		}
		return stems[i] < stems[j]
	})
	need := int(math.Ceil(float64(len(kws)) / 2))
	var keys []string
	for _, s := range stems {
		if count[s] >= need && len(keys) < MaxPatternKeywords {
			keys = append(keys, s)
		}
	}
	if len(keys) == 0 && len(stems) > 0 {
		keys = stems[:1]
	}
	labels := make([]string, len(keys))
	for i, s := range keys {
		best, bestN := "", 0
		for f, n := range forms[s] {
			if n > bestN || (n == bestN && f < best) {
				best, bestN = f, n
			}
		}
		labels[i] = best
	}
	return keys, labels
}

var phoneRe = regexp.MustCompile(`\+?\d[\d\s-]{7,}\d`)

// shortText maakt een tekst kort en op één regel; te lang wordt afgekapt op een woordgrens.
func shortText(text string, max int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= max {
		return text
	}
	r := []rune(text)[:max-1]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > max/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// ScrubNames vervangt bekende namen (hele woorden, hoofdletterongevoelig) door "iemand" en
// telefoonnummers door "[nummer]". De Pi doet dit al vóór het versturen; de cloud doet het nog eens
// met de namen die hij zelf kent (weergavenaam van de cliënt en naam van de begeleider).
func ScrubNames(text string, names []string) string {
	var parts []string
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.TrimSpace(n)
		cands := append([]string{n}, strings.Fields(n)...)
		for _, c := range cands {
			if utf8.RuneCountInString(c) > 2 && !seen[strings.ToLower(c)] {
				seen[strings.ToLower(c)] = true
				parts = append(parts, c)
			}
		}
	}
	sort.Slice(parts, func(i, j int) bool { return len(parts[i]) > len(parts[j]) })
	for _, p := range parts {
		re, err := regexp.Compile(`(?i)(^|[^\pL\pN])` + regexp.QuoteMeta(p) + `($|[^\pL\pN])`)
		if err != nil {
			continue
		}
		// Twee keer: een naam direct na een vervangen naam deelt het scheidingsteken.
		for range 2 {
			text = re.ReplaceAllString(text, "${1}iemand${2}")
		}
	}
	return phoneRe.ReplaceAllString(text, "[nummer]")
}

// Leesbare namen van de categorieën als kop van een patroon.
var categoryTitles = map[string]string{
	"activiteit": "Activiteiten", "orientatie": "Oriëntatie", "herinnering": "Herinneringen",
	"gezelschap": "Gezelschap", "praktisch": "Praktisch", "gezondheid": "Gezondheid", "onrust": "Onrust",
	"begeleider": "Begeleider", "technisch": "Techniek", "overig": "Overig",
}

// PatternLabel is de kop van een patroon, bijvoorbeeld "Praktisch: borden".
func PatternLabel(category string, labels []string) string {
	title := categoryTitles[category]
	if title == "" {
		title = "Overig"
	}
	return title + ": " + strings.Join(labels, ", ")
}
