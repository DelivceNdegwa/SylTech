package api

// Rate limits in memory: one process answers every request, so a map and a mutex do what Redis did, without a
// network round trip. Fixed windows; expired entries are swept once a minute.

import (
	"sync"
	"time"
)

type window struct {
	count int
	until time.Time
}

type limiter struct {
	mu    sync.Mutex
	hits  map[string]*window
	swept time.Time
}

func newLimiter() *limiter { return &limiter{hits: map[string]*window{}} }

// allow counts one attempt and says whether it's within limit per window.
func (l *limiter) allow(key string, limit int, per time.Duration) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.swept) > time.Minute {
		for k, w := range l.hits {
			if now.After(w.until) {
				delete(l.hits, k)
			}
		}
		l.swept = now
	}
	w := l.hits[key]
	if w == nil || now.After(w.until) {
		w = &window{until: now.Add(per)}
		l.hits[key] = w
	}
	w.count++
	return w.count <= limit
}

// limit fails with 429 past the limit (same body as before: how long to wait).
func (r *Request) limit(scope, ident string, n int, per time.Duration) error {
	if r.srv.limits.allow(scope+":"+ident, n, per) {
		return nil
	}
	return Fail(429, "rate_limited", "Too many attempts. Please wait a moment and try again.").
		With(map[string]any{"retry_after_seconds": int(per.Seconds())})
}
