package webhook

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/waits"
)

// WaitsConsumer feeds wait nudges from the inbox relay (wait_for design
// §6.5): each stored integration delivery's events make the open waits that
// watch them due now, before routing. It reads only each event's type and
// repository, and it never fails a delivery: a nudge that cannot be made is
// the waits' own to recover (their backstop poll), never a reason to retry
// what triggers and PR records already took.
func WaitsConsumer(c *waits.Consumer) DeliveryConsumer { return waitsConsumer{c} }

type waitsConsumer struct{ nudges *waits.Consumer }

func (c waitsConsumer) ConsumeDelivery(ctx context.Context, provider, _ string, _ time.Time, events []Event) error {
	keys := make([]waits.Event, len(events))
	for i, ev := range events {
		keys[i] = waits.Event{Type: ev.Type, ResourceKey: ev.ResourceKey}
	}
	c.nudges.Nudge(ctx, provider, keys)
	return nil
}
