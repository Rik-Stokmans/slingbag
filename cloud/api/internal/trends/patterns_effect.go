package trends

import (
	"time"
)

// ComputeEffect vergelijkt de periode van windowDays vóór doneAt met de tijd erna (hooguit even
// lang, tot now). Change vergelijkt het aantal per dag; korter dan EffectMinDays is te_vroeg.
func ComputeEffect(items []PatternItem, category string, keywords []string, doneAt time.Time, windowDays int, now time.Time) SuggestionEffect {
	e := SuggestionEffect{DoneAt: doneAt, PeriodDays: windowDays}
	end := doneAt.AddDate(0, 0, windowDays)
	if now.Before(end) {
		end = now
	}
	if end.After(doneAt) {
		e.AfterDays = int(end.Sub(doneAt) / (24 * time.Hour))
	}
	e.Before = CountOccurrences(items, category, keywords, doneAt.AddDate(0, 0, -windowDays), doneAt)
	e.After = CountOccurrences(items, category, keywords, doneAt, end)
	switch {
	case e.AfterDays < EffectMinDays:
		e.Change = "te_vroeg"
	case e.After*windowDays < e.Before*e.AfterDays:
		e.Change = "minder"
	case e.After*windowDays > e.Before*e.AfterDays:
		e.Change = "meer"
	default:
		e.Change = "gelijk"
	}
	return e
}
