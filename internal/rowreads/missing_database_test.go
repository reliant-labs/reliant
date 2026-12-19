// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// Every constructor preserves the missing-database behavior, including when
// an interface holds a typed nil or a repository with no client.
func TestWorkflowAndStatusStoresWithoutDatabase(t *testing.T) {
	for _, tc := range []struct {
		name       string
		makeStores func() (Workflows, Statuses)
	}{
		{"nil repo", func() (Workflows, Statuses) {
			return WorkflowsOf(nil), StatusesOf(nil)
		}},
		{"zero repo", func() (Workflows, Statuses) {
			repo := &db.TestDB{}
			return WorkflowsOf(repo), StatusesOf(repo)
		}},
		{"publishing zero repo", func() (Workflows, Statuses) {
			r := Publishing(&db.TestDB{}, nil)
			return r.Workflows, r.Statuses
		}},
		{"publishing typed nil repo", func() (Workflows, Statuses) {
			r := Publishing((*db.TestDB)(nil), nil)
			return r.Workflows, r.Statuses
		}},
		{"nil handle", func() (Workflows, Statuses) {
			return WorkflowsPublishing(nil, nil), statusesOf(nil, nil)
		}},
		{"zero repo handle", func() (Workflows, Statuses) {
			repo := &db.TestDB{}
			return WorkflowsPublishing(repo, nil), statusesOf(repo, nil)
		}},
		{"typed nil repo handle", func() (Workflows, Statuses) {
			var repo *db.TestDB
			return WorkflowsPublishing(repo, nil), statusesOf(repo, nil)
		}},
		{"typed nil client handle", func() (Workflows, Statuses) {
			var client *orm.Client
			return WorkflowsPublishing(client, nil), statusesOf(client, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, s := tc.makeStores()
			ctx := context.Background()
			_, err := w.ListRootWorkflows(ctx, "c")
			require.ErrorIs(t, err, ErrNoDatabase)
			_, err = w.GetWorkflowCheckpoint(ctx, "w")
			require.ErrorIs(t, err, ErrNoDatabase)
			require.ErrorIs(t, w.CreateWorkflow(ctx, &db.Workflow{}), ErrNoDatabase)
			require.ErrorIs(t, w.DeleteWorkflowCheckpoint(ctx, "w"), ErrNoDatabase)
			require.ErrorIs(t, s.UpdateWorkflowStatus(ctx, "w", db.Active()), ErrNoDatabase)
			_, err = s.UpdateThreadStatus(ctx, "t", db.ThreadStatusRunning, nil)
			require.ErrorIs(t, err, ErrNoDatabase)
			s.EnsureWorkflowRunning(ctx, "w", "c") // No-error API is a no-op.
		})
	}
}
