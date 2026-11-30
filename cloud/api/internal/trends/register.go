package trends

import (
	"context"
	"net/http"
	stdsync "sync"
	"time"

	"github.com/Rik-Stokmans/slingbag/cloud/api/internal/platform/app"
)

// SchedulerStartDelay is de wachttijd na het starten van de API voor de eerste ronde van de planner.
const SchedulerStartDelay = 2 * time.Minute

// Register zet de routes van dit pakket op mux en start de planner van de weekoverzichten
// (alleen met een database en niet in API_ENV=test; uit te zetten met TRENDS_SCHEDULER=uit).
//
// De planner doet alleen iets na SchedulerStartDelay en daarna elk uur, en elke ronde is
// idempotent. Release stopt hem bij het netjes afsluiten.
func Register(mux *http.ServeMux, d *app.Deps) {
	s := NewService(d, nil)
	s.Routes(mux, d)
	if s.DB != nil && s.SchedulerEnabled {
		ctx, cancel := context.WithCancel(context.Background())
		schedulersMu.Lock()
		if old := schedulers[d]; old != nil {
			old()
		}
		schedulers[d] = cancel
		schedulersMu.Unlock()
		s.StartScheduler(ctx, SchedulerStartDelay)
	}
}

var (
	schedulersMu stdsync.Mutex
	schedulers   = map[*app.Deps]context.CancelFunc{}
)

// Release stopt de planner die bij d hoort (bij het afsluiten van de API en in tests).
func Release(d *app.Deps) {
	schedulersMu.Lock()
	cancel := schedulers[d]
	delete(schedulers, d)
	schedulersMu.Unlock()
	if cancel != nil {
		cancel()
	}
}
