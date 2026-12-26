package auth

import (
	"math"
	"sync"
	"time"
)

const (
	maxRateLimiterEntries = 4096
	rateLimitWindow       = time.Minute
)

type rateBucket struct {
	tokens     float64
	maxPerMin  int
	lastRefill time.Time
}

// MutationRateLimiter enforces per-principal token-bucket mutation limits.
// It is zero-value safe, bounded to 4096 entries, and uses no goroutines.
type MutationRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

// Allow consumes cost tokens from principalID's 1-minute bucket.
// It returns true, 0 when maxPerMinute <= 0 and treats cost < 1 as 1.
func (l *MutationRateLimiter) Allow(principalID string, maxPerMinute, cost int, now time.Time) (bool, time.Duration) {
	if maxPerMinute <= 0 {
		return true, 0
	}
	if cost < 1 {
		cost = 1
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	capFloat := float64(maxPerMinute)
	if float64(cost) > capFloat {
		return false, rateLimitWindow
	}
	refillPerSec := capFloat / rateLimitWindow.Seconds()

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]*rateBucket)
	}
	b, ok := l.buckets[principalID]
	if !ok {
		if len(l.buckets) >= maxRateLimiterEntries {
			l.evictLocked(now)
		}
		b = &rateBucket{tokens: capFloat, maxPerMin: maxPerMinute, lastRefill: now}
		l.buckets[principalID] = b
	} else {
		if elapsed := now.Sub(b.lastRefill); elapsed > 0 {
			b.tokens = math.Min(capFloat, b.tokens+elapsed.Seconds()*refillPerSec)
			b.lastRefill = now
		}
		if b.maxPerMin != maxPerMinute {
			b.maxPerMin = maxPerMinute
			if b.tokens > capFloat {
				b.tokens = capFloat
			}
		}
	}

	need := float64(cost)
	if b.tokens+1e-9 < need {
		waitSec := (need - b.tokens) / refillPerSec
		wait := time.Duration(math.Ceil(waitSec * float64(time.Second)))
		if wait < time.Second {
			wait = time.Second
		}
		return false, wait
	}
	b.tokens -= need
	if b.tokens < 0 {
		b.tokens = 0
	}
	return true, 0
}

func (l *MutationRateLimiter) evictLocked(now time.Time) {
	var oldestKey string
	var oldestTime time.Time
	for k, b := range l.buckets {
		if now.Sub(b.lastRefill) >= rateLimitWindow {
			delete(l.buckets, k)
			continue
		}
		if oldestKey == "" || b.lastRefill.Before(oldestTime) {
			oldestKey = k
			oldestTime = b.lastRefill
		}
	}
	if len(l.buckets) >= maxRateLimiterEntries && oldestKey != "" {
		delete(l.buckets, oldestKey)
	}
}
