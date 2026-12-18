// Copyright (c) 2026 Reliant Labs
package db

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// TestDaemonAttachmentUpgrade: the restart a heartbeat reports is stored on
// the lease and read back by both attachment reads (the registry's fresh list,
// and the all-leases list); the restart's own new session starts with none;
// and with no lease the write is a no-op, not an error.
func TestDaemonAttachmentUpgrade(t *testing.T) {
	t.Parallel()

	repo, rawDB, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()

	const userID = "upgrade-test-user"
	const daemonID = "upgrade-test-daemon"
	clean := func() {
		_, _ = rawDB.Exec(`DELETE FROM daemon_attachment WHERE user_id = $1`, userID)
	}
	clean()
	t.Cleanup(clean)

	draining := DaemonUpgrade{
		State: "updating", Detail: "restarting at its owner's request",
		Deadline: time.Date(2026, 12, 10, 20, 44, 51, 0, time.UTC),
	}
	if err := store.SetDaemonAttachmentUpgrade(ctx, repo.ORM(), daemonID, draining); err != nil {
		t.Fatalf("SetDaemonAttachmentUpgrade without a lease: %v", err)
	}

	attach := func() {
		t.Helper()
		if err := upsertDaemonAttachment(ctx, repo, &DaemonAttachment{DaemonID: daemonID, UserID: userID, Source: DaemonAttachmentSourceInbound}); err != nil {
			t.Fatalf("UpsertDaemonAttachment: %v", err)
		}
	}
	readFresh := func() DaemonUpgrade {
		t.Helper()
		fresh, err := listFreshDaemonAttachmentsForUser(ctx, repo, userID, time.Minute)
		if err != nil || len(fresh) != 1 {
			t.Fatalf("ListFreshDaemonAttachmentsForUser = %d rows, %v; want 1", len(fresh), err)
		}
		return fresh[0].Upgrade
	}
	readAll := func() DaemonUpgrade {
		t.Helper()
		all, err := listAllDaemonAttachments(ctx, repo)
		if err != nil {
			t.Fatalf("ListAllDaemonAttachments: %v", err)
		}
		for _, a := range all {
			if a.DaemonID == daemonID {
				return a.Upgrade
			}
		}
		t.Fatalf("no lease for %s", daemonID)
		return DaemonUpgrade{}
	}
	same := func(got, want DaemonUpgrade) bool {
		return got.State == want.State && got.Detail == want.Detail && got.Deadline.Equal(want.Deadline)
	}

	// An old writer omits every new column: the migration's defaults must
	// expose no restart independently of the new upsert's explicit reset.
	_, err := rawDB.Exec(`INSERT INTO daemon_attachment (daemon_id, user_id, source)
		VALUES ($1, $2, $3)`, daemonID, userID, DaemonAttachmentSourceInbound)
	if err != nil {
		t.Fatalf("old-writer insert: %v", err)
	}
	if got := readAll(); got != (DaemonUpgrade{}) {
		t.Fatalf("migration defaults = %+v, want none", got)
	}

	attach()
	if got := readFresh(); got != (DaemonUpgrade{}) {
		t.Fatalf("upgrade of a new lease = %+v, want none", got)
	}

	if err := store.SetDaemonAttachmentUpgrade(ctx, repo.ORM(), daemonID, draining); err != nil {
		t.Fatalf("SetDaemonAttachmentUpgrade: %v", err)
	}
	if got := readFresh(); !same(got, draining) {
		t.Fatalf("fresh read = %+v, want %+v", got, draining)
	}
	if got := readAll(); !same(got, draining) {
		t.Fatalf("all-leases read = %+v, want %+v", got, draining)
	}

	// The zero value clears it.
	if err := store.SetDaemonAttachmentUpgrade(ctx, repo.ORM(), daemonID, DaemonUpgrade{}); err != nil {
		t.Fatalf("clearing: %v", err)
	}
	if got := readFresh(); got != (DaemonUpgrade{}) {
		t.Fatalf("after clearing = %+v, want none", got)
	}

	// The restart ends the stream; the new session starts with none.
	if err := store.SetDaemonAttachmentUpgrade(ctx, repo.ORM(), daemonID, draining); err != nil {
		t.Fatalf("SetDaemonAttachmentUpgrade: %v", err)
	}
	attach()
	if got := readFresh(); got != (DaemonUpgrade{}) {
		t.Fatalf("upgrade after re-attach = %+v, want none", got)
	}
}
