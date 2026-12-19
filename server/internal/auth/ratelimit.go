package auth

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// LoginLimiter is an in-memory token bucket per key (IP and username are
// tracked separately, so one attacker can't lock out a user from other IPs
// forever, and one IP can't spray many usernames).
type LoginLimiter struct {
	mu      sync.Mutex
	limit   rate.Limit
	burst   int
	buckets map[string]*bucket
}

type bucket struct {
	lim  *rate.Limiter
	seen time.Time
}

func NewLoginLimiter(perMinute int) *LoginLimiter {
	return &LoginLimiter{
		limit:   rate.Limit(float64(perMinute) / 60),
		burst:   perMinute,
		buckets: map[string]*bucket{},
	}
}

// Allow consumes one token from both the IP bucket and the username bucket.
func (l *LoginLimiter) Allow(ip, username string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	// Opportunistic cleanup keeps the map from growing without bound.
	if len(l.buckets) > 1000 {
		for k, b := range l.buckets {
			if now.Sub(b.seen) > 10*time.Minute {
				delete(l.buckets, k)
			}
		}
	}
	okIP := l.get("ip:"+ip, now).AllowN(now, 1)
	okUser := l.get("user:"+username, now).AllowN(now, 1)
	return okIP && okUser
}

func (l *LoginLimiter) get(key string, now time.Time) *rate.Limiter {
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{lim: rate.NewLimiter(l.limit, l.burst)}
		l.buckets[key] = b
	}
	b.seen = now
	return b.lim
}
