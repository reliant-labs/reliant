// Copyright (c) 2026 Reliant Labs
package store_test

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

// WithDueWaits hands fn the due open waits and the database's clock, and
// commits what fn writes with the claim, or rolls it all back.
func TestWithDueWaitsCommitsOrRollsBackWithTheClaim(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	past := time.Now().Add(-time.Minute).UTC()
	mustInsertWait(t, env, openWait("w_due", "chat-1", "org-1", "call-1", past))
	mustInsertWait(t, env, openWait("w_later", "chat-1", "org-1", "call-2", past.Add(time.Hour)))

	boom := errors.New("scan failed")
	err := store.WithDueWaits(ctx, env.ORM, 10, func(ctx context.Context, now time.Time, due []*core.Wait) error {
		if len(due) != 1 || due[0].ID != "w_due" {
			t.Fatalf("due = %v, want w_due alone", due)
		}
		if _, err := store.ResolveWait(ctx, env.ORM, "w_due", core.WaitOutcomeMet, nil); err != nil {
			t.Fatal(err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the scan's", err)
	}
	if w, _ := store.GetWait(ctx, env.ORM, "w_due"); w.State != core.WaitOpen {
		t.Fatalf("after a failed scan w_due is %s, want open (rolled back)", w.State)
	}

	var sawNow time.Time
	err = store.WithDueWaits(ctx, env.ORM, 10, func(ctx context.Context, now time.Time, due []*core.Wait) error {
		sawNow = now
		_, err := store.ResolveWait(ctx, env.ORM, "w_due", core.WaitOutcomeMet, json.RawMessage(`{"met":[]}`))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if sawNow.IsZero() || time.Since(sawNow) > time.Minute {
		t.Fatalf("now = %v, want the database's", sawNow)
	}
	if w, _ := store.GetWait(ctx, env.ORM, "w_due"); w.State != core.WaitResolved {
		t.Fatalf("w_due is %s, want resolved", w.State)
	}

	called := false
	if err := store.WithDueWaits(ctx, env.ORM, 10, func(context.Context, time.Time, []*core.Wait) error {
		called = true
		return nil
	}); err != nil || called {
		t.Fatalf("nothing due: err=%v called=%v; want fn not called", err, called)
	}
}

// DeferOwnerWaits moves one owner's open waits due before the reset to it,
// never past a wait's deadline, and leaves later ones, other owners' and the
// rows another scan holds.
func TestDeferOwnerWaits(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	now := time.Now().UTC().Truncate(time.Microsecond)
	until := now.Add(20 * time.Minute)
	soon := openWait("w_soon", "chat-1", "org-1", "call-1", now.Add(time.Minute))
	tight := openWait("w_tight", "chat-1", "org-1", "call-2", now.Add(time.Minute))
	tight.Deadline = now.Add(10 * time.Minute)
	late := openWait("w_late", "chat-1", "org-1", "call-3", now.Add(time.Hour))
	other := openWait("w_other", "chat-1", "org-1", "call-4", now.Add(time.Minute))
	other.UserID = "someone-else"
	held := openWait("w_held", "chat-1", "org-1", "call-5", now.Add(-time.Minute))
	for _, w := range []*core.Wait{soon, tight, late, other, held} {
		mustInsertWait(t, env, w)
	}

	// Another scan holds w_held (the only due one) while this runs.
	locked := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- store.WithDueWaits(ctx, env.ORM, 10, func(context.Context, time.Time, []*core.Wait) error {
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	n, err := store.DeferOwnerWaits(ctx, env.ORM, storetest.SeedUserID, until)
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("moved %d, want w_soon and w_tight", n)
	}
	for id, want := range map[string]time.Time{
		"w_soon": until, "w_tight": tight.Deadline, "w_late": now.Add(time.Hour),
		"w_other": now.Add(time.Minute), "w_held": now.Add(-time.Minute),
	} {
		w, _ := store.GetWait(ctx, env.ORM, id)
		if w.NextCheckAt == nil || !w.NextCheckAt.Equal(want) {
			t.Errorf("%s next check = %v, want %v", id, w.NextCheckAt, want)
		}
	}
}

// A wait due at once (no next check) is one a rate limit holds back too.
func TestDeferOwnerWaitsMovesAnUnscheduledWait(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	now := time.Now().UTC().Truncate(time.Microsecond)
	until := now.Add(20 * time.Minute)
	w := openWait("w_unscheduled", "chat-1", "org-1", "call-1", now)
	w.NextCheckAt = nil
	mustInsertWait(t, env, w)

	if n, err := store.DeferOwnerWaits(ctx, env.ORM, storetest.SeedUserID, until); err != nil || n != 1 {
		t.Fatalf("moved %d, %v; want the unscheduled wait", n, err)
	}
	got, err := store.GetWait(ctx, env.ORM, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NextCheckAt == nil || !got.NextCheckAt.Equal(until) {
		t.Errorf("next check = %v, want %v", got.NextCheckAt, until)
	}
}

// CountOpenWaitsByKind counts open waits per stored condition kind, a wait
// once under each of its kinds.
func TestCountOpenWaitsByKind(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	due := time.Now().Add(time.Hour).UTC()
	two := openWait("w_two", "chat-1", "org-1", "call-1", due)
	two.Conditions = json.RawMessage(`[{"timeAt":{"at":"2026-12-20T00:00:00Z"}},{"timeAt":{"at":"2026-12-21T00:00:00Z"}},{"githubPush":{"repository":"o/r","repositoryId":"42","ref":"refs/tags/v*"}}]`)
	mustInsertWait(t, env, two)
	mustInsertWait(t, env, openWait("w_one", "chat-1", "org-1", "call-2", due))
	mustInsertWait(t, env, openWait("w_closed", "chat-1", "org-1", "call-3", due))
	if _, err := store.CancelWait(ctx, env.ORM, "w_closed", "agent", "done"); err != nil {
		t.Fatal(err)
	}

	got, err := store.CountOpenWaitsByKind(ctx, env.ORM)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["timeAt"] != 2 || got["githubPush"] != 1 {
		t.Fatalf("counts = %v, want timeAt 2, githubPush 1", got)
	}
}
