package trends

import (
	"time"
)

// NewPatternDays: zo lang na het ontdekken heet een patroon "nieuw".
const NewPatternDays = 7

// EffectMinDays: zo veel dagen na "gedaan" is een vergelijking zinvol.
const EffectMinDays = 3

// Pattern is een patroon zoals de API het teruggeeft.
type Pattern struct {
	ID              string         `json:"id"`
	ClientID        string         `json:"client_id"`
	ClientCode      string         `json:"client_code"`
	ClientName      *string        `json:"client_name,omitempty"`
	Category        string         `json:"category"`
	Label           string         `json:"label"`
	Keywords        []string       `json:"keywords"`
	Occurrences     int            `json:"occurrences"`
	RecentCount     int            `json:"recent_count"`
	PreviousCount   int            `json:"previous_count"`
	Trend           string         `json:"trend"`
	Status          string         `json:"status"`
	IsNew           bool           `json:"is_new"`
	FirstSeenAt     time.Time      `json:"first_seen_at"`
	LastSeenAt      time.Time      `json:"last_seen_at"`
	DetectedAt      time.Time      `json:"detected_at"`
	AnalysedAt      time.Time      `json:"analysed_at"`
	Examples        []string       `json:"examples"`
	Sources         map[string]int `json:"sources"`
	WindowDays      int            `json:"window_days"`
	MinCount        int            `json:"min_count"`
	SuggestionState string         `json:"suggestion_state"`
	Suggestions     []Suggestion   `json:"suggestions"`

	stems []string
}

// Suggestion is een suggestie bij een patroon.
type Suggestion struct {
	ID        string            `json:"id"`
	PatternID string            `json:"pattern_id"`
	Kind      string            `json:"kind"`
	Text      string            `json:"text"`
	Source    string            `json:"source"`
	Status    string            `json:"status"`
	Note      *string           `json:"note"`
	DoneAt    *time.Time        `json:"done_at"`
	ActedBy   *string           `json:"acted_by"`
	ActedAt   *time.Time        `json:"acted_at"`
	CreatedAt time.Time         `json:"created_at"`
	Effect    *SuggestionEffect `json:"effect,omitempty"`
}

// SuggestionEffect vergelijkt hoe vaak het patroon voorkwam vóór en na "gedaan".
type SuggestionEffect struct {
	DoneAt     time.Time `json:"done_at"`
	PeriodDays int       `json:"period_days"` // lengte van de periode ervoor (het venster)
	Before     int       `json:"before"`      // keren in de periode vóór gedaan
	AfterDays  int       `json:"after_days"`  // dagen sinds gedaan (hooguit PeriodDays)
	After      int       `json:"after"`       // keren sinds gedaan
	Change     string    `json:"change"`      // minder, meer, gelijk of te_vroeg
}

// AnalysisResult is het resultaat van een analyse.
type AnalysisResult struct {
	Clients        int  `json:"analysed_clients"`
	New            int  `json:"new_patterns"`
	Updated        int  `json:"updated_patterns"`
	Decreased      int  `json:"decreased_patterns"`
	Suggestions    int  `json:"suggestions_created"`
	Pending        int  `json:"pending_suggestions"`
	BudgetExceeded bool `json:"budget_exceeded"`
}
