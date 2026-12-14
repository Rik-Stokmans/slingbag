package trends

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/ai"
	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/db"
)

// Demo-analyse. Zonder OPENROUTER_API_KEY, in een demo-omgeving (DEMO_PASSWORD gezet), is er geen
// taalmodel. In plaats van een lege of foute trendomgeving gebruikt de service dan:
//
//   - weekoverzichten: DemoLLM, een vaste regelset die uit dezelfde cijfers (met sleutels) tekst
//     maakt als het echte model zou krijgen. De uitvoer gaat door dezelfde controle als die van
//     het model (getallen onderbouwd, geen diagnose). Het resultaat is opgeslagen met model
//     "demo-analyse".
//   - de vraagbox: opgeslagen vragen met een vooraf berekend antwoord (trend_questions met model
//     "demo-analyse", gevuld door de demo-seed). Een vraag die erop lijkt krijgt dat antwoord; anders
//     noemt het antwoord de beschikbare voorbeeldvragen.
//   - suggesties bij patronen: zoals altijd de vaste regels als er geen model is.
//
// Met een sleutel draait de echte AI; deze code doet dan niets. De web-app toont "demo-analyse"
// overal waar het model zo heet.

// DemoModel is de naam die bij opgeslagen demo-analyses staat (trend_digests.model en trend_questions.model).
const DemoModel = "demo-analyse"

// demoQuestionMinScore is de minimale overlap om een opgeslagen vraag als antwoord te geven.
const demoQuestionMinScore = 0.5

// DemoLLM maakt weekoverzichten volgens vaste regels uit de cijfers. Voor andere aanvragen
// (suggesties) geeft hij ErrUnavailable, zodat de vaste regels van de patronen gelden.
type DemoLLM struct{}

// Chat implementeert ai.LLM.
func (DemoLLM) Chat(_ context.Context, req ai.ChatRequest) (ai.ChatResponse, error) {
	if len(req.Messages) < 2 || req.Messages[0].Content != digestPrompt {
		return ai.ChatResponse{}, ai.ErrUnavailable
	}
	var in struct {
		Cijfers map[string]struct {
			Waarde float64 `json:"waarde"`
		} `json:"cijfers"`
	}
	if err := json.Unmarshal([]byte(extractJSON(req.Messages[1].Content)), &in); err != nil {
		return ai.ChatResponse{}, fmt.Errorf("demo-analyse: invoer onleesbaar: %w", err)
	}
	vals := map[string]float64{}
	for k, c := range in.Cijfers {
		vals[k] = c.Waarde
	}
	out := demoDigest(vals)
	raw, err := json.Marshal(out)
	if err != nil {
		return ai.ChatResponse{}, err
	}
	return ai.ChatResponse{Content: string(raw), FinishReason: "stop", Model: DemoModel}, nil
}

func demoDigest(v map[string]float64) modelDigest {
	get := func(k string) (float64, bool) { x, ok := v[k]; return x, ok }
	n := func(k string) int { x, _ := get(k); return int(math.Round(x)) }
	var out modelDigest
	out.Samenvatting = modelStatement{
		Soort:        "samenvatting",
		Tekst:        fmt.Sprintf("Deze week %d hulpknopgesprekken (vorige week %d) en %d afgeronde activiteiten.", n("gesprekken"), n("gesprekken_vorige_week"), n("activiteiten_afgerond")),
		Onderbouwing: []string{"gesprekken", "gesprekken_vorige_week", "activiteiten_afgerond"},
	}
	add := func(kind, text string, keys ...string) {
		if len(out.Signalen) < MaxSignals {
			out.Signalen = append(out.Signalen, modelStatement{Soort: kind, Tekst: text, Onderbouwing: keys})
		}
	}
	total := n("gesprekken")

	// Avond: veel hulpvragen na het eten, en dat neemt toe.
	if avond := n("dagdeel_avond"); avond >= 3 && avond*2 >= total {
		add("aandacht", fmt.Sprintf("De meeste hulpvragen kwamen in de avond: %d van de %d gesprekken.", avond, total), "dagdeel_avond", "gesprekken")
		if prev, ok := get("dagdeel_avond_vorige_week"); ok && prev > 0 && avond >= int(math.Ceil(prev*1.3)) {
			add("meer", fmt.Sprintf("Hulpvragen in de avond namen toe: %d tegen %d vorige week.", avond, int(prev)), "dagdeel_avond", "dagdeel_avond_vorige_week")
		}
	} else if total >= 4 && n("gesprekken_vorige_week") > 0 {
		if pct, ok := get("gesprekken_verandering_pct"); ok && math.Abs(pct) >= 30 {
			kind, word := "meer", "toe"
			if pct < 0 {
				kind, word = "minder", "af"
			}
			add(kind, fmt.Sprintf("Het aantal hulpknopgesprekken nam %s met %d procent: %d tegen %d vorige week.", word, int(math.Abs(pct)), total, n("gesprekken_vorige_week")),
				"gesprekken", "gesprekken_vorige_week", "gesprekken_verandering_pct")
		}
	}

	// Weekend.
	za, zaOK := get("weekdag_zaterdag")
	zo, zoOK := get("weekdag_zondag")
	if weekend := int(za + zo); weekend >= 3 && weekend*2 >= total {
		switch {
		case zaOK && zoOK:
			add("aandacht", fmt.Sprintf("Relatief veel hulpvragen in het weekend: %d op zaterdag en %d op zondag.", int(za), int(zo)), "weekdag_zaterdag", "weekdag_zondag")
		case zaOK:
			add("aandacht", fmt.Sprintf("Relatief veel hulpvragen in het weekend: %d op zaterdag.", int(za)), "weekdag_zaterdag")
		default:
			add("aandacht", fmt.Sprintf("Relatief veel hulpvragen in het weekend: %d op zondag.", int(zo)), "weekdag_zondag")
		}
	}

	// Uitnodigingen die niet tot een activiteit leiden.
	if inv, started := n("uitnodigingen"), n("activiteiten_gestart"); inv >= 4 && started*2 <= inv {
		add("aandacht", fmt.Sprintf("Slechts %d van de %d uitnodigingen leidde tot een gestarte activiteit.", started, inv), "activiteiten_gestart", "uitnodigingen")
	}

	// Begeleiderhulp bij een stap.
	bestKey, best := "", 0
	for k, x := range v {
		if strings.HasPrefix(k, "begeleiderhulp_") && strings.Contains(k, "_stap_") && int(x) > best {
			bestKey, best = k, int(x)
		}
	}
	if best >= 3 {
		step := bestKey[strings.LastIndex(bestKey, "_")+1:]
		add("aandacht", fmt.Sprintf("Bij stap %s van een activiteit was vaak hulp van de begeleider nodig: %d keer.", step, best), bestKey)
	}

	// Positief nieuws.
	if done, prev := n("activiteiten_afgerond"), n("activiteiten_afgerond_vorige_week"); done >= 3 && float64(done) >= float64(prev)*1.25 && prev > 0 {
		add("positief", fmt.Sprintf("Meer activiteiten afgerond: %d tegen %d vorige week.", done, prev), "activiteiten_afgerond", "activiteiten_afgerond_vorige_week")
	}
	if pct, ok := get("afrondpercentage"); ok && pct <= 55 && n("activiteiten_gestart") >= 3 {
		add("aandacht", fmt.Sprintf("Slechts %d procent van de gestarte activiteiten is afgerond; de rest is gestopt.", int(pct)), "afrondpercentage")
	}
	if mis, prev := n("misverstanden"), n("misverstanden_vorige_week"); prev >= 3 && mis*2 <= prev {
		add("positief", fmt.Sprintf("Minder keren niet verstaan of niet begrepen: %d tegen %d vorige week.", mis, prev), "misverstanden", "misverstanden_vorige_week")
	}
	if sp := n("spoed"); sp >= 2 {
		add("aandacht", fmt.Sprintf("%d gesprekken met een spoedmelding naar de begeleider.", sp), "spoed")
	}
	return out
}

// NewDemoService maakt een service voor de demo-seed: dezelfde code als de API, met DemoLLM als
// model en een eigen klok. Alleen voor cmd/demoseed en tests.
func NewDemoService(pool *pgxpool.Pool, now func() time.Time, log *slog.Logger) *Service {
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		loc = time.UTC
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		DB:         pool,
		LLM:        DemoLLM{},
		Demo:       true,
		AIDefaults: ai.Settings{TrendsModel: DemoModel, ReasoningEffort: "low", ZDROnly: true},
		USDEURRate: 1,
		Agg:        Aggregator{TZ: "Europe/Amsterdam", Loc: loc},
		Now:        now,
		Log:        log,
	}
}

// MakeDigest maakt (of vervangt) het weekoverzicht van één cliënt en één week, op de gewone manier.
func (s *Service) MakeDigest(ctx context.Context, scope db.Scope, clientID string, monday time.Time) error {
	var id string
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		var err error
		id, _, err = claimDigest(ctx, tx, clientID, monday, true)
		return err
	})
	if err != nil {
		return err
	}
	return s.generateDigest(ctx, scope, id, clientID, monday)
}

// MondayOf geeft de maandag (UTC-middernacht als kalenderdatum) van de week waarin t valt, in de
// tijdzone van de rapportage.
func (s *Service) MondayOf(t time.Time) time.Time { return mondayOf(dateOf(t, s.Agg.Loc)) }

// WeekRange geeft [maandag 00:00, volgende maandag 00:00) in de tijdzone van de rapportage.
func (s *Service) WeekRange(monday time.Time) (time.Time, time.Time) {
	return weekRange(monday, s.Agg.Loc)
}

// --- vraagbox in demo-modus --------------------------------------------------------------------

type demoQuestion struct {
	question string
	answer   string
	clientID *string
	calls    []ToolCallLog
}

// demoAsk geeft het opgeslagen antwoord op de best passende demo-vraag.
func (s *Service) demoAsk(ctx context.Context, scope db.Scope, question, onlyClient string) (Answer, error) {
	var lib []demoQuestion
	err := db.WithOrgTx(ctx, s.DB, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT question, answer, client_id::text, tool_calls
			FROM trend_questions WHERE model = $1 AND answer IS NOT NULL
			ORDER BY created_at, id`, DemoModel)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var q demoQuestion
			var raw []byte
			if err := rows.Scan(&q.question, &q.answer, &q.clientID, &raw); err != nil {
				return err
			}
			_ = json.Unmarshal(raw, &q.calls)
			lib = append(lib, q)
		}
		return rows.Err()
	})
	if err != nil {
		return Answer{}, err
	}
	want := demoTokens(question)
	var best *demoQuestion
	bestScore := 0.0
	for i := range lib {
		q := &lib[i]
		score := demoScore(want, demoTokens(q.question))
		switch {
		case q.clientID == nil:
			// Vraag over de hele organisatie: altijd een kandidaat.
		case onlyClient != "" && *q.clientID == onlyClient:
			// Vraag over deze cliënt.
		case onlyClient == "" && score >= demoQuestionMinScore+0.25:
			// Cliëntvraag in het organisatiescherm: alleen bij een sterke overeenkomst.
		default:
			continue
		}
		if score > bestScore {
			best, bestScore = q, score
		}
	}
	if best != nil && bestScore >= demoQuestionMinScore {
		calls := best.calls
		if calls == nil {
			calls = []ToolCallLog{}
		}
		return Answer{Text: best.answer, ToolCalls: calls, Model: DemoModel, Steps: 0}, nil
	}
	seen := map[string]bool{}
	var examples []string
	for _, q := range lib {
		if (onlyClient == "" || q.clientID == nil || *q.clientID == onlyClient) && !seen[q.question] && len(examples) < 4 {
			seen[q.question] = true
			examples = append(examples, "\""+q.question+"\"")
		}
	}
	sort.Strings(examples)
	text := "Dit is een demo-analyse: er is geen live AI gekoppeld, dus ik kan alleen vragen beantwoorden waarvoor een analyse is opgeslagen."
	if len(examples) > 0 {
		text += " Probeer bijvoorbeeld " + strings.Join(examples, ", ") + "."
	}
	text += " " + Disclaimer
	return Answer{Text: text, ToolCalls: []ToolCallLog{}, Model: DemoModel}, nil
}

// demoGeneric zijn woorden die in bijna elke vraag staan en dus niets zeggen over het onderwerp.
var demoGeneric = map[string]bool{"hulpknop": true, "slingbag": true, "cliënt": true, "client": true, "meest": true, "welk": true,
	"wordt": true, "wat": true, "vaker": true, "bij": true, "heeft": true, "hebben": true, "zijn": true, "waar": true, "hoe": true,
	"kunnen": true, "geef": true, "vertel": true, "laat": true, "zien": true, "mij": true, "steeds": true, "wie": true}

// demoSynonyms brengt woorden uit een vraag terug op de woorden van de opgeslagen vragen.
var demoSynonyms = map[string]string{
	"wanneer": "moment", "tijdstip": "moment", "dagdeel": "moment", "uur": "moment", "tijd": "moment",
	"meer": "toe", "stijgt": "toe", "stijgen": "toe", "stijging": "toe", "toename": "toe", "groeit": "toe", "oploopt": "toe", "neemt": "neem",
	"wijziging": "aanpassing", "verandering": "aanpassing", "aangepast": "aanpassing", "gewijzigd": "aanpassing", "aanpassen": "aanpassing",
	"helpt": "geholpen", "hielp": "geholpen", "helpen": "geholpen", "effect": "geholpen", "werkt": "geholpen", "verbeterd": "geholpen",
	"laten": "vergeten", "liggen": "vergeten", "vergeet": "vergeten", "kwijt": "vergeten", "zoekt": "vergeten",
	"vaakst": "vaakst", "frequent": "vaakst", "terugkomen": "terug", "herhaald": "terug", "herhalen": "terug",
}

// demoTokens maakt van een vraag een verzameling kernwoorden, met voorvoegsels en synoniemen
// teruggebracht ("koffieapparaat" en "koffiemachine" worden "koffie").
func demoTokens(text string) map[string]bool {
	out := map[string]bool{}
	for w := range tokens(text) {
		w = strings.ToLower(w)
		for _, prefix := range []string{"koffie", "avond", "weekend", "gebruik", "dag"} {
			if strings.HasPrefix(w, prefix) {
				w = prefix
			}
		}
		if s, ok := demoSynonyms[w]; ok {
			w = s
		}
		if demoGeneric[w] || w == "gebruik" || utf8.RuneCountInString(w) < 3 {
			continue
		}
		out[w] = true
	}
	return out
}

// demoScore is het deel van de kortste woordverzameling dat in de andere zit (0 bij geen overlap).
func demoScore(a, b map[string]bool) float64 {
	n := min(len(a), len(b))
	if n == 0 {
		return 0
	}
	inter := 0
	for w := range a {
		if b[w] {
			inter++
		}
	}
	return float64(inter) / float64(n)
}
