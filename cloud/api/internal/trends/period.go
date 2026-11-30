package trends

import (
	"time"
	_ "time/tzdata" // tijdzones ook in een container zonder zoneinfo
)

// DateFormat is de notatie van een datum (JJJJ-MM-DD).
const DateFormat = "2006-01-02"

// MaxRange is de langste periode voor één aggregaat.
const MaxRange = 400 * 24 * time.Hour

// dateOf geeft de kalenderdatum van t in loc als middernacht UTC (handig rekenen met dagen).
func dateOf(t time.Time, loc *time.Location) time.Time {
	y, m, d := t.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// startOfDay geeft middernacht van datum day (UTC-middernacht) in loc.
func startOfDay(day time.Time, loc *time.Location) time.Time {
	y, m, d := day.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc)
}

// mondayOf geeft de maandag van de week van datum day.
func mondayOf(day time.Time) time.Time {
	offset := (int(day.Weekday()) + 6) % 7 // maandag = 0
	return day.AddDate(0, 0, -offset)
}

// isoWeekday geeft 0 voor maandag … 6 voor zondag.
func isoWeekday(day time.Time) int { return (int(day.Weekday()) + 6) % 7 }

// weekRange geeft [maandag 00:00, volgende maandag 00:00) in loc voor de week die op monday begint.
func weekRange(monday time.Time, loc *time.Location) (time.Time, time.Time) {
	return startOfDay(monday, loc), startOfDay(monday.AddDate(0, 0, 7), loc)
}

// parseDate leest JJJJ-MM-DD als UTC-middernacht.
func parseDate(s string) (time.Time, error) { return time.Parse(DateFormat, s) }

// Weekdagen en dagdelen in gewone taal.
var weekdays = []string{"maandag", "dinsdag", "woensdag", "donderdag", "vrijdag", "zaterdag", "zondag"}

// dayPart deelt een uur in: nacht 0–6, ochtend 6–12, middag 12–18, avond 18–24.
func dayPart(hour int) string {
	switch {
	case hour < 6:
		return "nacht"
	case hour < 12:
		return "ochtend"
	case hour < 18:
		return "middag"
	default:
		return "avond"
	}
}

var dayParts = []string{"nacht", "ochtend", "middag", "avond"}
