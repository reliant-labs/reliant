package triggers

import (
	"context"
	"fmt"
	"log/slog"

	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// An activation's concurrency overrides (core.Trigger.Concurrency,
// reliant.v1.TriggerConcurrency) replace, field by field, the caps of its
// workflow's `concurrency:` block for that activation alone, and give it its
// own capacity pool (capacityScope, store.ActivationCapacityPool). The
// workflow's block stays the default and still decides key, waiting,
// priority and cancel_running.

// MaxConcurrencyOverride is the largest cap an override may set: the stored
// column is an integer, and it is the "unbounded" cap a per-key-only policy
// runs under (store.TriggerCapacityUnbounded).
const MaxConcurrencyOverride = store.TriggerCapacityUnbounded

// ConcurrencyToProto is an activation's stored overrides on the wire: nil when
// it overrides nothing, and each field set exactly when it is overridden.
func ConcurrencyToProto(c core.TriggerConcurrency) *reliantv1.TriggerConcurrency {
	if c.IsZero() {
		return nil
	}
	out := &reliantv1.TriggerConcurrency{}
	if c.MaxRunning > 0 {
		out.MaxRunning = proto.Uint32(c.MaxRunning)
	}
	if c.MaxRunningPerKey > 0 {
		out.MaxRunningPerKey = proto.Uint32(c.MaxRunningPerKey)
	}
	if c.PerMember > 0 {
		out.PerMember = proto.Uint32(c.PerMember)
	}
	return out
}

// ApplyConcurrency writes a TriggerConcurrency patch over the stored
// overrides, field by field: unset keeps the stored value, 0 clears it (back
// to the workflow's) and a value above 0 sets it. A nil patch keeps them all.
// A cap above MaxConcurrencyOverride is a *ConfigError.
func ApplyConcurrency(stored core.TriggerConcurrency, patch *reliantv1.TriggerConcurrency) (core.TriggerConcurrency, error) {
	if patch == nil {
		return stored, nil
	}
	out := stored
	for _, f := range []struct {
		name string
		v    *uint32
		dst  *uint32
	}{
		{"concurrency.max_running", patch.MaxRunning, &out.MaxRunning},
		{"concurrency.max_running_per_key", patch.MaxRunningPerKey, &out.MaxRunningPerKey},
		{"concurrency.per_member", patch.PerMember, &out.PerMember},
	} {
		if f.v == nil {
			continue
		}
		if *f.v > MaxConcurrencyOverride {
			return stored, &ConfigError{Field: f.name, Reason: fmt.Sprintf("must be at most %d (0 uses the workflow's)", MaxConcurrencyOverride)}
		}
		*f.dst = *f.v
	}
	return out, nil
}

// MergeConcurrency lays over's set fields over base's (EnableWorkflow: a
// per-trigger override over the shared caps). Either may be nil; the result
// is nil when both are.
func MergeConcurrency(base, over *reliantv1.TriggerConcurrency) *reliantv1.TriggerConcurrency {
	if over == nil {
		return base
	}
	if base == nil {
		return over
	}
	out := proto.Clone(base).(*reliantv1.TriggerConcurrency)
	if over.MaxRunning != nil {
		out.MaxRunning = over.MaxRunning
	}
	if over.MaxRunningPerKey != nil {
		out.MaxRunningPerKey = over.MaxRunningPerKey
	}
	if over.PerMember != nil {
		out.PerMember = over.PerMember
	}
	return out
}

// activationPolicy is the concurrency policy t's firings run under: the
// workflow's (policy, nil for none) with t's overrides written over it. An
// activation with no override gets policy itself. One that overrides
// max_running or per_member is capped even when the workflow declares no
// block.
//
// A max_running_per_key override is ignored, with a warning, when the policy
// has no key (there is nothing to cap per), and, when the workflow sets
// cancel_running, unless it is 1 (cancel_running needs exactly one run per key
// to stop).
func activationPolicy(ctx context.Context, t *core.Trigger, policy *reliantv1.WorkflowConcurrency) *reliantv1.WorkflowConcurrency {
	c := t.Concurrency
	if c.IsZero() {
		return policy
	}
	out := &reliantv1.WorkflowConcurrency{}
	if policy != nil {
		out = proto.Clone(policy).(*reliantv1.WorkflowConcurrency)
	}
	if c.MaxRunning > 0 {
		out.MaxRunning = c.MaxRunning
	}
	if c.PerMember > 0 {
		out.PerMember = c.PerMember
	}
	if c.MaxRunningPerKey > 0 {
		cancels := out.GetCancelRunning() != reliantv1.WorkflowConcurrencyCancelRunning_WORKFLOW_CONCURRENCY_CANCEL_RUNNING_UNSPECIFIED &&
			out.GetCancelRunning() != reliantv1.WorkflowConcurrencyCancelRunning_WORKFLOW_CONCURRENCY_CANCEL_RUNNING_NEVER
		switch {
		case out.GetKey() == "":
			slog.WarnContext(ctx, "workflow capacity: the activation's max_running_per_key is ignored: its workflow's concurrency block declares no key",
				"trigger_id", t.ID, "max_running_per_key", c.MaxRunningPerKey)
		case cancels && c.MaxRunningPerKey != 1:
			slog.WarnContext(ctx, "workflow capacity: the activation's max_running_per_key is ignored: its workflow's cancel_running needs exactly 1",
				"trigger_id", t.ID, "max_running_per_key", c.MaxRunningPerKey)
		default:
			out.MaxRunningPerKey = c.MaxRunningPerKey
		}
	}
	return out
}
