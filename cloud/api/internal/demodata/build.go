package demodata

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/jackc/pgx/v5"
)

// Het aantal weken historie: de volle weken vóór de huidige week plus de huidige week.
const defaultWeeks = 8

// gen bouwt de rijen op. Alles gaat in batches naar één transactie.
type gen struct {
	orgID, adminID string
	now            time.Time
	loc            *time.Location
	start          time.Time // maandag 00:00 (lokaal) van de eerste week
	weeks          int
	clients        []*client
	batch          *pgx.Batch

	tmpl map[string]*template // op slug

	nEvents, nSummaries, nHelp int
	session                    int
}

type template struct {
	id       string
	v1, v2   string // id van versie 1 en (voor koffie) 2
	changeAt time.Time
}

// client is een verzonnen cliënt met zijn apparaat en de gegevens voor het verhaal.
type client struct {
	code, name, tmpl, key, at string
	days                      []int16
	caretaker                 string
	pinV2                     bool

	id, deviceID string
	rnd          *rand.Rand
	seq          int64
}

func newGen(orgID, adminID string, opt Options) *gen {
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		loc = time.UTC
	}
	now := opt.Now.In(loc)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	monday := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	g := &gen{orgID: orgID, adminID: adminID, now: now, loc: loc, weeks: defaultWeeks, tmpl: map[string]*template{}}
	g.start = monday.AddDate(0, 0, -7*(g.weeks-1))
	weekdays := []int16{1, 2, 3, 4, 5}
	all := []int16{1, 2, 3, 4, 5, 6, 7}
	g.clients = []*client{
		{code: "C-0001", name: "Mevrouw Jansen", tmpl: "koffie", key: "koffie", at: "10:30", days: weekdays, caretaker: "Anouk"},
		{code: "C-0002", name: "Meneer Pieters", tmpl: "wandelen", key: "wandelen", at: "14:00", days: all, caretaker: "Daan"},
		{code: "C-0003", name: "Mevrouw De Vries", tmpl: "koffie", key: "koffie", at: "15:00", days: weekdays, caretaker: "Anouk", pinV2: true},
		{code: "C-0004", name: "Meneer Bakker", tmpl: "koffie", key: "koffie", at: "09:30", days: weekdays, caretaker: "Daan"},
		{code: "C-0005", name: "Mevrouw Smit", tmpl: "wandelen", key: "wandelen", at: "11:00", days: weekdays, caretaker: "Eva"},
		{code: "C-0006", name: "Meneer Visser", tmpl: "wandelen", key: "wandelen", at: "15:30", days: weekdays, caretaker: "Eva"},
	}
	for i, c := range g.clients {
		sum := sha256.Sum256([]byte(fmt.Sprintf("slingbag-demo-seed/%d/%s", i, c.code)))
		c.rnd = rand.New(rand.NewPCG(binary.LittleEndian.Uint64(sum[:8]), binary.LittleEndian.Uint64(sum[8:16])))
		for range 50 {
			c.rnd.Float64() // inlopen
		}
	}
	return g
}

// at maakt een lokaal tijdstip op dag (een datum uit g.start + n dagen).
func (g *gen) at(day time.Time, hour, min int) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), hour, min, 0, 0, g.loc)
}

// day geeft dag n (0 = de eerste maandag) als lokale middernacht.
func (g *gen) day(n int) time.Time { return g.start.AddDate(0, 0, n) }

// mondayDate geeft maandag van week k als UTC-middernacht-kalenderdatum (zoals de trends rekenen).
func (g *gen) mondayDate(k int) time.Time {
	d := g.start.AddDate(0, 0, 7*k)
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
}

func (g *gen) q(sql string, args ...any) { g.batch.Queue(sql, args...) }

func (g *gen) flush(ctx context.Context, tx pgx.Tx) error {
	if g.batch.Len() == 0 {
		return nil
	}
	br := tx.SendBatch(ctx, g.batch)
	for i := 0; i < g.batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("invoegen (opdracht %d): %w", i, err)
		}
	}
	g.batch = &pgx.Batch{}
	return br.Close()
}

func stepsContent(naam, uitnodiging string, steps [][2]string, afsluiting string) []byte {
	type step struct {
		Tekst  string  `json:"tekst"`
		Opname *string `json:"opname"`
		Kort   string  `json:"kort,omitempty"`
	}
	type tekst struct {
		Tekst  string  `json:"tekst"`
		Opname *string `json:"opname"`
	}
	c := struct {
		Naam        string `json:"naam"`
		Uitnodiging tekst  `json:"uitnodiging"`
		Stappen     []step `json:"stappen"`
		Afsluiting  tekst  `json:"afsluiting"`
	}{Naam: naam, Uitnodiging: tekst{Tekst: uitnodiging}, Afsluiting: tekst{Tekst: afsluiting}}
	for _, s := range steps {
		c.Stappen = append(c.Stappen, step{Tekst: s[0], Kort: s[1]})
	}
	b, _ := json.Marshal(c)
	return b
}

// build maakt alle rijen: locatie, sjablonen, cliënten, apparaten en de historie.
func (g *gen) build(ctx context.Context, tx pgx.Tx) error {
	g.batch = &pgx.Batch{}
	var locationID string
	if err := tx.QueryRow(ctx, `INSERT INTO locations (org_id, name, address) VALUES ($1, 'De Linde', 'Lindelaan 12, Voorbeeldstad') RETURNING id::text`,
		g.orgID).Scan(&locationID); err != nil {
		return err
	}

	// Sjablonen. "Koffie zetten" krijgt in week 5 (maandag 09:00) een tweede versie met kortere stappen.
	changeAt := g.at(g.day(7*4), 9, 0)
	mk := func(slug, title, category string, versions []struct {
		content []byte
		note    string
		at      time.Time
	}) error {
		t := &template{}
		if err := tx.QueryRow(ctx, `INSERT INTO activity_templates (org_id, slug, title, category, latest_version, created_by, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $7) RETURNING id::text`,
			g.orgID, slug, title, category, len(versions), g.adminID, versions[0].at).Scan(&t.id); err != nil {
			return err
		}
		ids := make([]string, len(versions))
		for i, v := range versions {
			if err := tx.QueryRow(ctx, `INSERT INTO template_versions (org_id, template_id, version, content, change_note, created_by, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id::text`,
				g.orgID, t.id, i+1, v.content, v.note, g.adminID, v.at).Scan(&ids[i]); err != nil {
				return err
			}
		}
		t.v1 = ids[0]
		if len(ids) > 1 {
			t.v2, t.changeAt = ids[1], versions[1].at
		}
		g.tmpl[slug] = t
		return nil
	}
	type ver = struct {
		content []byte
		note    string
		at      time.Time
	}
	first := g.at(g.start, 8, 0).AddDate(0, 0, -10)
	if err := mk("koffie", "Koffie zetten", "huishouden", []ver{
		{stepsContent("Koffie zetten", "Zullen we samen koffie zetten?", [][2]string{
			{"Pak een kopje uit de kast.", "Pak een kopje."},
			{"Zet het kopje onder de machine, druk op de groene knop en wacht tot het lampje stopt.", "Druk op de knop."},
		}, "Goed gedaan, geniet van je koffie."), "Eerste versie", first},
		{stepsContent("Koffie zetten", "Zullen we samen koffie zetten?", [][2]string{
			{"Pak een kopje uit de kast.", "Pak een kopje."},
			{"Zet het kopje onder de machine.", "Kopje onder de machine."},
			{"Druk op de groene knop.", "Druk op de groene knop."},
			{"Wacht tot het lampje stopt en pak je koffie.", "Wacht even."},
		}, "Goed gedaan, geniet van je koffie."), "Stap 2 opgesplitst in drie korte stappen", changeAt},
	}); err != nil {
		return err
	}
	if err := mk("wandelen", "Een stukje wandelen", "bewegen", []ver{
		{stepsContent("Een stukje wandelen", "Zin om even een stukje te wandelen?", [][2]string{
			{"Trek je jas en je schoenen aan.", "Jas en schoenen."},
			{"Pak je tas van de kapstok.", "Pak je tas."},
			{"Loop samen een rondje door de tuin.", ""},
		}, "Fijn dat je even naar buiten bent geweest."), "Eerste versie", first},
	}); err != nil {
		return err
	}

	for _, c := range g.clients {
		if err := g.insertClient(ctx, tx, c, locationID); err != nil {
			return err
		}
	}
	if err := g.flush(ctx, tx); err != nil {
		return err
	}
	for _, c := range g.clients {
		g.story(c)
	}
	return g.flush(ctx, tx)
}

func (g *gen) insertClient(ctx context.Context, tx pgx.Tx, c *client, locationID string) error {
	helpProfile, _ := json.Marshal(map[string]string{"aanspreekvorm": "u"})
	caretaker, _ := json.Marshal(map[string]string{"naam": c.caretaker, "relatie": "begeleider"})
	if err := tx.QueryRow(ctx, `INSERT INTO clients (org_id, location_id, code, display_name, language, volume, help_profile, caretaker, created_at)
		VALUES ($1, $2, $3, $4, 'nl', 60, $5, $6, $7) RETURNING id::text`,
		g.orgID, locationID, c.code, c.name, helpProfile, caretaker, g.start.AddDate(0, 0, -9)).Scan(&c.id); err != nil {
		return err
	}
	var profileID string
	if err := tx.QueryRow(ctx, `INSERT INTO profiles (org_id, client_id, key, name, speech_rate, answer_wait_s, button_explanation, short_steps, speech_pause_s)
		VALUES ($1, $2, 'rustig', 'Rustig', 0.9, 90, true, true, 2.0) RETURNING id::text`, g.orgID, c.id).Scan(&profileID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE clients SET active_profile_id = $2 WHERE id = $1`, c.id, profileID); err != nil {
		return err
	}
	t := g.tmpl[c.tmpl]
	version := t.v1
	if c.pinV2 && t.v2 != "" {
		version = t.v2
	}
	var activityID string
	if err := tx.QueryRow(ctx, `INSERT INTO client_activities (org_id, client_id, template_id, template_version_id, key)
		VALUES ($1, $2, $3, $4, $5) RETURNING id::text`, g.orgID, c.id, t.id, version, c.key).Scan(&activityID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO schedules (org_id, client_id, client_activity_id, key, time_of_day, days)
		VALUES ($1, $2, $3, $4, $5, $6)`, g.orgID, c.id, activityID, c.key+"-dagelijks", c.at, c.days); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte("slingbag-demo-device/" + c.code))
	status, _ := json.Marshal(map[string]any{"t": "status", "toestand": "wacht", "profiel": "rustig", "volume": 60, "lamp": "aan",
		"speaker_verbonden": true, "software": "0.6.0", "settings_version": 1, "waarschuwingen": []string{}})
	seen := g.now.Add(-time.Duration(2+c.rnd.IntN(8)) * time.Minute)
	return tx.QueryRow(ctx, `INSERT INTO devices (org_id, client_id, name, public_key, key_fingerprint, device_info, software_version,
			last_status, last_seen_at, last_seen_via, settings_version, applied_version, paired_at)
		VALUES ($1, $2, $3, $4, $5, '{"model": "demo"}', '0.6.0', $6, $7, 'direct', 1, 1, $8) RETURNING id::text`,
		g.orgID, c.id, "Slingbag "+c.name[len(c.name)-lastWordLen(c.name):], sum[:], hex.EncodeToString(sum[:8]), status, seen,
		g.start.AddDate(0, 0, -8)).Scan(&c.deviceID)
}

func lastWordLen(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ' ' {
			return len(s) - i - 1
		}
	}
	return len(s)
}
