package devices

import (
	"net/http"
	"time"
)

// Testtoegang tot interne hulpmiddelen.

type LimiterForTest struct{ l *limiter }

func NewLimiterForTest(perMinute int, now func() time.Time) LimiterForTest {
	return LimiterForTest{newLimiter(perMinute, perMinute, now)}
}

func (l LimiterForTest) Allow(key string) (bool, int) { return l.l.allow(key) }

func ClientIPForTest(r *http.Request, trustProxy bool, hops int) string {
	return clientIP(r, trustProxy, hops)
}
