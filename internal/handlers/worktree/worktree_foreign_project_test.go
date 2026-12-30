// Copyright (c) 2026 Reliant Labs

package worktree_test

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
)

// No worktree is created in, or imported into, a project the caller does not
// own.
func TestCreateAndImportWorktree_RefuseAnotherPersonsProject(t *testing.T) {
	t.Parallel()
	svc := newOwnedWorktreeService(t)

	_, err := svc.CreateWorktree(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.CreateWorktreeRequest{
		ProjectId: "p-2", Name: "feature", Branch: "feature",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))

	_, err = svc.ImportWorktree(worktree.AuthedContext(t), connect.NewRequest(&reliantv1.ImportWorktreeRequest{
		ProjectId: "p-2", Path: "/elsewhere",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}
