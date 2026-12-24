// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestReceiptStoresScopeTheLinkedEvent: the receipt store Intake replays a
// receipt through hands a linked event back only to the trigger and owner it
// was recorded for. A replay for another owner or another trigger is refused
// with ErrTriggerEventNotFound, records nothing, and leaves the link alone.
func TestReceiptStoresScopeTheLinkedEvent(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, id := range []string{"trg-own", "trg-sibling"} {
		if err := store.InsertTrigger(ctx, env.ORM, &core.Trigger{ID: id, Name: id, UserID: storetest.SeedUserID,
			ProjectID: storetest.SeedProjectID, Kind: core.TriggerKindIntegration, Enabled: true, Workflow: "builtin://agent",
			Config: json.RawMessage(`{"integration":"github","events":["issues.*"]}`), CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatalf("InsertTrigger(%s): %v", id, err)
		}
	}
	receipt := core.TriggerDelivery{ID: "dlv-scope", Source: core.TriggerDeliveryIntegration, Provider: "github",
		ScopeKey: "inst-1", DeliveryKey: "hook-scope", ReceivedAt: at, Payload: []byte(`{}`),
		LeaseToken: "lease-scope", LeaseUntil: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}
	if created, err := store.InsertTriggerDelivery(ctx, env.ORM, receipt); err != nil || !created {
		t.Fatalf("InsertTriggerDelivery = %v, %v", created, err)
	}
	event := func(id, triggerID, userID string) *core.TriggerEvent {
		return &core.TriggerEvent{ID: id, TriggerID: &triggerID, UserID: userID, Kind: core.TriggerEventKindIntegration,
			DedupeKey: triggerID + ":" + id, OccurredAt: at, Payload: map[string]any{}, Outcome: core.TriggerEventLaunched, CreatedAt: at}
	}
	stores := NewStores(env.Repo).ReceiptStores
	if _, created, err := stores.RecordDeliveryTriggerEvent(ctx, receipt.ID, receipt.LeaseToken, event("ev-own", "trg-own", storetest.SeedUserID), core.TriggerEventAdmission{}); err != nil || !created {
		t.Fatalf("RecordDeliveryTriggerEvent(own) = %v, %v", created, err)
	}
	if ev, err := stores.TriggerDeliveryEvent(ctx, "ev-own", "trg-own", storetest.SeedUserID); err != nil || ev.ID != "ev-own" {
		t.Fatalf("TriggerDeliveryEvent(own) = %+v, %v", ev, err)
	}

	for _, tc := range []struct{ name, triggerID, userID string }{
		{"another owner", "trg-own", "intruder-user"},
		{"another trigger", "trg-sibling", storetest.SeedUserID},
	} {
		if ev, err := stores.TriggerDeliveryEvent(ctx, "ev-own", tc.triggerID, tc.userID); !errors.Is(err, core.ErrTriggerEventNotFound) || ev != nil {
			t.Fatalf("%s: TriggerDeliveryEvent = %+v, %v; want ErrTriggerEventNotFound", tc.name, ev, err)
		}
		stored, created, err := stores.RecordDeliveryTriggerEvent(ctx, receipt.ID, receipt.LeaseToken, event("ev-foreign", tc.triggerID, tc.userID), core.TriggerEventAdmission{})
		if !errors.Is(err, core.ErrTriggerEventNotFound) || created || stored != nil {
			t.Fatalf("%s: RecordDeliveryTriggerEvent = %+v, %v, %v; want ErrTriggerEventNotFound", tc.name, stored, created, err)
		}
		var events int
		var linked string
		if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM trigger_events`).Scan(&events); err != nil {
			t.Fatalf("count events: %v", err)
		}
		if err := env.SQL.QueryRowContext(ctx, `SELECT event_id FROM trigger_delivery_inbox WHERE id = $1`, receipt.ID).Scan(&linked); err != nil {
			t.Fatalf("read receipt link: %v", err)
		}
		if events != 1 || linked != "ev-own" {
			t.Fatalf("%s: %d events, receipt linked to %q; want 1 and ev-own", tc.name, events, linked)
		}
	}
}
