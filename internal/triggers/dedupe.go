// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers/triggerspec"
)

// declaredDedupeKeyAt is the dedupe key an arriving event is recorded under.
//
// A webhook or integration trigger whose declaration sets dedupe_key names the
// real-world event itself: the key renders over the same `trigger` root a
// filter sees and REPLACES the receiver's default (a webhook's idempotency
// header, else the body hash in a one-minute bucket; an integration event's
// delivery id). The rendered text is hashed into a fixed clock bucket of
// dedupe_window, so deliveries of one event within the window share a key, and
// the same event after the window is new. The admission (see admissionFor)
// records a repeat skipped "deduplicated" under the receiver's key and
// launches nothing.
//
// Anything else keeps the receiver's key: another kind, an ad hoc trigger, a
// declaration without dedupe_key, and a delivery whose key cannot be rendered
// (a missing field, an empty result). That last case degrades to the default
// rather than dropping or merging events, and is logged so the author hears
// about a key that does not fit the payload.
func (in *Intake) declaredDedupeKeyAt(ctx context.Context, trigger *core.Trigger, decl *Declaration, ev InboundEvent, occurredAt, bucketTime time.Time) string {
	if decl == nil || decl.DedupeKey == "" || !triggerspec.DedupeKeyApplies(core.TriggerKind(ev.Kind)) {
		return ev.DedupeKey
	}
	window, err := triggerspec.ParseDedupeWindow(decl.DedupeWindow)
	if err != nil {
		logging.WarnContext(ctx, "trigger dedupe_window unusable; using the receiver's dedupe key", "trigger_id", trigger.ID, "error", err)
		return ev.DedupeKey
	}
	root := FilterInput{Kind: string(ev.Kind), TriggerID: trigger.ID, OccurredAt: occurredAt, Payload: ev.Payload, Sender: ev.Sender}.Root()
	rendered, err := triggerspec.RenderDedupeKey(decl.DedupeKey, ActivationScope(ctx, in.repo, trigger, decl, root))
	if err != nil {
		logging.WarnContext(ctx, "trigger dedupe_key did not render for a delivery; using the receiver's dedupe key",
			"trigger_id", trigger.ID, "error", err)
		return ev.DedupeKey
	}
	return trigger.ID + ":" + triggerspec.DedupeToken(rendered, window, bucketTime)
}

// admissionFor is what recording ev must check beyond its key: whether its
// declared dedupe_key already ran (dedupeKey differs from the receiver's key)
// and the rate_limit trigger runs under: its own, else its declaration's
// (EffectiveRateLimit). A manual run is a person's deliberate start, so it is
// neither deduplicated against nor limited; it keeps the plain
// insert-if-absent it always had.
func admissionFor(trigger *core.Trigger, decl *Declaration, ev InboundEvent, dedupeKey string, manual bool) core.TriggerEventAdmission {
	var adm core.TriggerEventAdmission
	if manual {
		return adm
	}
	if dedupeKey != ev.DedupeKey {
		adm.DeliveryKey = ev.DedupeKey
	}
	if rl := EffectiveRateLimit(trigger, decl); rl != nil {
		adm.MaxRuns, adm.Window = rl.Runs, rl.Per
	}
	return adm
}
