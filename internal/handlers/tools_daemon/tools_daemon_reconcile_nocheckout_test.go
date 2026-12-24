// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A project with no checkout is no machine's: a connecting machine's
// reconcile never probes its path, records it, or reports it missing, even
// when a folder happens to be there.
func TestReconcileSkipsAProjectWithNoCheckout(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	const userID = "reconcile-nocheckout-user"
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	now := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	p := &db.Project{ID: uuid.NewString(), UserID: userID, Name: "GTM", Path: "/reliant/no-checkout/" + uuid.NewString(),
		NoCheckout: true, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, p))

	var probed []string
	check := func(_ context.Context, path string) (projectPathState, error) {
		probed = append(probed, path)
		return projectPathState{Exists: true}, nil
	}
	missing, added, err := reconcileProjectDaemons(ctx, reconcileStore{rowreads.WithRepo(repo), store.NewProjectDaemonDetachmentExtStore(repo.ORM()), store.NewProjectExtStore(repo.ORM()), store.NewProjectDaemonExtStore(repo.ORM())}, daemonID, userID, nil, "", check)
	require.NoError(t, err)
	assert.Empty(t, probed)
	assert.Empty(t, missing)
	assert.Empty(t, added)
	rows, err := rowreads.Of(repo).ListProjectDaemonsForProject(ctx, p.ID)
	require.NoError(t, err)
	assert.Empty(t, rows)
}
