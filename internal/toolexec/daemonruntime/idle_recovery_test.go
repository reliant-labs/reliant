// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"testing"
	"time"
)

// On a build machine three chats' scratch directories (20G, 16G, ...) were
// held for a week by "workspace has active daemon work": work admitted days
// ago and never released, from runs stuck "running". The idle reclaim's
// lease passes over work admitted before its stale cutoff; every other lease,
// and the idle lease for fresh work, still waits for it.
func TestIdleRecoveryStaleAdmittedWorkDoesNotHold(t *testing.T) {
	g, _ := gateWithRegistry()
	now := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return now }
	scratch := t.TempDir()

	// Unknown scope: it conflicts with every lease.
	stuck, err := g.begin(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stuck()
	now = now.Add(49 * time.Hour)
	staleBefore := now.Add(-48 * time.Hour)

	if lease, err := g.acquire([]string{scratch}); err == nil {
		lease.Release()
		t.Fatal("a recovery lease ignored work still admitted")
	}
	lease, err := g.acquireSince([]string{scratch}, staleBefore)
	if err != nil {
		t.Fatalf("work admitted 49h ago held an idle scratch directory: %v", err)
	}
	if err := lease.Check(context.Background()); err != nil {
		t.Fatalf("its check: %v", err)
	}
	lease.Release()

	// Work admitted an hour ago holds it, for the idle lease too.
	now = now.Add(time.Hour)
	fresh, err := g.beginIn(scratch)
	if err != nil {
		t.Fatal(err)
	}
	if lease, err := g.acquireSince([]string{scratch}, now.Add(-48*time.Hour)); err == nil {
		lease.Release()
		t.Fatal("fresh work in the directory did not hold it")
	}
	fresh()
	if _, ok := g.staleLogged[1]; !ok {
		t.Fatal("the stale work was not logged")
	}
}

// A managed background process or terminal session started in the directory
// holds it only while it shows life within the stale window: one of a chat
// whose run is stuck "running" is never stopped by the background reaper.
func TestIdleRecoveryStaleManagedWorkDoesNotVeto(t *testing.T) {
	for _, kind := range []string{"background process", "terminal session"} {
		t.Run(kind, func(t *testing.T) {
			g, reg := gateWithRegistry()
			now := time.Date(2026, time.November, 28, 12, 0, 0, 0, time.UTC)
			g.now = func() time.Time { return now }
			scratch := t.TempDir()
			staleBefore := now.Add(-48 * time.Hour)

			reg.set(managedWork{kind: kind, dir: scratch, last: now.Add(-49 * time.Hour)})
			if lease, err := g.acquire([]string{scratch}); err == nil {
				lease.Release()
				t.Fatalf("a recovery lease ignored a %s still registered", kind)
			}
			lease, err := g.acquireSince([]string{scratch}, staleBefore)
			if err != nil {
				t.Fatalf("a %s idle 49h held an idle scratch directory: %v", kind, err)
			}
			if err := lease.Check(context.Background()); err != nil {
				t.Fatalf("its check: %v", err)
			}
			// One that shows life again is seen by the next Check.
			reg.set(managedWork{kind: kind, dir: scratch, last: now.Add(-time.Hour)})
			if err := lease.Check(context.Background()); err == nil {
				t.Fatalf("a %s active an hour ago did not veto", kind)
			}
			lease.Release()

			// Unknown activity is never stale.
			reg.set(managedWork{kind: kind, dir: scratch})
			if lease, err := g.acquireSince([]string{scratch}, staleBefore); err == nil {
				lease.Release()
				t.Fatalf("a %s with no activity clock did not veto", kind)
			}
		})
	}
}

// A live process in the directory still holds it, however stale its daemon
// work: the stale cutoff passes over bookkeeping, never process inspection.
func TestIdleRecoveryProcessUseStillHolds(t *testing.T) {
	g, _ := gateWithRegistry()
	scratch := t.TempDir()
	g.processUse = func(context.Context, []string) error { return errRecoveryAdmission }
	lease, err := g.acquireSince([]string{scratch}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if err := lease.Check(context.Background()); err == nil {
		t.Fatal("a process in the directory did not hold it")
	}
}
