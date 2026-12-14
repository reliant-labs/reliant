package cli

import (
	"encoding/json"
	"os"
	"time"
)

// THE HAND-OFF'S SPAN. A project that pins another forge has its command run
// by that forge (forge_pin_delegate.go): this process finds, downloads or
// builds it, then execs it. That can take minutes, and it happens before the
// deploy that runs in the delegate has started its record, so the forge that
// handed off says how long it took in the delegate's environment, and the
// delegate's deploy record opens with it as its first span. A delegate that
// predates this ignores the variable.

// handoffTimingEnv carries one handoffTiming, as JSON, to the delegate.
const handoffTimingEnv = "FORGE_HANDOFF_TIMING"

// handoffTiming is how the forge that handed off obtained the delegate.
type handoffTiming struct {
	Started time.Time     `json:"started"`
	Took    time.Duration `json:"took_ns"`
	// Kind is forgedelegate.Result.Kind: tools, cache, downloaded or built.
	Kind string `json:"kind,omitempty"`
	// Want is the forge the project asked for ("forge_version v1.29.1").
	Want string `json:"want,omitempty"`
}

// env is t encoded for handoffTimingEnv, "" when nothing was timed.
func (t handoffTiming) env() string {
	if t.Started.IsZero() {
		return ""
	}
	b, err := json.Marshal(t)
	if err != nil {
		return ""
	}
	return string(b)
}

// importHandoffSpan records the hand-off that started this process, when
// there was one, as a span of t, and clears the variable so a forge this
// process runs does not record it again.
func importHandoffSpan(t *upTimings) {
	raw := os.Getenv(handoffTimingEnv)
	if raw == "" {
		return
	}
	_ = os.Unsetenv(handoffTimingEnv)
	var h handoffTiming
	if json.Unmarshal([]byte(raw), &h) != nil || h.Started.IsZero() || h.Took < 0 {
		return
	}
	// The run's clock starts now, after the exec: the hand-off moves the
	// origin back so the span sits before everything else.
	t.mu.Lock()
	if h.Started.Before(t.origin) {
		t.origin = h.Started
	}
	t.mu.Unlock()
	t.record(nil, "forge-handoff", h.Started, h.Started.Add(h.Took), "", nil)
	t.mu.Lock()
	if n := len(t.spans); n > 0 {
		s := t.spans[n-1]
		s.named, s.target = false, h.Want
		if h.Kind != "" {
			s.target += " (" + h.Kind + ")"
		}
	}
	t.mu.Unlock()
}
