// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// statements counts the single-row statements run through it.
type statements struct {
	orm.Context
	n int
}

func (s *statements) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	s.n++
	return s.Context.QueryRow(ctx, query, args...)
}

// The write checks its own context window, so a save costs no statement more.
// Only one that finds another window looks again, and it takes no number.
func TestSaveMessageAtomic_ChecksItsWindow(t *testing.T) {
	t.Parallel()
	f := newMsgFixture(t, "chat-window-check")
	ctx := context.Background()
	save := func(id, window string) (*store.AtomicMessageResult, int, error) {
		db := &statements{Context: f.env.ORM}
		w := atomicWrite(f, id, 1)
		w.ContextWindowID = window
		res, err := store.SaveMessageAtomic(ctx, db, w)
		return res, db.n, err
	}
	latest, err := store.GetLatestContextWindow(ctx, f.env.ORM, f.main)
	if err != nil {
		t.Fatal(err)
	}
	first, baseline, err := save("window-1", latest.ID)
	if err != nil {
		t.Fatal(err)
	}

	next := &core.ContextWindow{ID: latest.ID + "-next", ThreadID: f.main, Sequence: latest.Sequence + 1, ParentContextWindowID: &latest.ID, CreatedAt: time.Now().UTC()}
	if _, err := store.InsertContextWindow(ctx, f.env.ORM, next); err != nil {
		t.Fatal(err)
	}
	if _, _, err := save("window-2", latest.ID); !errors.Is(err, store.ErrContextWindowMoved) {
		t.Fatalf("a save into the window before = %v, want ErrContextWindowMoved", err)
	}
	if msg, err := store.FindMessage(ctx, f.env.ORM, "window-2"); err != nil || msg != nil {
		t.Fatalf("the refused message = %+v, %v; want none", msg, err)
	}
	second, n, err := save("window-2", next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if second.Seq != first.Seq+1 || second.Ordinal != first.Ordinal+1 || second.UpdateSeq != first.UpdateSeq+1 {
		t.Fatalf("numbers after a refused save = %+v after %+v, want the next ones", second, first)
	}
	if n != baseline {
		t.Fatalf("a save ran %d statements, then %d", baseline, n)
	}

	// The counter alone is not a window: it was taken and none was opened.
	if _, err := store.AllocateContextWindowSequence(ctx, f.env.ORM, f.main); err != nil {
		t.Fatal(err)
	}
	if _, more, err := save("window-3", next.ID); err != nil || more != baseline+2 {
		t.Fatalf("a save with the counter ahead = %v in %d statements, want %d", err, more, baseline+2)
	}
}
