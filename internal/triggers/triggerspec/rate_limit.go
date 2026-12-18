// Copyright (c) 2025 Reliant Labs
package triggerspec

import (
	"fmt"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// An event-driven trigger may declare a rate_limit: at most `runs` runs per
// activation in any sliding window of `per`. It is storm control for a source
// that can fire far faster than anyone wants runs (an alert flapping, a busy
// repository), where `concurrency:` only caps the runs in flight at once.
//
//	rate_limit: {runs: 6, per: 1h}
//
// A firing over it is recorded skipped ("rate_limited: ...") and launches
// nothing.

const (
	// MaxRateLimitRuns bounds rate_limit.runs: a cap above it is no cap.
	MaxRateLimitRuns = 1000
	// MinRateLimitWindow and MaxRateLimitWindow bound rate_limit.per.
	MinRateLimitWindow = time.Minute
	MaxRateLimitWindow = 7 * 24 * time.Hour
)

// RateLimit is a parsed rate_limit.
type RateLimit struct {
	Runs int
	Per  time.Duration
}

// RateLimitError reports a rate_limit that cannot run.
type RateLimitError struct{ Reason string }

func (e *RateLimitError) Error() string { return "rate_limit: " + e.Reason }

// ParseRateLimit reads a declared rate_limit; nil is no limit (nil, nil).
func ParseRateLimit(rl *reliantv1.TriggerRateLimit) (*RateLimit, error) {
	if rl == nil {
		return nil, nil
	}
	runs := rl.GetRuns()
	if runs < 1 || runs > MaxRateLimitRuns {
		return nil, &RateLimitError{Reason: fmt.Sprintf("runs is %d; it must be 1 to %d", runs, MaxRateLimitRuns)}
	}
	per := strings.TrimSpace(rl.GetPer())
	if per == "" {
		return nil, &RateLimitError{Reason: "per is required: the window the runs are counted over, e.g. 1h"}
	}
	d, err := time.ParseDuration(per)
	if err != nil {
		return nil, &RateLimitError{Reason: fmt.Sprintf("per %q is not a duration (e.g. 30m, 1h, 24h)", per)}
	}
	if d < MinRateLimitWindow || d > MaxRateLimitWindow {
		return nil, &RateLimitError{Reason: fmt.Sprintf("per %s is outside %s to %s", d, MinRateLimitWindow, MaxRateLimitWindow)}
	}
	return &RateLimit{Runs: int(runs), Per: d}, nil
}
