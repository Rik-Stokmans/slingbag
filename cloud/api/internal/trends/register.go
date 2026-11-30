package trends

import (
	"context"
	"net/http"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
)

// SchedulerStartDelay is de wachttijd na het starten van de API voor de eerste ronde van de planner.
const SchedulerStartDelay = 2 * time.Minute

// Register zet de routes van dit pakket op mux en start de planner van de weekoverzichten
// (alleen met een database en niet in API_ENV=test; uit te zetten met TRENDS_SCHEDULER=uit).
//
// De planner leeft zo lang als het proces: Register krijgt geen context van main mee. Hij doet
// alleen iets na SchedulerStartDelay en daarna elk uur, en elke ronde is idempotent.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := NewService(d, nil)
	s.Routes(mux, d)
	if s.DB != nil && s.SchedulerEnabled {
		s.StartScheduler(context.Background(), SchedulerStartDelay)
	}
}
