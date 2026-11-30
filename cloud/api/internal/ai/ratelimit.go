package ai

import (
	"math"
	"sync"
	"time"
)

// Limiter is een token bucket per sleutel (bijvoorbeeld per apparaat of per medewerker).
// Hij staat in het geheugen van één API-instantie: met meer instanties geldt de limiet per
// instantie. Dat is genoeg om een op hol geslagen apparaat af te remmen.
type Limiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per seconde
	burst   float64
	now     func() time.Time
	buckets map[string]*bucket
	lastGC  time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// NewLimiter maakt een limiter met perMinute verzoeken per minuut en een buffer van burst.
// now nil = time.Now.
func NewLimiter(perMinute, burst int, now func() time.Time) *Limiter {
	if now == nil {
		now = time.Now
	}
	if perMinute < 1 {
		perMinute = 1
	}
	if burst < 1 {
		burst = 1
	}
	return &Limiter{rate: float64(perMinute) / 60, burst: float64(burst), now: now, buckets: map[string]*bucket{}}
}

// NewLimiterPerHour is NewLimiter voor lage aantallen, zoals vragen per uur.
func NewLimiterPerHour(perHour, burst int, now func() time.Time) *Limiter {
	l := NewLimiter(1, burst, now)
	if perHour < 1 {
		perHour = 1
	}
	l.rate = float64(perHour) / 3600
	return l
}

// Allow neemt een token voor key. Lukt dat niet, dan geeft hij false en de wachttijd tot het
// volgende token.
func (l *Limiter) Allow(key string) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.gc(now)
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	return false, wait
}

// gc ruimt volle buckets op die lang niet gebruikt zijn, zodat het geheugen niet groeit.
func (l *Limiter) gc(now time.Time) {
	if now.Sub(l.lastGC) < 10*time.Minute {
		return
	}
	l.lastGC = now
	full := time.Duration(l.burst / l.rate * float64(time.Second))
	for k, b := range l.buckets {
		if now.Sub(b.last) > full {
			delete(l.buckets, k)
		}
	}
}
