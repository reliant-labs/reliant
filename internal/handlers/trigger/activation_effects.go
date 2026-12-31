package trigger

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/logging"
)

// Activation verification and the app's database mutation share one SERIALIZABLE
// snapshot. External projections must not escape a transaction that can abort.
// The queue is private to one transaction attempt; retries discard it.
type activationEffects struct {
	pending []func(context.Context) error
	// connect connects the activation to its org's alerts. It runs last: when
	// it fails it may switch the activation off again, which also gives back
	// the wake token a pending effect has minted by then.
	connect func(context.Context) error
}
type activationEffectsKey struct{}

func deferActivationEffect(ctx context.Context, effect func(context.Context) error) bool {
	queue, _ := ctx.Value(activationEffectsKey{}).(*activationEffects)
	if queue == nil {
		return false
	}
	queue.pending = append(queue.pending, effect)
	return true
}

// run applies the committed change's effects, every one of them: they do not
// depend on each other, so one that fails skips none. connect's error says
// itself what became of the activation, so it is the one returned.
func (e *activationEffects) run(ctx context.Context) error {
	var failed error
	for _, effect := range e.pending {
		if err := effect(ctx); err != nil {
			logging.ErrorContext(ctx, "an activation's external reconciliation failed", "error", err)
			failed = svcerr.FailedPrecondition("Activation configuration committed, but external reconciliation failed; inspect the activation before retrying")
		}
	}
	if e.connect != nil {
		if err := e.connect(ctx); err != nil {
			return err
		}
	}
	return failed
}
