// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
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
	now := time.Now().UTC().Truncate(time.Microsecond)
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

// TestRecordDeliveryTriggerEventLinksOnce: the first event recorded for a
// leased receipt is linked to it, and a replay of the receipt gets that event
// back rather than recording another.
func TestRecordDeliveryTriggerEventLinksOnce(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := store.InsertTrigger(ctx, env.ORM, newStoreTrigger("trg-dlv", "dlv", now)); err != nil {
		t.Fatalf("InsertTrigger: %v", err)
	}
	receipt := core.TriggerDelivery{ID: "dlv-ev", Source: core.TriggerDeliveryIntegration, Provider: "github",
		ScopeKey: "inst-1", DeliveryKey: "hook-ev", ReceivedAt: now, Payload: []byte(`{}`),
		LeaseToken: "lease-1", LeaseUntil: now.Add(time.Hour)}
	if created, err := store.InsertTriggerDelivery(ctx, env.ORM, receipt); err != nil || !created {
		t.Fatalf("InsertTriggerDelivery = %v, %v", created, err)
	}

	first := newStoreTriggerEvent("ev-dlv-1", "trg-dlv", core.TriggerEventLaunched, now)
	stored, created, err := store.RecordDeliveryTriggerEvent(ctx, env.ORM, receipt.ID, receipt.LeaseToken, first)
	if err != nil || !created || stored == nil || stored.ID != first.ID {
		t.Fatalf("RecordDeliveryTriggerEvent = %+v, %v, %v; want %s created", stored, created, err, first.ID)
	}

	replay := newStoreTriggerEvent("ev-dlv-2", "trg-dlv", core.TriggerEventLaunched, now)
	stored, created, err = store.RecordDeliveryTriggerEvent(ctx, env.ORM, receipt.ID, receipt.LeaseToken, replay)
	if err != nil || created || stored == nil || stored.ID != first.ID {
		t.Fatalf("RecordDeliveryTriggerEvent(replay) = %+v, %v, %v; want the linked %s", stored, created, err, first.ID)
	}
	if _, err := store.GetTriggerEventByDedupe(ctx, env.ORM, replay.Kind, replay.DedupeKey); err == nil {
		t.Fatal("the replay recorded a second event")
	}
}
