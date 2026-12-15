// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestMachinePoolPriorityColumns round-trips what reliant#4091 stores: a
// pool's reserved slots (and the CHECK that refuses an invalid reservation),
// a trigger's placement priority across insert and replace, and a firing's
// recorded placement priority.
func TestMachinePoolPriorityColumns(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	put := func(p core.MachinePool) (*core.MachinePool, error) {
		p.UserID, p.Name, p.Selector = storetest.SeedUserID, "pipeline", map[string]string{"pool": "pipeline"}
		return store.PutMachinePool(ctx, env.ORM, &p, uuid.NewString(), now)
	}
	pool, err := put(core.MachinePool{MaxRunsPerMember: 10, ReservedSlots: 2, ReservedMinPriority: 10})
	if err != nil || pool.ReservedSlots != 2 || pool.ReservedMinPriority != 10 {
		t.Fatalf("PutMachinePool(reserved 2 for >= 10) = %+v, %v", pool, err)
	}
	if got, err := store.GetMachinePoolByName(ctx, env.ORM, storetest.SeedUserID, "pipeline"); err != nil || got.ReservedSlots != 2 || got.ReservedMinPriority != 10 {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	for name, bad := range map[string]core.MachinePool{
		"no run limit":          {ReservedSlots: 1, ReservedMinPriority: 1},
		"every slot reserved":   {MaxRunsPerMember: 2, ReservedSlots: 2, ReservedMinPriority: 1},
		"no priority to use it": {MaxRunsPerMember: 4, ReservedSlots: 1},
		"negative":              {MaxRunsPerMember: 4, ReservedSlots: -1},
	} {
		if _, err := put(bad); !errors.Is(err, core.ErrInvalidMachinePoolReservation) {
			t.Errorf("%s: PutMachinePool = %v, want ErrInvalidMachinePoolReservation", name, err)
		}
	}
	cleared, err := put(core.MachinePool{MaxRunsPerMember: 10})
	if err != nil || cleared.ReservedSlots != 0 || cleared.ID != pool.ID {
		t.Fatalf("clearing the reservation = %+v, %v", cleared, err)
	}

	// A trigger's placement priority: nil by default, stored by insert and
	// by replace, and cleared by a replace that writes nil.
	trg := newStoreTrigger("trg-prio", "prio", now)
	trg.DaemonID, trg.MachinePoolID = "", pool.ID
	if err := store.InsertTrigger(ctx, env.ORM, trg); err != nil {
		t.Fatalf("InsertTrigger: %v", err)
	}
	if got, err := store.GetTrigger(ctx, env.ORM, trg.ID); err != nil || got.PlacementPriority != nil {
		t.Fatalf("default placement priority = %v, %v; want nil", got.PlacementPriority, err)
	}
	ten := int32(10)
	trg.PlacementPriority = &ten
	if err := store.ReplaceTrigger(ctx, env.ORM, trg); err != nil {
		t.Fatalf("ReplaceTrigger: %v", err)
	}
	got, err := store.GetTrigger(ctx, env.ORM, trg.ID)
	if err != nil || got.PlacementPriority == nil || *got.PlacementPriority != 10 {
		t.Fatalf("placement priority after replace = %v, %v; want 10", got.PlacementPriority, err)
	}

	// A firing's recorded placement priority.
	ev := newStoreTriggerEvent("ev-prio", trg.ID, core.TriggerEventPending, now)
	minusOne := int32(-1)
	ev.PlacementPriority = &minusOne
	if created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, ev); err != nil || !created {
		t.Fatalf("InsertTriggerEventIfAbsent = %v, %v", created, err)
	}
	back, err := store.GetTriggerEventByDedupe(ctx, env.ORM, ev.Kind, ev.DedupeKey)
	if err != nil || back.PlacementPriority == nil || *back.PlacementPriority != -1 {
		t.Fatalf("event placement priority = %v, %v; want -1", back.PlacementPriority, err)
	}
}
