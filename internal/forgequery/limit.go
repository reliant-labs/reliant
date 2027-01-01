package forgequery

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// The per-caller bounds: one query at a time, and queriesBurst at once
// refilled at one every queryEvery.
const (
	queryEvery   = 2 * time.Second
	queriesBurst = 10
)

// callers holds each caller's slot and budget. Only an allowed caller gets an
// entry, so it grows with the identities RBAC lets in and the people a control
// plane names, not with what a stranger sends.
type callers struct {
	mu sync.Mutex
	m  map[string]*callerState
}

type callerState struct {
	limiter *rate.Limiter
	busy    bool
}

// admit takes key's slot. When it is refused, reason is "query_in_flight" or
// "rate_limited" with the wait; otherwise release returns the slot.
func (c *callers) admit(key string, now time.Time) (release func(), wait time.Duration, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*callerState{}
	}
	s := c.m[key]
	if s == nil {
		s = &callerState{limiter: rate.NewLimiter(rate.Every(queryEvery), queriesBurst)}
		c.m[key] = s
	}
	if s.busy {
		return nil, time.Second, "query_in_flight"
	}
	res := s.limiter.ReserveN(now, 1)
	if d := res.DelayFrom(now); d > 0 {
		res.CancelAt(now)
		return nil, d, "rate_limited"
	}
	s.busy = true
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		s.busy = false
	}, 0, ""
}
