package store_test

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestMachinePoolReservationOwnerScope(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	reserved := 1
	limits := map[string]map[string]core.MachinePoolMemberLimit{
		"alice": {"alice-machine": {MaxRuns: 4, ReservedSlots: &reserved}},
		"bob":   {"bob-machine": {MaxRuns: 6}},
	}
	for i, user := range []string{"alice", "bob"} {
		p := &core.MachinePool{UserID: user, Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 10, ReservedSlots: i + 2, ReservedMinPriority: i + 5, MemberLimits: limits[user]}
		if _, err := store.PutMachinePool(ctx, env.ORM, p, uuid.NewString(), now); err != nil {
			t.Fatal(err)
		}
	}
	p := &core.MachinePool{UserID: "alice", Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 12, KeepReservedSlots: true, KeepReservedMinPriority: true, KeepMemberLimits: true}
	check := func() {
		t.Helper()
		for i, user := range []string{"alice", "bob"} {
			got, err := store.GetMachinePoolByName(ctx, env.ORM, user, "pipeline")
			if err != nil {
				t.Fatal(err)
			}
			wantLimit := 10
			if user == "alice" {
				wantLimit = 12
			}
			if got.UserID != user || got.ReservedSlots != i+2 || got.ReservedMinPriority != i+5 || got.MaxRunsPerMember != wantLimit {
				t.Fatalf("%s pool = %+v", user, got)
			}
			if !reflect.DeepEqual(got.MemberLimits, limits[user]) {
				t.Fatalf("%s member limits = %+v; want %+v", user, got.MemberLimits, limits[user])
			}
		}
	}
	if _, err := store.PutMachinePool(ctx, env.ORM, p, uuid.NewString(), now); err != nil {
		t.Fatal(err)
	}
	check()
	// Replacing Alice's entries must remove her old key, never copy Bob's
	// entries into her pool, and leave Bob's definition untouched.
	limits["alice"] = map[string]core.MachinePoolMemberLimit{"alice-replacement": {MaxRuns: 5}}
	p.KeepMemberLimits, p.MemberLimits = false, limits["alice"]
	if _, err := store.PutMachinePool(ctx, env.ORM, p, uuid.NewString(), now); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestMachinePoolReservationConcurrentPut(t *testing.T) {
	for _, existing := range []bool{false, true} {
		for _, priorityOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("existing=%t/priorityOnly=%t", existing, priorityOnly), func(t *testing.T) {
				t.Parallel()
				env := storetest.New(t)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
				p := core.MachinePool{UserID: storetest.SeedUserID, Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 10}
				if existing {
					if _, err := store.PutMachinePool(ctx, env.ORM, &p, uuid.NewString(), now); err != nil {
						t.Fatal(err)
					}
				}
				// Commit the reservation only after the omitted-field writer is blocked
				// behind it. This exercises creation as well as replacement, without sleeps.
				locked, release := make(chan struct{}), make(chan struct{})
				defer close(release)
				writerDone := make(chan error, 1)
				go func() {
					writerDone <- env.ORM.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
						reserved := p
						reserved.ReservedSlots, reserved.ReservedMinPriority = 2, 10
						if _, err := store.PutMachinePool(tx, env.ORM, &reserved, uuid.NewString(), now); err != nil {
							return err
						}
						close(locked)
						select {
						case <-release:
						case <-ctx.Done():
							return ctx.Err()
						}
						return nil
					})
				}()
				select {
				case <-locked:
				case err := <-writerDone:
					t.Fatalf("writer: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				omitted := p
				omitted.KeepReservedSlots = true
				omitted.KeepReservedMinPriority = !priorityOnly
				if priorityOnly {
					omitted.ReservedMinPriority = 5
				}
				type result struct {
					pool *core.MachinePool
					err  error
				}
				done := make(chan result, 1)
				go func() {
					got, err := store.PutMachinePool(ctx, env.ORM, &omitted, uuid.NewString(), now)
					done <- result{got, err}
				}()
				testkit.Eventually(t, "omitted-field put to wait on the reservation writer", func() bool {
					var waiting int
					err := env.ORM.Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(ctx, &waiting)
					return err == nil && waiting > 0
				})
				release <- struct{}{}
				if err := <-writerDone; err != nil {
					t.Fatal(err)
				}
				got := <-done
				wantPriority := 10
				if priorityOnly {
					wantPriority = 5
				}
				if got.err != nil || got.pool.ReservedSlots != 2 || got.pool.ReservedMinPriority != wantPriority {
					t.Fatalf("omitted-field put = %+v, %v", got.pool, got.err)
				}
			})
		}
	}
}

// A put keeps, replaces or clears the member limits; a kept entry must still
// fit the pool it is kept in.
func TestMachinePoolMemberLimits(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	none := 0
	put := func(change func(*core.MachinePool)) (map[string]core.MachinePoolMemberLimit, error) {
		t.Helper()
		p := &core.MachinePool{UserID: storetest.SeedUserID, Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 8}
		change(p)
		if _, err := store.PutMachinePool(ctx, env.ORM, p, uuid.NewString(), now); err != nil {
			return nil, err
		}
		got, err := store.GetMachinePoolByName(ctx, env.ORM, storetest.SeedUserID, "pipeline")
		if err != nil {
			t.Fatal(err)
		}
		return got.MemberLimits, nil
	}
	if got, err := put(func(*core.MachinePool) {}); err != nil || len(got) != 0 {
		t.Fatalf("a new pool = %v, %v; want no limits", got, err)
	}
	got, err := put(func(p *core.MachinePool) {
		p.MemberLimits = map[string]core.MachinePoolMemberLimit{"a": {MaxRuns: 2, ReservedSlots: &none}, "b": {MaxRuns: 3}}
	})
	if err != nil || len(got) != 2 || got["a"].MaxRuns != 2 || got["a"].ReservedSlots == nil || *got["a"].ReservedSlots != 0 || got["b"].MaxRuns != 3 || got["b"].ReservedSlots != nil {
		t.Fatalf("stored = %+v, %v", got, err)
	}
	if got, err = put(func(p *core.MachinePool) { p.MaxRunsPerMember, p.KeepMemberLimits = 9, true }); err != nil || len(got) != 2 {
		t.Fatalf("kept = %+v, %v; want both entries", got, err)
	}
	if _, err = put(func(p *core.MachinePool) { p.MaxRunsPerMember, p.KeepMemberLimits = 0, true }); err == nil {
		t.Fatal("a pool without a run limit kept its member limits")
	}
	if got, err = put(func(p *core.MachinePool) {
		p.MemberLimits = map[string]core.MachinePoolMemberLimit{"b": {MaxRuns: 1}}
	}); err != nil || len(got) != 1 || got["b"].MaxRuns != 1 {
		t.Fatalf("replaced = %+v, %v; want b alone", got, err)
	}
	if got, err = put(func(*core.MachinePool) {}); err != nil || len(got) != 0 {
		t.Fatalf("cleared = %+v, %v", got, err)
	}
}
