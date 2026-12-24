// Copyright (c) 2025 Reliant Labs
package pipelinestore

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// The pipeline's queries this package serves, which the deleted facade once
// carried.
var pipelineQueries = []string{
	"GetPipelineRepo", "GetPipelineRepoByRepository", "ListEnrolledPipelineRepos", "UpsertPipelineRepo",
	"SetPipelineRepoMode", "SetPipelineRepoQueueState", "SetPipelineRepoConfig",
	"GetPRRecordByNumber", "GetPRRecordByMergeCommit", "RecordPipelineRepoConfig", "SetPipelineRepoConfigError",
	"SetPipelineRepoConfigPending", "ListDuePipelineConfigReads", "ClaimPipelineConfigRead", "DeferPipelineConfigRead",
	"ListPipelineReposByRepository", "FreshIntegrationAccessByLabel", "CountPRPipelinesByState",
	"ListActiveQueueEntries", "CurrentQueueBatch",
}

// Every consumer that was handed a rowreads.Repo and is now handed a Repo
// keeps every method it had with the same signature, and gains the
// pipeline's queries; of *db.TestDB's it keeps all but the pool's, which
// rowreads.Repo does not carry either.
func TestRepoKeepsTheRowReadsAndAddsThePipelineQueries(t *testing.T) {
	wrapped := reflect.TypeOf(Repo{})
	rows := reflect.TypeOf(rowreads.Repo{})
	for _, from := range []reflect.Type{reflect.TypeOf(&db.TestDB{}), rows} {
		for i := 0; i < from.NumMethod(); i++ {
			m := from.Method(i)
			if _, onRows := rows.MethodByName(m.Name); !onRows {
				continue // a pool method (rowreads' poolMethods)
			}
			w, ok := wrapped.MethodByName(m.Name)
			require.True(t, ok, "pipelinestore.Repo lost %s's method %s", from, m.Name)
			require.Equal(t, m.Type.NumIn(), w.Type.NumIn(), "pipelinestore.Repo changed the signature of %s", m.Name)
			for j := 1; j < m.Type.NumIn(); j++ {
				require.Equal(t, m.Type.In(j), w.Type.In(j), "pipelinestore.Repo changed the signature of %s", m.Name)
			}
			require.Equal(t, m.Type.NumOut(), w.Type.NumOut(), "pipelinestore.Repo changed the signature of %s", m.Name)
			for j := 0; j < m.Type.NumOut(); j++ {
				require.Equal(t, m.Type.Out(j), w.Type.Out(j), "pipelinestore.Repo changed the signature of %s", m.Name)
			}
		}
	}
	bare := reflect.TypeOf(&db.TestDB{})
	for _, name := range pipelineQueries {
		_, ok := wrapped.MethodByName(name)
		require.True(t, ok, "pipelinestore.Repo has no %s", name)
		_, ok = bare.MethodByName(name)
		require.False(t, ok, "*db.TestDB has %s: the pipeline's queries are this package's", name)
	}
}

// The wrapped repository enrols a repository and reads it back through the
// generated stores, and the shared row reads still answer beside them.
func TestWithRepoEnrolsAndReads(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	r := WithRepo(repo)
	// Through the embedded Stores by name: were rowreads.Repo to gain these
	// methods, r.UpsertPipelineRepo would stop compiling (an ambiguous
	// selector) before the method-set test above could say why.
	stores := r.Stores

	enrolled, err := stores.UpsertPipelineRepo(ctx, core.PipelineRepoEnrolment{
		OrgID: "org-1", ProjectID: "test-project", Provider: "github", AccountKey: "inst-1",
		RepositoryID: "42", Repository: "acme/widgets", CreatedByUserID: "test-user",
	})
	require.NoError(t, err)
	got, err := stores.GetPipelineRepoByRepository(ctx, "github", "42")
	require.NoError(t, err)
	require.Equal(t, enrolled.ID, got.ID)
	listed, err := New(repo.ORM()).ListPipelineReposByRepository(ctx, "github", "acme/widgets")
	require.NoError(t, err)
	require.Len(t, listed, 1)

	project, err := r.GetProject(ctx, "test-project")
	require.NoError(t, err)
	require.Equal(t, "test-project", project.ID)
}
