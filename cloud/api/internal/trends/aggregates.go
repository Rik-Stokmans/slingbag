package trends

import (
	"context"
	"math"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// Alle queries in dit bestand zijn vast en draaien in een transactie met organisatiescope
// (db.WithOrgTx). RLS houdt andere organisaties buiten beeld; de filters hieronder beperken
// alleen verder (cliënt of locatie).

// Filter beperkt een aggregaat tot één cliënt of één locatie. Leeg = de hele organisatie.
type Filter struct {
	ClientID   string
	LocationID string
}

func (f Filter) args() (any, any) {
	var c, l any
	if f.ClientID != "" {
		c = f.ClientID
	}
	if f.LocationID != "" {
		l = f.LocationID
	}
	return c, l
}

// Categorieën en uitkomsten uit het protocol (docs/protocol.md 6.4).
var (
	Categories = []string{"activiteit", "orientatie", "herinnering", "gezelschap", "praktisch", "gezondheid",
		"onrust", "begeleider", "technisch", "overig"}
	Outcomes = []string{"opgelost", "activiteit_gestart", "begeleider_ingeschakeld", "doorverwezen_noodplan",
		"afgebroken", "niet_begrepen", "technische_fout"}
)

// OutcomeGroups vat uitkomsten samen tot wat een professional wil weten: loste de AI het op,
// was een begeleider nodig, of startte er een activiteit.
var OutcomeGroups = map[string]string{
	"opgelost":                "opgelost_door_ai",
	"activiteit_gestart":      "activiteit_gestart",
	"begeleider_ingeschakeld": "begeleider_nodig",
	"doorverwezen_noodplan":   "begeleider_nodig",
	"afgebroken":              "niet_opgelost",
	"niet_begrepen":           "niet_opgelost",
	"technische_fout":         "niet_opgelost",
}

// OutcomeGroupNames in vaste volgorde.
var OutcomeGroupNames = []string{"opgelost_door_ai", "begeleider_nodig", "activiteit_gestart", "niet_opgelost"}

// Series zijn de cijfers voor één periode (dag, week of de hele gevraagde periode).
type Series struct {
	PeriodStart         string         `json:"period_start"`
	HelpConversations   int            `json:"help_conversations"`
	Urgent              int            `json:"urgent"`
	Misunderstandings   int            `json:"misunderstandings"`
	AvgDurationS        *float64       `json:"avg_duration_s"`
	Invitations         int            `json:"invitations"`
	ActivitiesStarted   int            `json:"activities_started"`
	ActivitiesCompleted int            `json:"activities_completed"`
	ActivitiesStopped   int            `json:"activities_stopped"`
	CompletionRate      *float64       `json:"completion_rate"`
	CaretakerHelp       int            `json:"caretaker_help"`
	ByCategory          map[string]int `json:"by_category"`
	ByOutcome           map[string]int `json:"by_outcome"`
	ByOutcomeGroup      map[string]int `json:"by_outcome_group"`
	ByHour              []int          `json:"by_hour"`
	ByWeekday           []int          `json:"by_weekday"`
	// RepeatedQuestions telt per categorie de gesprekken waarin dezelfde cliënt die dag al eerder
	// een vraag in die categorie stelde (alleen uit de samenvattingen, nooit uit tekst).
	RepeatedQuestions map[string]int `json:"repeated_questions"`
	// CaretakerHelpByStep is de begeleiderhulp per activiteit en stap in deze periode.
	CaretakerHelpByStep []SeriesStepHelp `json:"caretaker_help_by_step"`

	durationSum int
	stepIndex   map[stepKey]int
}

// SeriesStepHelp is de begeleiderhulp bij één stap binnen een reeks (TrendSeries in het contract).
type SeriesStepHelp struct {
	Activity string         `json:"activity"`
	Step     *int           `json:"step"`
	Count    int            `json:"count"`
	ByKind   map[string]int `json:"by_kind"`
}

type stepKey struct {
	activity string
	step     int
	hasStep  bool
}

func (s *Series) addStepHelp(activity string, step *int, kind string, n int) {
	k := stepKey{activity: activity}
	if step != nil {
		k.step, k.hasStep = *step, true
	}
	if s.stepIndex == nil {
		s.stepIndex = map[stepKey]int{}
	}
	i, ok := s.stepIndex[k]
	if !ok {
		var stepCopy *int
		if step != nil {
			v := *step
			stepCopy = &v
		}
		s.CaretakerHelpByStep = append(s.CaretakerHelpByStep, SeriesStepHelp{Activity: activity, Step: stepCopy, ByKind: map[string]int{}})
		i = len(s.CaretakerHelpByStep) - 1
		s.stepIndex[k] = i
	}
	s.CaretakerHelpByStep[i].Count += n
	s.CaretakerHelpByStep[i].ByKind[kind] += n
}

func newSeries(start time.Time) *Series {
	return &Series{PeriodStart: start.Format(DateFormat), ByCategory: map[string]int{}, ByOutcome: map[string]int{},
		ByOutcomeGroup: map[string]int{}, ByHour: make([]int, 24), ByWeekday: make([]int, 7),
		RepeatedQuestions: map[string]int{}, CaretakerHelpByStep: []SeriesStepHelp{}}
}

func (s *Series) finish() {
	sort.SliceStable(s.CaretakerHelpByStep, func(i, j int) bool {
		a, b := s.CaretakerHelpByStep[i], s.CaretakerHelpByStep[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Activity != b.Activity {
			return a.Activity < b.Activity
		}
		return stepVal(a.Step) < stepVal(b.Step)
	})
	s.stepIndex = nil
	if s.HelpConversations > 0 {
		avg := round1(float64(s.durationSum) / float64(s.HelpConversations))
		s.AvgDurationS = &avg
	}
	if s.ActivitiesStarted > 0 {
		rate := round1(float64(s.ActivitiesCompleted) / float64(s.ActivitiesStarted) * 100)
		s.CompletionRate = &rate
	}
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

// DayParts telt de gesprekken per dagdeel (nacht, ochtend, middag, avond).
func (s Series) DayParts() map[string]int {
	out := map[string]int{}
	for h, n := range s.ByHour {
		out[dayPart(h)] += n
	}
	return out
}

// Aggregator voert de vaste aggregaatqueries uit in een gegeven tijdzone.
type Aggregator struct {
	TZ  string // naam voor PostgreSQL (AT TIME ZONE)
	Loc *time.Location
}

// collect telt gesprekken en gebeurtenissen in [from, to) per bucket. bucket krijgt de lokale
// datum en geeft de begindatum van de bucket.
func (a Aggregator) collect(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time,
	bucket func(day time.Time) time.Time) (map[string]*Series, error) {
	out := map[string]*Series{}
	get := func(day time.Time) *Series {
		start := bucket(day)
		key := start.Format(DateFormat)
		s, ok := out[key]
		if !ok {
			s = newSeries(start)
			out[key] = s
		}
		return s
	}
	client, location := f.args()

	rows, err := tx.Query(ctx, `
		SELECT (s.started_at AT TIME ZONE $3)::date AS dag,
		       extract(hour FROM s.started_at AT TIME ZONE $3)::int AS uur,
		       s.category, s.outcome, s.urgent,
		       count(*)::int, coalesce(sum(s.misunderstandings), 0)::int, coalesce(sum(s.duration_s), 0)::int
		FROM conversation_summaries s
		WHERE s.started_at >= $1 AND s.started_at < $2
		  AND ($4::uuid IS NULL OR s.client_id = $4)
		  AND ($5::uuid IS NULL OR s.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $5))
		GROUP BY 1, 2, 3, 4, 5`, from, to, a.TZ, client, location)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var day time.Time
		var hour, n, mis, dur int
		var cat, outcome string
		var urgent bool
		if err := rows.Scan(&day, &hour, &cat, &outcome, &urgent, &n, &mis, &dur); err != nil {
			rows.Close()
			return nil, err
		}
		s := get(day)
		s.HelpConversations += n
		s.Misunderstandings += mis
		s.durationSum += dur
		if urgent {
			s.Urgent += n
		}
		s.ByCategory[cat] += n
		s.ByOutcome[outcome] += n
		s.ByOutcomeGroup[OutcomeGroups[outcome]] += n
		if hour >= 0 && hour < 24 {
			s.ByHour[hour] += n
		}
		s.ByWeekday[isoWeekday(day)] += n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Herhaalde vragen: per cliënt, dag en categorie telt elk gesprek na het eerste mee.
	rows, err = tx.Query(ctx, `
		SELECT (s.started_at AT TIME ZONE $3)::date AS dag, s.category,
		       (count(*) - count(DISTINCT s.client_id))::int
		FROM conversation_summaries s
		WHERE s.started_at >= $1 AND s.started_at < $2
		  AND ($4::uuid IS NULL OR s.client_id = $4)
		  AND ($5::uuid IS NULL OR s.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $5))
		GROUP BY 1, 2`, from, to, a.TZ, client, location)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var day time.Time
		var cat string
		var n int
		if err := rows.Scan(&day, &cat, &n); err != nil {
			rows.Close()
			return nil, err
		}
		if n > 0 {
			get(day).RepeatedQuestions[cat] += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Begeleiderhulp per activiteit en stap, per dag.
	rows, err = tx.Query(ctx, `
		SELECT (e.ts AT TIME ZONE $3)::date AS dag, e.activity, e.step, split_part(e.detail, ':', 1), count(*)::int
		FROM device_events e
		WHERE e.type = 'hulp_begeleider' AND e.detail ~ '^(aanwijzing|voorgedaan|overgenomen):'
		  AND e.ts >= $1 AND e.ts < $2
		  AND ($4::uuid IS NULL OR e.client_id = $4)
		  AND ($5::uuid IS NULL OR e.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $5))
		GROUP BY 1, 2, 3, 4
		ORDER BY 1, 2, 3, 4`, from, to, a.TZ, client, location)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var day time.Time
		var activity, kind string
		var step *int
		var n int
		if err := rows.Scan(&day, &activity, &step, &kind, &n); err != nil {
			rows.Close()
			return nil, err
		}
		get(day).addStepHelp(activity, step, kind, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Activiteiten: gestart = sessie met een keuze die met "beginnen" begint (zelf of met hulp),
	// afgerond/gestopt = einde van de sessie, begeleiderhulp = markering vanuit de app.
	rows, err = tx.Query(ctx, `
		SELECT (e.ts AT TIME ZONE $3)::date AS dag,
		       count(*) FILTER (WHERE e.type = 'uitnodiging')::int,
		       count(DISTINCT CASE WHEN e.type = 'keuze' AND e.detail LIKE 'beginnen%'
		             THEN e.device_id::text || '/' || CASE WHEN e.session = '' THEN e.id::text ELSE e.session END END)::int,
		       count(*) FILTER (WHERE e.type = 'afgerond')::int,
		       count(*) FILTER (WHERE e.type = 'gestopt')::int,
		       count(*) FILTER (WHERE e.type = 'hulp_begeleider' AND e.detail ~ '^(aanwijzing|voorgedaan|overgenomen):')::int
		FROM device_events e
		WHERE e.ts >= $1 AND e.ts < $2
		  AND e.type IN ('uitnodiging', 'keuze', 'afgerond', 'gestopt', 'hulp_begeleider')
		  AND ($4::uuid IS NULL OR e.client_id = $4)
		  AND ($5::uuid IS NULL OR e.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $5))
		GROUP BY 1`, from, to, a.TZ, client, location)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var day time.Time
		var inv, started, done, stopped, helped int
		if err := rows.Scan(&day, &inv, &started, &done, &stopped, &helped); err != nil {
			return nil, err
		}
		s := get(day)
		s.Invitations += inv
		s.ActivitiesStarted += started
		s.ActivitiesCompleted += done
		s.ActivitiesStopped += stopped
		s.CaretakerHelp += helped
	}
	return out, rows.Err()
}

// Totals geeft de cijfers van de hele periode [from, to) als één Series.
func (a Aggregator) Totals(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time) (Series, error) {
	start := dateOf(from, a.Loc)
	m, err := a.collect(ctx, tx, f, from, to, func(time.Time) time.Time { return start })
	if err != nil {
		return Series{}, err
	}
	s, ok := m[start.Format(DateFormat)]
	if !ok {
		s = newSeries(start)
	}
	s.finish()
	return *s, nil
}

// Granularities.
const (
	PerDay  = "dag"
	PerWeek = "week"
)

// SeriesBy geeft een reeks per dag of per week (maandag als begin), zonder gaten.
func (a Aggregator) SeriesBy(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time, granularity string) ([]Series, error) {
	bucket := func(d time.Time) time.Time { return d }
	step := func(d time.Time) time.Time { return d.AddDate(0, 0, 1) }
	if granularity == PerWeek {
		bucket = mondayOf
		step = func(d time.Time) time.Time { return d.AddDate(0, 0, 7) }
	}
	m, err := a.collect(ctx, tx, f, from, to, bucket)
	if err != nil {
		return nil, err
	}
	first, last := bucket(dateOf(from, a.Loc)), dateOf(to.Add(-time.Nanosecond), a.Loc)
	out := []Series{}
	for d := first; !d.After(last); d = step(d) {
		s, ok := m[d.Format(DateFormat)]
		if !ok {
			s = newSeries(d)
		}
		s.finish()
		out = append(out, *s)
	}
	return out, nil
}

// Change is de verandering van één cijfer ten opzichte van de vorige periode.
type Change struct {
	Current   int      `json:"current"`
	Previous  int      `json:"previous"`
	ChangePct *float64 `json:"change_pct"`
}

// ChangePct is de procentuele verandering; nil als de vorige waarde 0 was.
func ChangePct(cur, prev int) *float64 {
	if prev == 0 {
		return nil
	}
	v := round1(float64(cur-prev) / float64(prev) * 100)
	return &v
}

// Compare vergelijkt de belangrijkste cijfers van twee perioden.
func Compare(cur, prev Series) map[string]Change {
	out := map[string]Change{}
	add := func(k string, c, p int) { out[k] = Change{Current: c, Previous: p, ChangePct: ChangePct(c, p)} }
	add("help_conversations", cur.HelpConversations, prev.HelpConversations)
	add("urgent", cur.Urgent, prev.Urgent)
	add("misunderstandings", cur.Misunderstandings, prev.Misunderstandings)
	add("invitations", cur.Invitations, prev.Invitations)
	add("activities_started", cur.ActivitiesStarted, prev.ActivitiesStarted)
	add("activities_completed", cur.ActivitiesCompleted, prev.ActivitiesCompleted)
	add("caretaker_help", cur.CaretakerHelp, prev.CaretakerHelp)
	for _, g := range OutcomeGroupNames {
		add("outcome_"+g, cur.ByOutcomeGroup[g], prev.ByOutcomeGroup[g])
	}
	return out
}

// StepHelp telt de begeleiderhulp-markeringen bij één stap van een activiteit.
type StepHelp struct {
	Activity string         `json:"activity"`
	Step     *int           `json:"step"`
	Total    int            `json:"total"`
	ByKind   map[string]int `json:"by_kind"`
}

// CaretakerHelpBySteps telt per activiteit en stap hoe vaak een begeleider hielp
// (aanwijzing, voorgedaan, overgenomen). Meeste hulp eerst.
func (a Aggregator) CaretakerHelpBySteps(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time) ([]StepHelp, error) {
	client, location := f.args()
	rows, err := tx.Query(ctx, `
		SELECT e.activity, e.step, split_part(e.detail, ':', 1) AS soort, count(*)::int
		FROM device_events e
		WHERE e.type = 'hulp_begeleider' AND e.detail ~ '^(aanwijzing|voorgedaan|overgenomen):'
		  AND e.ts >= $1 AND e.ts < $2
		  AND ($3::uuid IS NULL OR e.client_id = $3)
		  AND ($4::uuid IS NULL OR e.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $4))
		GROUP BY 1, 2, 3`, from, to, client, location)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type key struct {
		activity string
		step     int
		hasStep  bool
	}
	index := map[key]*StepHelp{}
	var order []key
	for rows.Next() {
		var activity, kind string
		var step *int
		var n int
		if err := rows.Scan(&activity, &step, &kind, &n); err != nil {
			return nil, err
		}
		k := key{activity: activity}
		if step != nil {
			k.step, k.hasStep = *step, true
		}
		h, ok := index[k]
		if !ok {
			h = &StepHelp{Activity: activity, Step: step, ByKind: map[string]int{}}
			index[k] = h
			order = append(order, k)
		}
		h.ByKind[kind] += n
		h.Total += n
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]StepHelp, 0, len(order))
	for _, k := range order {
		out = append(out, *index[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Total != out[j].Total {
			return out[i].Total > out[j].Total
		}
		if out[i].Activity != out[j].Activity {
			return out[i].Activity < out[j].Activity
		}
		return stepVal(out[i].Step) < stepVal(out[j].Step)
	})
	return out, nil
}

func stepVal(p *int) int {
	if p == nil {
		return -1
	}
	return *p
}

// RepeatedQuestions groepeert gelijkende samenvattingen in [from, to) (hooguit de nieuwste 1000).
func (a Aggregator) RepeatedQuestions(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time) ([]RepeatedGroup, error) {
	client, location := f.args()
	rows, err := tx.Query(ctx, `
		SELECT s.started_at, s.category, s.summary
		FROM conversation_summaries s
		WHERE s.summary <> '' AND s.started_at >= $1 AND s.started_at < $2
		  AND ($3::uuid IS NULL OR s.client_id = $3)
		  AND ($4::uuid IS NULL OR s.client_id IN (SELECT c.id FROM clients c WHERE c.location_id = $4))
		ORDER BY s.started_at DESC
		LIMIT 1000`, from, to, client, location)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []SummaryItem
	for rows.Next() {
		var it SummaryItem
		if err := rows.Scan(&it.At, &it.Category, &it.Text); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return GroupSimilar(items, DefaultSimilarity, 2), nil
}

// ClientCount is één cliënt in het organisatieoverzicht.
type ClientCount struct {
	ClientID          string   `json:"client_id"`
	Code              string   `json:"code"`
	DisplayName       string   `json:"display_name"`
	HelpConversations int      `json:"help_conversations"`
	Urgent            int      `json:"urgent"`
	Previous          int      `json:"previous_help_conversations"`
	ChangePct         *float64 `json:"change_pct"`
}

// ClientCounts telt per actieve cliënt de gesprekken in [from, to) en in de periode ervoor
// (even lang). Drukste cliënten eerst. limit ≤ 0 = geen limiet.
func (a Aggregator) ClientCounts(ctx context.Context, tx pgx.Tx, f Filter, from, to time.Time, limit int) ([]ClientCount, error) {
	prevFrom := from.Add(-to.Sub(from))
	client, location := f.args()
	var lim any
	if limit > 0 {
		lim = limit
	}
	rows, err := tx.Query(ctx, `
		SELECT c.id::text, c.code, c.display_name,
		       count(s.id) FILTER (WHERE s.started_at >= $2)::int,
		       count(s.id) FILTER (WHERE s.started_at >= $2 AND s.urgent)::int,
		       count(s.id) FILTER (WHERE s.started_at < $2)::int
		FROM clients c
		LEFT JOIN conversation_summaries s ON s.client_id = c.id AND s.started_at >= $1 AND s.started_at < $3
		WHERE c.archived_at IS NULL
		  AND ($4::uuid IS NULL OR c.id = $4)
		  AND ($5::uuid IS NULL OR c.location_id = $5)
		GROUP BY c.id, c.code, c.display_name
		ORDER BY 4 DESC, c.code
		LIMIT $6`, prevFrom, from, to, client, location, lim)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ClientCount{}
	for rows.Next() {
		var c ClientCount
		if err := rows.Scan(&c.ClientID, &c.Code, &c.DisplayName, &c.HelpConversations, &c.Urgent, &c.Previous); err != nil {
			return nil, err
		}
		c.ChangePct = ChangePct(c.HelpConversations, c.Previous)
		out = append(out, c)
	}
	return out, rows.Err()
}

// clientCode geeft de code van een cliënt in de organisatie; pgx.ErrNoRows als die niet bestaat.
func clientCode(ctx context.Context, tx pgx.Tx, clientID string) (string, error) {
	var code string
	err := tx.QueryRow(ctx, `SELECT code FROM clients WHERE id = $1`, clientID).Scan(&code)
	return code, err
}
