// Copyright (c) 2025 Reliant Labs

package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/alerting"
)

// sideTable creates a table a hook writes its own rows to, and returns a
// function counting them.
func sideTable(t *testing.T, db *sql.DB, schema string) (insert string, count func() int) {
	t.Helper()
	if _, err := db.Exec(fmt.Sprintf(`CREATE TABLE %s.side (note text NOT NULL)`, schema)); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf(`INSERT INTO %s.side (note) VALUES ($1)`, schema), func() int {
		t.Helper()
		var n int
		if err := db.QueryRow(fmt.Sprintf(`SELECT count(*) FROM %s.side`, schema)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
}

// A hook runs in Apply's transaction: it is handed the change set, sees the
// instance Apply just wrote (uncommitted, so visible only on tx), and its own
// row commits with it.
func TestStore_TxHookRunsInApplysTransaction(t *testing.T) {
	st, db, schema := newStore(t)
	ctx := context.Background()
	insert, sideRows := sideTable(t, db, schema)

	in := instance("o", "e", "r", "f", alerting.StateFiring)
	ev := event("o", "e", "r", "f", alerting.TransitionFiring, t0)
	var (
		seen    []alerting.Event
		visible int
	)
	hooked := st.WithTxHook(func(ctx context.Context, tx *sql.Tx, ch alerting.Changes) error {
		seen = ch.Events
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM %s.alert_instances WHERE fingerprint = 'f'`, schema)).Scan(&visible); err != nil {
			return err
		}
		for _, e := range ch.Events {
			if _, err := tx.ExecContext(ctx, insert, string(e.Transition)+" "+e.Fingerprint); err != nil {
				return err
			}
		}
		return nil
	})
	if err := hooked.Apply(ctx, alerting.Changes{Upsert: []alerting.Instance{in}, Events: []alerting.Event{ev}}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(seen) != 1 || seen[0].Transition != alerting.TransitionFiring || seen[0].Fingerprint != "f" {
		t.Errorf("hook saw events %+v, want the one firing transition", seen)
	}
	if visible != 1 {
		t.Errorf("hook saw %d instances on tx, want the 1 Apply had just written", visible)
	}
	if n := sideRows(); n != 1 {
		t.Errorf("side rows = %d, want the hook's 1 committed with the transition", n)
	}
}

// A hook's error rolls the whole Apply back: no instance, no event, and none of
// the hook's own writes persist, and Apply returns the error wrapped.
func TestStore_TxHookErrorRollsBackApply(t *testing.T) {
	st, db, schema := newStore(t)
	ctx := context.Background()
	insert, sideRows := sideTable(t, db, schema)

	boom := errors.New("boom")
	hooked := st.WithTxHook(func(ctx context.Context, tx *sql.Tx, _ alerting.Changes) error {
		if _, err := tx.ExecContext(ctx, insert, "doomed"); err != nil {
			return err
		}
		return boom
	})
	err := hooked.Apply(ctx, alerting.Changes{
		Upsert: []alerting.Instance{instance("o", "e", "r", "f", alerting.StateFiring)},
		Events: []alerting.Event{event("o", "e", "r", "f", alerting.TransitionFiring, t0)},
	})
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "pgstore: tx hook") {
		t.Fatalf("Apply = %v, want pgstore: tx hook wrapping the hook's error", err)
	}
	if got, err := st.LoadOwner(ctx, "o"); err != nil || len(got) != 0 {
		t.Errorf("instances after the failed Apply = %+v (%v), want none", got, err)
	}
	if evs, err := st.Events(ctx, alerting.EventQuery{Owner: "o"}); err != nil || len(evs) != 0 {
		t.Errorf("events after the failed Apply = %+v (%v), want none", evs, err)
	}
	if n := sideRows(); n != 0 {
		t.Errorf("side rows = %d, want the hook's write rolled back", n)
	}
}

// WithTxHook leaves the store it was called on alone, and hooks run in the
// order they were added; an earlier hook's error stops the later ones.
func TestStore_WithTxHookCopiesAndOrders(t *testing.T) {
	st, _, _ := newStore(t)
	ctx := context.Background()

	var order []string
	hook := func(name string, err error) TxHook {
		return func(context.Context, *sql.Tx, alerting.Changes) error {
			order = append(order, name)
			return err
		}
	}
	first := st.WithTxHook(hook("a", nil))
	both := first.WithTxHook(hook("b", nil))
	other := first.WithTxHook(hook("c", nil))

	for _, tc := range []struct {
		store *Store
		want  string
	}{
		{st, ""},
		{first, "a"},
		{both, "a,b"},
		{other, "a,c"},
	} {
		order = nil
		if err := tc.store.Apply(ctx, alerting.Changes{}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(order, ","); got != tc.want {
			t.Errorf("hooks run = %q, want %q", got, tc.want)
		}
	}

	order = nil
	stop := errors.New("stop")
	if err := st.WithTxHook(hook("x", stop)).WithTxHook(hook("y", nil)).Apply(ctx, alerting.Changes{}); !errors.Is(err, stop) {
		t.Fatalf("Apply = %v, want the first hook's error", err)
	}
	if got := strings.Join(order, ","); got != "x" {
		t.Errorf("hooks run = %q, want only x", got)
	}
}
