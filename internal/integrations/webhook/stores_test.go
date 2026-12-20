// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A bare database handle (db.TestDB) owns neither the delivery inbox nor the
// integration routes, so it must not satisfy the receivers' store roles: a
// receiver wired over it would compile and then lose deliveries.
func TestRepoAloneIsNotAWebhookStore(t *testing.T) {
	var repo any = (*db.TestDB)(nil)
	if _, ok := repo.(Store); ok {
		t.Error("*db.TestDB satisfies webhook.Store")
	}
	if _, ok := repo.(RelayStore); ok {
		t.Error("*db.TestDB satisfies webhook.RelayStore")
	}
	if _, ok := repo.(ReceiptStore); ok {
		t.Error("*db.TestDB satisfies webhook.ReceiptStore")
	}
}

func TestNewStoresRequiresARepository(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewStores(nil) did not panic")
		}
	}()
	NewStores(nil)
}

// TestStoresScopeTheReceiptEvent: a duplicate webhook delivery reads its
// receipt's event back through Stores for the hook's own trigger and owner
// only; another owner or another trigger gets ErrTriggerEventNotFound.
func TestStoresScopeTheReceiptEvent(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, id := range []string{"hook-own", "hook-sibling"} {
		if err := store.InsertTrigger(ctx, env.ORM, &core.Trigger{ID: id, Name: id, UserID: storetest.SeedUserID,
			ProjectID: storetest.SeedProjectID, Kind: core.TriggerKindWebhook, Enabled: true, Workflow: "builtin://agent",
			Config: json.RawMessage(`{}`), CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatalf("InsertTrigger(%s): %v", id, err)
		}
	}
	own := "hook-own"
	if created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, &core.TriggerEvent{ID: "ev-hook", TriggerID: &own,
		UserID: storetest.SeedUserID, Kind: core.TriggerEventKindWebhook, DedupeKey: "hook-own:1", OccurredAt: at,
		Payload: map[string]any{}, Outcome: core.TriggerEventLaunched, CreatedAt: at}); err != nil || !created {
		t.Fatalf("InsertTriggerEventIfAbsent = %v, %v", created, err)
	}
	stores := NewStores(env.Repo)
	if ev, err := stores.TriggerDeliveryEvent(ctx, "ev-hook", "hook-own", storetest.SeedUserID); err != nil || ev.ID != "ev-hook" {
		t.Fatalf("TriggerDeliveryEvent(own) = %+v, %v", ev, err)
	}
	for _, tc := range []struct{ name, triggerID, userID string }{
		{"another owner", "hook-own", "intruder-user"},
		{"another trigger", "hook-sibling", storetest.SeedUserID},
	} {
		if ev, err := stores.TriggerDeliveryEvent(ctx, "ev-hook", tc.triggerID, tc.userID); !errors.Is(err, core.ErrTriggerEventNotFound) || ev != nil {
			t.Fatalf("%s: TriggerDeliveryEvent = %+v, %v; want ErrTriggerEventNotFound", tc.name, ev, err)
		}
	}
}
