// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// The machine registry keeps the guards of the repository methods it
// replaces: a missing id, an incomplete lifecycle update or a non-positive
// stale threshold fails before any query, and a handle with no database fails
// every call.
func TestDaemonRegistryRefusesIncompleteCalls(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	require.EqualError(t, r.UpsertDaemon(ctx, nil), "daemon cannot be nil")
	require.EqualError(t, r.UpsertDaemon(ctx, &db.Daemon{UserID: "u1"}), "daemon ID cannot be empty")
	require.EqualError(t, r.UpsertDaemon(ctx, &db.Daemon{ID: "d1"}), "daemon user ID cannot be empty")
	require.EqualError(t, r.UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: "d1", UserID: "u1"}), "daemon attachment requires source")

	// ChangedAt is the ordering key the lifecycle guard compares against: a
	// zero one would make every later event look newer.
	_, err := r.ApplyDaemonLifecycle(ctx, db.DaemonLifecycleUpdate{Phase: "ready", ChangedAt: time.Now().UTC()})
	require.EqualError(t, err, "daemon ID cannot be empty")
	_, err = r.ApplyDaemonLifecycle(ctx, db.DaemonLifecycleUpdate{DaemonID: "d1", Phase: "ready"})
	require.EqualError(t, err, "lifecycle changed_at cannot be zero")

	_, err = r.IsDaemonIDAttached(ctx, "", time.Minute)
	require.EqualError(t, err, "daemon ID cannot be empty")
	_, err = r.ListDaemonsByUserID(ctx, "")
	require.EqualError(t, err, "user ID cannot be empty")
	_, err = r.ListAttachedDaemonIDsForUser(ctx, "", time.Minute)
	require.EqualError(t, err, "user ID cannot be empty")
	_, err = r.DaemonLastSeenAt(ctx, "u1", "")
	require.EqualError(t, err, "daemon last-seen lookup requires user ID and daemon ID")
	require.EqualError(t, WithRepo(repo).SetDefaultDaemon(ctx, "", "d1"), "user ID cannot be empty")

	_, err = Reads{}.ListDaemonsByUserID(ctx, "u1")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = Reads{}.IsDaemonIDAttached(ctx, "d1", time.Minute)
	require.ErrorIs(t, err, ErrNoDatabase)
	require.ErrorIs(t, WithRepo(nil).SetDefaultDaemon(ctx, "u1", "d1"), ErrNoDatabase)
}

// A non-positive stale threshold is a caller bug, not a request to delete the
// whole lease table: it is refused and a live lease survives it.
func TestDeleteStaleDaemonAttachmentsRefusesANonPositiveThreshold(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	user, id := "u-"+uuid.NewString(), uuid.NewString()
	require.NoError(t, r.UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user}))
	require.NoError(t, r.UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: user, Source: db.DaemonAttachmentSourceInbound}))

	_, err := r.DeleteStaleDaemonAttachments(ctx, 0)
	require.EqualError(t, err, "stale threshold must be positive")
	attached, err := r.IsDaemonIDAttached(ctx, id, time.Minute)
	require.NoError(t, err)
	require.True(t, attached, "a zero threshold wiped a live lease")

	ids, err := r.ListAttachedDaemonIDsForUser(ctx, user, time.Minute)
	require.NoError(t, err)
	require.Equal(t, []string{id}, ids)
	anyAttached, err := r.IsDaemonAttached(ctx, user, time.Minute)
	require.NoError(t, err)
	require.True(t, anyAttached)
}

// toolexec's router finds the lease read that MachineHealth needs only by
// asserting its DaemonRecords for it, so a store without it still compiles
// and silently reports every machine healthy. The reads it is now handed
// answer it, and read the health the gateway stored on the lease.
func TestReadsAnswerTheLeaseReadTheRouterAssertsFor(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	user, id := "u-"+uuid.NewString(), uuid.NewString()
	require.NoError(t, Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user}))
	require.NoError(t, Of(repo).UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: user, Source: db.DaemonAttachmentSourceInbound}))

	type attachmentReader interface {
		ListFreshDaemonAttachmentsForUser(ctx context.Context, userID string, staleThreshold time.Duration) ([]*db.DaemonAttachment, error)
	}
	for name, records := range map[string]any{"Of": Of(repo), "WithRepo": WithRepo(repo)} {
		reader, ok := records.(attachmentReader)
		require.True(t, ok, "%s lost the lease read", name)
		atts, err := reader.ListFreshDaemonAttachmentsForUser(ctx, user, time.Minute)
		require.NoError(t, err)
		require.Len(t, atts, 1, name)
		require.Equal(t, id, atts[0].DaemonID)
	}
}

// Every machine-registry read keyed by a user answers only that user's
// machines: another user's machine, lease, disk state and model inventory
// never appear in them.
func TestDaemonRegistryReadsAreTheirOwnersOnly(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)
	mine, theirs := "u-"+uuid.NewString(), "u-"+uuid.NewString()
	fingerprint := "fp-" + uuid.NewString()
	myID, theirID := uuid.NewString(), uuid.NewString()
	for id, user := range map[string]string{myID: mine, theirID: theirs} {
		require.NoError(t, r.UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: user, MachineFingerprint: &fingerprint}))
		require.NoError(t, r.UpsertDaemonAttachment(ctx, &db.DaemonAttachment{DaemonID: id, UserID: user, Source: db.DaemonAttachmentSourceInbound}))
		require.NoError(t, r.SetDaemonStorageState(ctx, id, `{"free":1}`))
		require.NoError(t, store.SetDaemonLocalModels(ctx, repo.ORM(), id, `[]`))
	}

	daemons, err := r.ListDaemonsByUserID(ctx, mine)
	require.NoError(t, err)
	require.Len(t, daemons, 1)
	require.Equal(t, myID, daemons[0].ID)
	byPrint, err := r.ListDaemonsByMachineFingerprint(ctx, mine, fingerprint)
	require.NoError(t, err)
	require.Len(t, byPrint, 1)
	require.Equal(t, myID, byPrint[0].ID)
	ids, err := r.ListAttachedDaemonIDsForUser(ctx, mine, time.Minute)
	require.NoError(t, err)
	require.Equal(t, []string{myID}, ids)
	fresh, err := r.ListFreshDaemonAttachmentsForUser(ctx, mine, time.Minute)
	require.NoError(t, err)
	require.Len(t, fresh, 1)
	require.Equal(t, myID, fresh[0].DaemonID)
	states, err := r.ListDaemonStorageState(ctx, mine)
	require.NoError(t, err)
	require.Equal(t, map[string]string{myID: `{"free":1}`}, states)
	models, err := r.ListDaemonLocalModels(ctx, mine)
	require.NoError(t, err)
	require.Equal(t, map[string]string{myID: `[]`}, models)
	seen, err := r.DaemonLastSeenAt(ctx, mine, theirID)
	require.NoError(t, err)
	require.True(t, seen.IsZero(), "another user's machine was seen")
}
