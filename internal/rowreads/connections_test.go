// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// The connection, access-snapshot and tool-grant reads keep the answers and
// guards the facade gave: a connection the user does not own is
// core.ErrConnectionNotFound, no fresh snapshot is "", a revocation that names
// nothing fails wrapped, and an empty chat fails before the query.
func TestConnectionAndGrantReads(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := Of(repo)

	_, err := r.GetConnection(ctx, "u", "missing")
	require.ErrorIs(t, err, core.ErrConnectionNotFound)
	_, err = r.DefaultConnection(ctx, "u", "github")
	require.ErrorIs(t, err, core.ErrConnectionNotFound)

	subject, err := r.GetIntegrationAccessSubject(ctx, "u", "github", time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Empty(t, subject)

	n, err := r.RevokeIntegrationAccess(ctx, "github", core.IntegrationAccessRevocation{AccountKey: "100"})
	require.NoError(t, err)
	require.Zero(t, n)
	_, err = r.RevokeIntegrationAccess(ctx, "github", core.IntegrationAccessRevocation{})
	require.ErrorContains(t, err, "revoke integration access: ")

	_, err = r.ListToolGrants(ctx, "")
	require.EqualError(t, err, "chat ID cannot be empty")
	grants, err := r.ListToolGrants(ctx, "no-such-chat")
	require.NoError(t, err)
	require.Empty(t, grants)

	var none Reads
	_, err = none.GetConnection(ctx, "u", "c")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = none.DefaultConnection(ctx, "u", "github")
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = none.GetIntegrationAccessSubject(ctx, "u", "github", time.Now())
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = none.RevokeIntegrationAccess(ctx, "github", core.IntegrationAccessRevocation{AccountKey: "100"})
	require.ErrorIs(t, err, ErrNoDatabase)
	_, err = none.ListToolGrants(ctx, "c")
	require.ErrorIs(t, err, ErrNoDatabase)
}
