package demodata

import (
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"
)

func (c *client) chance(p float64) bool { return c.rnd.Float64() < p }

// count geeft een geheel aantal rond rate (3,4 wordt 3 of 4, met 40% kans op 4).
func (c *client) count(rate float64) int {
	n := int(rate)
	if c.rnd.Float64() < rate-float64(n) {
		n++
	}
	return n
}

func (c *client) pick(list ...string) string { return list[c.rnd.IntN(len(list))] }

// rt kiest een tijdstip op een dag tussen twee uren (decimaal, 18.5 = 18:30).
func (g *gen) rt(c *client, day time.Time, from, to float64) time.Time {
	minutes := int(from*60) + c.rnd.IntN(int((to-from)*60)+1)
	return g.at(day, minutes/60, minutes%60)
}

// scheduled geeft het geplande tijdstip van de activiteit op een dag, met een paar minuten spreiding.
func (g *gen) scheduled(c *client, day time.Time) time.Time {
	h, _ := strconv.Atoi(c.at[:2])
	m, _ := strconv.Atoi(c.at[3:])
	return g.at(day, h, m+c.rnd.IntN(5))
}

func (g *gen) event(c *client, ts time.Time, typ, session string, step *int, detail string) {
	if ts.After(g.now) {
		return
	}
	c.seq++
	g.q(`INSERT INTO device_events (org_id, device_id, client_id, seq, ts, type, session, state, activity, step, detail)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
		g.orgID, c.deviceID, c.id, c.seq, ts, typ, session, "begeleiding", c.key, step, detail)
	g.nEvents++
}

// activity speelt één geplande activiteit na: uitnodiging, keuze, stappen (met begeleiderhulp per
// stap met kans help[stap]) en afgerond of gestopt.
func (g *gen) activity(c *client, t time.Time, pStart, pDone float64, help map[int]float64, steps int) {
	g.session++
	sid := fmt.Sprintf("s-%04x", g.session)
	g.event(c, t, "uitnodiging", sid, nil, "")
	if !c.chance(pStart) {
		g.event(c, t.Add(10*time.Minute), "uitgesteld", sid, nil, "later")
		return
	}
	t = t.Add(time.Minute)
	g.event(c, t, "keuze", sid, nil, "beginnen")
	for st := 1; st <= steps; st++ {
		t = t.Add(time.Duration(1+c.rnd.IntN(3)) * time.Minute)
		s := st
		g.event(c, t, "stap", sid, &s, "")
		if c.chance(help[st]) {
			g.event(c, t.Add(20*time.Second), "hulp_begeleider", sid, &s, c.pick("aanwijzing:app", "voorgedaan:app", "aanwijzing:app"))
		}
	}
	t = t.Add(time.Duration(1+c.rnd.IntN(3)) * time.Minute)
	if c.chance(pDone) {
		g.event(c, t, "afgerond", sid, nil, "")
	} else {
		g.event(c, t, "gestopt", sid, nil, "stop")
	}
}

// convo legt een hulpknopgesprek vast (samenvatting) en, bij een begeleidermelding, ook de hulpvraag.
func (g *gen) convo(c *client, t time.Time, category, outcome, text string, urgent bool, mis int) {
	if t.After(g.now) {
		return
	}
	turns := 2 + c.rnd.IntN(5)
	dur := 40 + c.rnd.IntN(150) + 20*mis
	c.seq++
	g.q(`INSERT INTO conversation_summaries (org_id, device_id, client_id, seq, started_at, duration_s, category, outcome, urgent, turns, misunderstandings, summary)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		g.orgID, c.deviceID, c.id, c.seq, t, dur, category, outcome, urgent, turns, mis, text)
	g.nSummaries++
	if outcome == "begeleider_ingeschakeld" || outcome == "doorverwezen_noodplan" {
		c.seq++
		reason := text
		if utf8.RuneCountInString(reason) > 200 {
			reason = string([]rune(reason)[:200])
		}
		res := "begeleider_gemeld"
		if c.chance(0.2) {
			res = "bericht_klaargezet"
		}
		g.q(`INSERT INTO help_requests (org_id, device_id, client_id, seq, requested_at, category, reason, urgent, outcome)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
			g.orgID, c.deviceID, c.id, c.seq, t.Add(90*time.Second), category, reason, urgent, res)
		g.nHelp++
	}
}

// story zet het verhaal van één cliënt klaar (zie de beschrijving van het pakket).
func (g *gen) story(c *client) {
	total := g.weeks * 7
	for n := 0; n < total; n++ {
		day := g.day(n)
		w, dow := n/7, n%7
		weekday := dow < 5
		switch c.code {
		case "C-0001": // vaker hulp in de avond
			if weekday {
				g.activity(c, g.scheduled(c, day), 0.9, 0.9, nil, 2)
			}
			rate := []float64{0.35, 0.5, 0.7, 1.0, 1.3, 1.7, 2.0, 2.3}[w]
			for i := c.count(rate); i > 0; i-- {
				t := g.rt(c, day, 18.0, 22.5)
				outcome := "opgelost"
				if c.chance(0.1 + 0.05*float64(w)) {
					outcome = "begeleider_ingeschakeld"
				}
				switch r := c.rnd.Float64(); {
				case r < 0.45:
					g.convo(c, t, "gezelschap", outcome, c.pick("Vraagt wanneer haar dochter op bezoek komt.", "Vraagt of haar dochter vandaag nog op bezoek komt."), false, c.rnd.IntN(2))
				case r < 0.8:
					g.convo(c, t, "orientatie", outcome, c.pick("Vraagt of het al bedtijd is.", "Vraagt of het nu bedtijd is."), false, c.rnd.IntN(2))
				default:
					g.convo(c, t, "begeleider", "begeleider_ingeschakeld", "Vraagt of de begeleider vanavond nog langskomt.", false, c.rnd.IntN(2))
				}
			}
			if c.chance(0.3) {
				g.convo(c, g.rt(c, day, 9, 16), "overig", "opgelost", c.pick("Vraagt waar de krant ligt.", "Vertelt over haar tuin.",
					"Wil graag een liedje horen.", "Vraagt naar het weer.", "Vraagt of de bloemen water nodig hebben.", "Vertelt over vroeger.",
					"Vraagt wat er op de radio is.", "Vraagt naar een recept voor appeltaart."), false, 0)
			}

		case "C-0002": // in het weekend vaker de tas vergeten
			if !weekday {
				pStart := []float64{0.5, 0.45, 0.45, 0.4, 0.35, 0.3, 0.3, 0.25}[w]
				g.activity(c, g.scheduled(c, day), pStart, 0.8, nil, 3)
				for i, p := range []float64{0.9, 0.45} {
					if c.chance(p) {
						outcome := "opgelost"
						if c.chance(0.3) {
							outcome = "afgebroken"
						}
						g.convo(c, g.rt(c, day, 13.5+float64(i)*0.5, 14.0+float64(i)*0.8), "praktisch", outcome, "Zoekt zijn wandeltas en weet niet waar die ligt.", false, 1)
					}
				}
			} else {
				g.activity(c, g.scheduled(c, day), 0.88, 0.85, map[int]float64{3: 0.05}, 3)
				if c.chance(0.08) {
					g.convo(c, g.rt(c, day, 9, 17), "overig", "opgelost", c.pick("Vraagt hoe het weer wordt.", "Vertelt over zijn vroegere werk."), false, 0)
				}
			}

		case "C-0003": // verbetering na de sjabloonwijziging (week 5)
			before := w < 4
			if weekday {
				pStart, pDone, help, steps := 0.92, 0.92, map[int]float64{2: 0.08}, 4
				if before {
					pStart, pDone, help, steps = 0.8, 0.45, map[int]float64{2: 0.75}, 2
				}
				g.activity(c, g.scheduled(c, day), pStart, pDone, help, steps)
				p, mis, outcome := 0.08, c.rnd.IntN(2), "opgelost"
				if before {
					p, mis = 0.5, 2+c.rnd.IntN(2)
					if c.chance(0.35) {
						outcome = "begeleider_ingeschakeld"
					}
				}
				if c.chance(p) {
					g.convo(c, g.rt(c, day, 14.5, 16.5), "activiteit", outcome,
						c.pick("Zoekt de knop van de koffiemachine.", "Weet niet welke knop van de koffiemachine ze moet indrukken."), false, mis)
				}
			}

		case "C-0004": // rustige vergelijking
			if weekday {
				g.activity(c, g.scheduled(c, day), 0.85, 0.9, nil, 2)
			}
			if c.chance(0.12) {
				g.convo(c, g.rt(c, day, 9, 18), c.pick("overig", "praktisch", "activiteit", "gezelschap"), "opgelost", c.pick(
					"Vraagt of het gaat regenen.", "Vertelt over een oude vriend.", "Vraagt waar de leesbril ligt.", "Vraagt naar een recept voor soep.",
					"Wil graag een liedje horen.", "Vraagt wat er op de radio is.", "Vraagt hoe lang het nog duurt tot de lunch.", "Vertelt over zijn tuin."), false, 0)
			}

		case "C-0005": // gezondheidsvragen de laatste twee weken
			if weekday {
				g.activity(c, g.scheduled(c, day), 0.8, 0.85, nil, 3)
			}
			if w < 6 && c.chance(0.1) {
				g.convo(c, g.rt(c, day, 9, 18), c.pick("overig", "gezelschap", "praktisch"), "opgelost",
					c.pick("Vraagt naar het weer.", "Vertelt over haar kleinkinderen.", "Vraagt waar de handschoenen liggen."), false, 0)
			}
			if (w == 6 && (dow == 0 || dow == 2 || dow == 4)) || (w == 7 && (dow == 0 || dow == 1 || dow == 3)) {
				g.convo(c, g.rt(c, day, 8, 21), "gezondheid", "begeleider_ingeschakeld", "Heeft pijn in haar heup en vraagt wat ze kan doen.", c.chance(0.4), 0)
			}

		case "C-0006": // vraagt minder vaak welke dag het is na een herinnering in de planning
			if weekday {
				g.activity(c, g.scheduled(c, day), 0.85, 0.85, nil, 3)
			}
			rate := []float64{2.0, 2.0, 2.2, 1.8, 0.5, 0.25, 0.15, 0.1}[w]
			for i := c.count(rate); i > 0; i-- {
				g.convo(c, g.rt(c, day, 7.5, 11.5), "orientatie", "opgelost", c.pick("Vraagt welke dag het is.", "Vraagt welke dag het vandaag is."), false, 0)
			}
		}
	}
}
