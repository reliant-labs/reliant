package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// UpdateProjectMCPConfigs changes the MCP configs alone, moves the version
// cached readers compare, and writes nothing when the change fails or the
// project has no record.
func TestUpdateProjectMCPConfigs(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const projectID = storetest.SeedProjectID
	before, after, skills := `{"project":"a"}`, `{"project":"b"}`, `[{"name":"kept"}]`
	require.NoError(t, store.UpsertProjectConfigRecord(ctx, env.ORM, &core.ProjectConfigRecord{
		ProjectID: projectID, DaemonID: "daemon-1", MCPConfigs: &before, ProjectSkillsJSON: &skills,
	}))
	read := func() (*core.ProjectConfigRecord, string) {
		t.Helper()
		record, err := store.GetProjectConfigRecord(ctx, env.ORM, projectID)
		require.NoError(t, err)
		version, err := store.GetProjectConfigVersion(ctx, env.ORM, projectID)
		require.NoError(t, err)
		return record, version
	}
	first, firstVersion := read()

	refused := errors.New("refused")
	require.ErrorIs(t, store.UpdateProjectMCPConfigs(ctx, env.ORM, projectID, func(*string) (*string, error) { return &after, refused }), refused)
	unchanged, version := read()
	require.Equal(t, first, unchanged)
	require.Equal(t, firstVersion, version)

	require.NoError(t, store.UpdateProjectMCPConfigs(ctx, env.ORM, projectID, func(stored *string) (*string, error) {
		require.Equal(t, before, *stored)
		return &after, nil
	}))
	changed, version := read()
	require.NotEqual(t, firstVersion, version)
	require.True(t, changed.PushedAt.After(first.PushedAt), "a sync made before the change does not replace it")
	require.True(t, changed.UpdatedAt.After(first.UpdatedAt))
	want := *first
	want.MCPConfigs, want.PushedAt, want.UpdatedAt = &after, changed.PushedAt, changed.UpdatedAt
	require.Equal(t, &want, changed)

	err := store.UpdateProjectMCPConfigs(ctx, env.ORM, "no-such-project", func(*string) (*string, error) {
		t.Error("a project without a record has nothing to change")
		return nil, nil
	})
	require.True(t, svcerr.IsNotFound(err), "err = %v", err)
}
