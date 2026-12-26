// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// TestLedgerRetentionTurn: one holder at a time has the turn; the next gets it
// when it is given up or runs out; a stop refuses every holder, the one that
// has it included, until a start.
func TestLedgerRetentionTurn(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	take := func(holder string, want error) {
		t.Helper()
		if err := store.TakeLedgerRetentionTurn(ctx, env.ORM, holder, time.Hour); !errors.Is(err, want) {
			t.Fatalf("%s takes the turn: %v, want %v", holder, err, want)
		}
	}

	take("a", nil)
	take("a", nil) // a renewal
	take("b", store.ErrLedgerRetentionTurnTaken)

	// Giving up a turn that is not one's own changes nothing.
	if err := store.EndLedgerRetentionTurn(ctx, env.ORM, "b"); err != nil {
		t.Fatal(err)
	}
	take("b", store.ErrLedgerRetentionTurnTaken)
	if err := store.EndLedgerRetentionTurn(ctx, env.ORM, "a"); err != nil {
		t.Fatal(err)
	}
	take("b", nil)

	// b dies: nobody gives the turn up, and it runs out.
	take("a", store.ErrLedgerRetentionTurnTaken)
	mustExec(t, env, `UPDATE ledger_retention_turns SET held_until = now() - interval '1 second'`)
	take("a", nil)
	take("b", store.ErrLedgerRetentionTurnTaken)

	if err := store.StopLedgerRetention(ctx, env.ORM, "the database is slow"); err != nil {
		t.Fatal(err)
	}
	take("a", store.ErrLedgerRetentionStopped)
	take("b", store.ErrLedgerRetentionStopped)
	turn, err := store.ReadLedgerRetentionTurn(ctx, env.ORM)
	if err != nil || turn.StoppedAt == nil || turn.StoppedReason != "the database is slow" {
		t.Fatalf("turn = %+v, %v; want it stopped with its reason", turn, err)
	}
	if err := store.StartLedgerRetention(ctx, env.ORM); err != nil {
		t.Fatal(err)
	}
	take("a", nil)
}

// A stop before any worker ever ran holds too.
func TestStopLedgerRetention_BeforeTheFirstTurn(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	if err := store.StopLedgerRetention(ctx, env.ORM, "not yet"); err != nil {
		t.Fatal(err)
	}
	if err := store.TakeLedgerRetentionTurn(ctx, env.ORM, "a", time.Hour); !errors.Is(err, store.ErrLedgerRetentionStopped) {
		t.Fatalf("take = %v, want ErrLedgerRetentionStopped", err)
	}
}
