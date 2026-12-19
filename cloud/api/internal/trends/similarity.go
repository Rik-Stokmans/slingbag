package trends

import (
	"sort"
	"strings"
	"time"
	"unicode"
)

// Herhaalde vragen: gesprekssamenvattingen die op elkaar lijken ("Vroeg welke dag het is.",
// "Vraagt welke dag het vandaag is.") worden gegroepeerd. Dat gebeurt hier in Go met woorden-
// overlap (Jaccard), zonder AI en zonder dat er tekst de database uit gaat.

// DefaultSimilarity is de minimale overlap om twee samenvattingen als dezelfde vraag te zien.
const DefaultSimilarity = 0.5

// SummaryItem is één opgeslagen samenvatting.
type SummaryItem struct {
	At       time.Time
	Category string
	Text     string
}

// RepeatedGroup is een groep gelijkende samenvattingen.
type RepeatedGroup struct {
	Text     string    `json:"text"` // de nieuwste samenvatting van de groep
	Count    int       `json:"count"`
	Category string    `json:"category"` // meest voorkomende categorie
	FirstAt  time.Time `json:"first_at"`
	LastAt   time.Time `json:"last_at"`
	Examples []string  `json:"examples,omitempty"` // hooguit drie andere formuleringen
}

// stopwords zijn woorden die niets zeggen over het onderwerp, plus de werkwoorden waarmee
// bijna elke samenvatting begint ("vroeg", "wilde").
var stopwords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`de het een en of is was er dat die dit deze in op te van voor met aan om naar bij
		ook nog al wel niet geen zich hij zij ze haar hem zijn hun je jij u ik mij me wat wie waar hoe als dan maar want
		omdat toen werd wordt kan kon zou moet mag heeft had hebben over uit tot door na wil vraag zeg vertel
		gebruiker begeleider iemand iets even graag the a an and or is to of in on for with`) {
		stopwords[w] = true
	}
}

// lemmas brengt vervoegingen terug tot één vorm.
var lemmas = map[string]string{
	"vroeg": "vraag", "vraagt": "vraag", "vragen": "vraag", "vroegen": "vraag", "vroegt": "vraag",
	"wilde": "wil", "wilt": "wil", "willen": "wil", "wou": "wil",
	"zei": "zeg", "zegt": "zeg", "zeggen": "zeg",
	"vertelde": "vertel", "vertelt": "vertel", "vertellen": "vertel",
	"komt": "kom", "komen": "kom", "kwam": "kom",
	"gaat": "ga", "gaan": "ga", "ging": "ga",
	"zocht": "zoek", "zoekt": "zoek", "zoeken": "zoek",
}

// tokens geeft de betekenisvolle woorden van een samenvatting als verzameling.
func tokens(text string) map[string]bool {
	out := map[string]bool{}
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for _, w := range words {
		if l, ok := lemmas[w]; ok {
			w = l
		}
		if len([]rune(w)) < 3 || stopwords[w] {
			continue
		}
		out[w] = true
	}
	return out
}

// jaccard is |A∩B| / |A∪B|.
func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// GroupSimilar groepeert samenvattingen met minstens threshold overlap. Elke samenvatting komt
// bij de groep waarmee hij het meest overlapt (vergeleken met alle leden). Alleen groepen met
// minstens minCount leden komen terug, grootste eerst.
func GroupSimilar(items []SummaryItem, threshold float64, minCount int) []RepeatedGroup {
	sorted := append([]SummaryItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })
	type group struct {
		members []SummaryItem
		toks    []map[string]bool
	}
	var groups []*group
	for _, it := range sorted {
		t := tokens(it.Text)
		if len(t) == 0 {
			continue
		}
		var best *group
		bestScore := 0.0
		for _, g := range groups {
			for _, gt := range g.toks {
				if s := jaccard(t, gt); s > bestScore {
					best, bestScore = g, s
				}
			}
		}
		if best != nil && bestScore >= threshold {
			best.members = append(best.members, it)
			best.toks = append(best.toks, t)
			continue
		}
		groups = append(groups, &group{members: []SummaryItem{it}, toks: []map[string]bool{t}})
	}
	out := []RepeatedGroup{}
	for _, g := range groups {
		if len(g.members) < minCount {
			continue
		}
		newest := g.members[len(g.members)-1]
		cats := map[string]int{}
		rg := RepeatedGroup{Text: newest.Text, Count: len(g.members), FirstAt: g.members[0].At, LastAt: newest.At}
		seen := map[string]bool{strings.ToLower(newest.Text): true}
		for i := len(g.members) - 1; i >= 0; i-- {
			m := g.members[i]
			cats[m.Category]++
			if k := strings.ToLower(m.Text); !seen[k] && len(rg.Examples) < 3 {
				seen[k] = true
				rg.Examples = append(rg.Examples, m.Text)
			}
		}
		for c, n := range cats {
			if n > cats[rg.Category] || (n == cats[rg.Category] && c < rg.Category) {
				rg.Category = c
			}
		}
		out = append(out, rg)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].LastAt.After(out[j].LastAt)
	})
	return out
}
