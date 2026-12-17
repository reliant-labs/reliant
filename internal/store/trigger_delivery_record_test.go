// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestRecordTriggerDeliveryRevokesWithItsReceipt: a receipt carrying a
// revocation removes the access in the same commit, and a duplicate of the
// receipt does not apply the revocation again.
func TestRecordTriggerDeliveryRevokesWithItsReceipt(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	grant := []core.IntegrationAccessGrant{{AccountKey: "inst-1", ResourceKey: "42", ResourceLabel: "acme/app"}}
	grantAccess := func() {
		t.Helper()
		if err := store.ReplaceIntegrationAccess(ctx, env.ORM, storetest.SeedUserID, "github", "gh-7", now, grant); err != nil {
			t.Fatalf("ReplaceIntegrationAccess: %v", err)
		}
	}
	accessRows := func() int {
		t.Helper()
		var n int
		if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM integration_event_access WHERE user_id = $1`, storetest.SeedUserID).Scan(&n); err != nil {
			t.Fatalf("count access: %v", err)
		}
		return n
	}
	receipt := core.TriggerDelivery{ID: "dlv-1", Source: core.TriggerDeliveryIntegration, Provider: "github",
		ScopeKey: "inst-1", DeliveryKey: "hook-1", ReceivedAt: now, Payload: []byte(`{}`)}
	revoke := []core.IntegrationAccessRevocation{{SubjectID: "gh-7"}, {}}

	grantAccess()
	created, err := store.RecordTriggerDelivery(ctx, env.ORM, receipt, revoke)
	if err != nil || !created {
		t.Fatalf("RecordTriggerDelivery = %v, %v; want created", created, err)
	}
	if n := accessRows(); n != 0 {
		t.Fatalf("access rows after the revoking receipt = %d, want 0", n)
	}

	grantAccess()
	dup := receipt
	dup.ID = "dlv-dup"
	created, err = store.RecordTriggerDelivery(ctx, env.ORM, dup, revoke)
	if err != nil || created {
		t.Fatalf("RecordTriggerDelivery(duplicate) = %v, %v; want not created", created, err)
	}
	if n := accessRows(); n != 1 {
		t.Fatalf("access rows after a duplicate receipt = %d, want the re-granted 1", n)
	}
}

// linkedReceipt records trigger trg-dlv (and a second trigger of the same
// owner, trg-dlv-other), a leased receipt, and the receipt's first event,
// ev-dlv-1, linked to it. The lease runs until a fixed far-future time: the
// lock reads it against the database clock.
func linkedReceipt(t *testing.T, env *storetest.Env) (core.TriggerDelivery, *core.TriggerEvent) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	for _, id := range []string{"trg-dlv", "trg-dlv-other"} {
		if err := store.InsertTrigger(ctx, env.ORM, newStoreTrigger(id, id, now)); err != nil {
			t.Fatalf("InsertTrigger(%s): %v", id, err)
		}
	}
	receipt := core.TriggerDelivery{ID: "dlv-ev", Source: core.TriggerDeliveryIntegration, Provider: "github",
		ScopeKey: "inst-1", DeliveryKey: "hook-ev", ReceivedAt: now, Payload: []byte(`{}`),
		LeaseToken: "lease-1", LeaseUntil: time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)}
	if created, err := store.InsertTriggerDelivery(ctx, env.ORM, receipt); err != nil || !created {
		t.Fatalf("InsertTriggerDelivery = %v, %v", created, err)
	}
	first := newStoreTriggerEvent("ev-dlv-1", "trg-dlv", core.TriggerEventLaunched, now)
	stored, created, err := store.RecordDeliveryTriggerEvent(ctx, env.ORM, receipt.ID, receipt.LeaseToken, first, core.TriggerEventAdmission{})
	if err != nil || !created || stored == nil || stored.ID != first.ID {
		t.Fatalf("RecordDeliveryTriggerEvent = %+v, %v, %v; want %s created", stored, created, err, first.ID)
	}
	return receipt, first
}

// TestRecordDeliveryTriggerEventLinksOnce: the first event recorded for a
// leased receipt is linked to it, and a replay of the receipt gets that event
// back rather than recording another.
func TestRecordDeliveryTriggerEventLinksOnce(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	receipt, first := linkedReceipt(t, env)

	replay := newStoreTriggerEvent("ev-dlv-2", "trg-dlv", core.TriggerEventLaunched, first.OccurredAt)
	stored, created, err := store.RecordDeliveryTriggerEvent(ctx, env.ORM, receipt.ID, receipt.LeaseToken, replay, core.TriggerEventAdmission{})
	if err != nil || created || stored == nil || stored.ID != first.ID {
		t.Fatalf("RecordDeliveryTriggerEvent(replay) = %+v, %v, %v; want the linked %s", stored, created, err, first.ID)
	}
	if _, err := store.GetTriggerEventByDedupe(ctx, env.ORM, replay.Kind, replay.DedupeKey); err == nil {
		t.Fatal("the replay recorded a second event")
	}
}

// TestRecordDeliveryTriggerEventReplayIsScoped: a replay of a linked receipt
// for another owner, or for another trigger of the same owner, is refused
// with ErrTriggerEventNotFound. It is not handed the linked event, records
// no event of its own, and leaves the receipt linked to the first event.
func TestRecordDeliveryTriggerEventReplayIsScoped(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	receipt, first := linkedReceipt(t, env)
	for _, tc := range []struct{ name, triggerID, userID string }{
		{"another owner", "trg-dlv", "intruder-user"},
		{"another trigger", "trg-dlv-other", storetest.SeedUserID},
	} {
		replay := newStoreTriggerEvent("ev-dlv-foreign", tc.triggerID, core.TriggerEventLaunched, first.OccurredAt)
		replay.UserID = tc.userID
		stored, created, err := store.RecordDeliveryTriggerEvent(ctx, env.ORM, receipt.ID, receipt.LeaseToken, replay, core.TriggerEventAdmission{})
		if !errors.Is(err, core.ErrTriggerEventNotFound) || created || stored != nil {
			t.Fatalf("%s: RecordDeliveryTriggerEvent = %+v, %v, %v; want ErrTriggerEventNotFound", tc.name, stored, created, err)
		}
		if ev, err := store.LoadDeliveryTriggerEvent(ctx, env.ORM, first.ID, tc.triggerID, tc.userID); !errors.Is(err, core.ErrTriggerEventNotFound) || ev != nil {
			t.Fatalf("%s: LoadDeliveryTriggerEvent = %+v, %v; want ErrTriggerEventNotFound", tc.name, ev, err)
		}
		var events int
		var linked string
		if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM trigger_events`).Scan(&events); err != nil {
			t.Fatalf("count events: %v", err)
		}
		if err := env.SQL.QueryRowContext(ctx, `SELECT event_id FROM trigger_delivery_inbox WHERE id = $1`, receipt.ID).Scan(&linked); err != nil {
			t.Fatalf("read receipt link: %v", err)
		}
		if events != 1 || linked != first.ID {
			t.Fatalf("%s: %d events, receipt linked to %q; want 1 and %q", tc.name, events, linked, first.ID)
		}
	}
	if ev, err := store.LoadDeliveryTriggerEvent(ctx, env.ORM, first.ID, "trg-dlv", storetest.SeedUserID); err != nil || ev.ID != first.ID {
		t.Fatalf("LoadDeliveryTriggerEvent(own scope) = %+v, %v; want %s", ev, err, first.ID)
	}
}
