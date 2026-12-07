package devices

import (
	"net"
	"net/http"
	"strings"
	stdsync "sync"
	"time"
)

// limiter is een eenvoudige token bucket per sleutel (IP-adres), in het geheugen van deze
// instantie. Genoeg om het raden van koppelcodes onaantrekkelijk te maken: met 8 tekens uit
// 32 zijn er 2^40 codes, en een code is maar 15 minuten geldig.
type limiter struct {
	mu      stdsync.Mutex
	rate    float64 // tokens per seconde
	burst   float64
	buckets map[string]*bucket
	now     func() time.Time
	lastGC  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(perMinute, burst int, now func() time.Time) *limiter {
	if now == nil {
		now = time.Now
	}
	return &limiter{rate: float64(perMinute) / 60, burst: float64(burst), buckets: map[string]*bucket{}, now: now}
}

// allow meldt of er nog een poging over is; anders ook hoeveel seconden tot de volgende.
func (l *limiter) allow(key string) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastGC) > 10*time.Minute {
		for k, b := range l.buckets {
			if now.Sub(b.last) > 30*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastGC = now
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := int((1-b.tokens)/l.rate) + 1
	return false, wait
}

// clientIP geeft het IP-adres van de aanvrager. Achter een proxy (bijvoorbeeld Azure Container
// Apps) is RemoteAddr de proxy; zet dan TRUST_PROXY_HEADERS=1 om X-Forwarded-For te gebruiken.
//
// Alleen de rechterkant van X-Forwarded-For is te vertrouwen: elke vertrouwde proxy voegt het
// adres waar hij het verzoek van kreeg achteraan toe, en alles links daarvan kan de aanvrager
// zelf hebben meegestuurd. Met hops vertrouwde proxy's (TRUSTED_PROXY_HOPS, standaard 1) is de
// aanvrager dus de hops-de waarde van rechts. Staan er minder waarden dan hops, dan geldt de
// meest linkse (die is dan ook door een vertrouwde proxy gezet).
func clientIP(r *http.Request, trustProxy bool, hops int) string {
	if trustProxy {
		if hops < 1 {
			hops = 1
		}
		var entries []string
		for _, h := range r.Header.Values("X-Forwarded-For") {
			for _, part := range strings.Split(h, ",") {
				if p := strings.TrimSpace(part); p != "" {
					entries = append(entries, p)
				}
			}
		}
		if len(entries) > 0 {
			i := max(len(entries)-hops, 0)
			if ip := net.ParseIP(entries[i]); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
