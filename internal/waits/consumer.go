// Copyright (c) 2026 Reliant Labs

package waits

import (
	"context"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
)

// NudgeTimeout bounds one delivery's nudges. A scan holding one of the
// nudged waits makes the nudge wait for it; past this the nudge gives up,
// and the backstop poll finds what the event announced.
const NudgeTimeout = 10 * time.Second

// Event is what a nudge reads of one provider event: its type
// ("pull_request.closed") and the repository it is about (GitHub's
// repository id, webhook.Event.ResourceKey). Nothing else of the event is
// read: whatever it says, the wait's own read as its owner decides.
type Event struct {
	Type        string
	ResourceKey string
}

// Nudges makes the open waits watching events of a family on a resource due
// now. store.WaitExtStore satisfies it.
type Nudges interface {
	NudgeWaitsByWatch(ctx context.Context, provider string, resource string, family string) (int64, error)
}

// Consumer turns stored provider events into nudges of the waits that watch
// them (design: wait_for §6.5): edge-triggered wakeups, level-triggered
// decisions. A nudge only makes a wait due now, so the scanner reads its
// conditions at its next tick; an event never decides a wait, and an event
// a different tenant caused can only make a wait check sooner.
//
// It is best-effort: a nudge that fails is logged and counted, never
// returned, so waits cannot make the inbox retry a delivery that triggers
// and PR records already took. The scanner's backstop poll covers it.
type Consumer struct {
	store   Nudges
	timeout time.Duration
}

// NewConsumer builds the nudging consumer over store.
func NewConsumer(store Nudges) *Consumer {
	return &Consumer{store: store, timeout: NudgeTimeout}
}

// Nudge makes the waits watching events due now, once per (repository,
// family) of the delivery, and returns how many waits it moved. It never
// fails.
func (c *Consumer) Nudge(ctx context.Context, provider string, events []Event) int64 {
	if c == nil || c.store == nil || provider != watchProvider {
		return 0
	}
	type key struct{ resource, family string }
	seen := map[key]bool{}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var moved int64
	for _, ev := range events {
		family := EventFamily(ev.Type)
		k := key{ev.ResourceKey, family}
		if family == "" || ev.ResourceKey == "" || seen[k] {
			continue
		}
		seen[k] = true
		n, err := c.store.NudgeWaitsByWatch(ctx, provider, ev.ResourceKey, family)
		if err != nil {
			observability.WaitNudges.WithLabelValues("failed").Inc()
			logging.WarnContext(ctx, "[waits] Could not nudge the waits an event concerns; the backstop poll will check them",
				"provider", provider, "family", family, "error", err)
			continue
		}
		outcome := "none"
		if n > 0 {
			outcome = "nudged"
		}
		observability.WaitNudges.WithLabelValues(outcome).Inc()
		moved += n
	}
	return moved
}

// watchProvider is the one provider waits watch.
const watchProvider = "github"

// EventFamily is the wait_watches family an event type belongs to, or ""
// for an event no wait watches.
func EventFamily(eventType string) string {
	family, _, _ := strings.Cut(eventType, ".")
	switch family {
	case "pull_request", "pull_request_review", "push", "check_suite":
		return family
	}
	return ""
}
