// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"errors"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// A trigger's own rate_limit (core.Trigger.RateLimit, Trigger.rate_limit)
// replaces, for that trigger alone, the rate_limit its declaration sets
// (WorkflowTrigger.rate_limit): narrower, wider, or where the declaration
// sets none. It replaces the declared limit whole, runs and window together:
// a limit is one storm-control decision, and half of one over half of
// another is neither the author's nor the owner's.

// RateLimitToProto is a trigger's own rate_limit on the wire: nil when it
// sets none.
func RateLimitToProto(rl *core.TriggerRateLimit) *reliantv1.TriggerRateLimit {
	if rl == nil {
		return nil
	}
	return &reliantv1.TriggerRateLimit{Runs: int32(rl.Runs), Per: rl.WindowString()}
}

// ApplyRateLimit writes a TriggerRateLimit patch over a trigger's stored
// rate_limit: nil keeps it, the zero value (runs 0, per empty) clears it back
// to the declaration's, and anything else must parse as a limit
// (triggerspec.ParseRateLimit) and replaces it. A limit that does not parse is
// a *ConfigError.
func ApplyRateLimit(stored *core.TriggerRateLimit, patch *reliantv1.TriggerRateLimit) (*core.TriggerRateLimit, error) {
	if patch == nil {
		return stored, nil
	}
	if patch.GetRuns() == 0 && strings.TrimSpace(patch.GetPer()) == "" {
		return nil, nil
	}
	rl, err := triggerspec.ParseRateLimit(patch)
	if err != nil {
		reason := err.Error()
		if rle := (*triggerspec.RateLimitError)(nil); errors.As(err, &rle) {
			reason = rle.Reason
		}
		return stored, &ConfigError{Field: "rate_limit", Reason: reason + " (runs 0 with no per uses the workflow's)"}
	}
	return &core.TriggerRateLimit{Runs: rl.Runs, Per: rl.Per}, nil
}

// EffectiveRateLimit is the rate_limit t's arrived events are admitted under:
// t's own when it sets one, else its declaration's (decl nil: none).
func EffectiveRateLimit(t *core.Trigger, decl *Declaration) *triggerspec.RateLimit {
	if t != nil && t.RateLimit != nil {
		return &triggerspec.RateLimit{Runs: t.RateLimit.Runs, Per: t.RateLimit.Per}
	}
	if decl != nil {
		return decl.RateLimit
	}
	return nil
}
