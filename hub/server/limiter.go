package server

import (
	"sync"
	"time"
)

// limiter allows at most burst events per key in each window. It bounds how
// fast one IP can make the hub do handshake work.
type limiter struct {
	burst  int
	window time.Duration
	now    func() time.Time

	mu        sync.Mutex
	seen      map[string]*bucket
	lastPrune time.Time
}

type bucket struct {
	start time.Time
	count int
}

func newLimiter(burst int, window time.Duration, now func() time.Time) *limiter {
	return &limiter{burst: burst, window: window, now: now, seen: map[string]*bucket{}, lastPrune: now()}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.lastPrune) >= l.window {
		for k, b := range l.seen {
			if now.Sub(b.start) >= l.window {
				delete(l.seen, k)
			}
		}
		l.lastPrune = now
	}
	b := l.seen[key]
	if b == nil || now.Sub(b.start) >= l.window {
		b = &bucket{start: now}
		l.seen[key] = b
	}
	b.count++
	return b.count <= l.burst
}
