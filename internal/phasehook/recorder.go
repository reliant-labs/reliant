package phasehook

import (
	"context"
	"sync"
)

// Recorder is a Starter that keeps every span it opened, flat, for a test
// that asserts which phases a package timed. Arm a context with
// With(ctx, rec.Start).
type Recorder struct {
	mu    sync.Mutex
	spans []*Recorded
}

// Recorded is one span a Recorder kept.
type Recorded struct {
	Name     string
	TargetOf string
	Counters map[string]int64
	Ended    bool
	Err      error
}

// Start is the Recorder's Starter.
func (r *Recorder) Start(ctx context.Context, name string) (context.Context, *Span) {
	rec := &Recorded{Name: name, Counters: map[string]int64{}}
	r.mu.Lock()
	r.spans = append(r.spans, rec)
	r.mu.Unlock()
	return ctx, NewSpan(Hooks{
		Add: func(counter string, n int64) {
			r.mu.Lock()
			defer r.mu.Unlock()
			rec.Counters[counter] += n
		},
		Target: func(name string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			rec.TargetOf = name
		},
		End: func(err error) {
			r.mu.Lock()
			defer r.mu.Unlock()
			rec.Ended, rec.Err = true, err
		},
	})
}

// Spans is a copy of what was recorded, in the order the spans opened.
func (r *Recorder) Spans() []Recorded {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Recorded, 0, len(r.spans))
	for _, s := range r.spans {
		c := *s
		c.Counters = make(map[string]int64, len(s.Counters))
		for k, v := range s.Counters {
			c.Counters[k] = v
		}
		out = append(out, c)
	}
	return out
}
