// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// sourceStore is a run row's workflow source, and a store whose writes can
// be made to fail.
type sourceStore struct {
	*MockWorkflowStatusStore
	row      *db.RunWorkflowSource
	failFrom int // writes numbered from this one (1-based) fail; 0: none fail
	writes   int
	readErr  error
}

func (s *sourceStore) RecordRunWorkflowSource(_ context.Context, _ string, src db.RunWorkflowSource) (bool, error) {
	s.writes++
	if s.failFrom > 0 && s.writes >= s.failFrom {
		return false, errors.New("store down")
	}
	s.row = &src
	return true, nil
}

func (s *sourceStore) GetRunWorkflowSource(context.Context, string) (*db.RunWorkflowSource, error) {
	return s.row, s.readErr
}

// A run's source is recorded best-effort, except that an approved closure
// digest must not outlive the definitions it was computed from: when the
// write that replaces it fails, the digest is cleared, and when that cannot
// be done either, the activity fails so it retries.
func TestWorkflowStatus_RecordWorkflowSourceNeverLeavesAStaleDigest(t *testing.T) {
	t.Parallel()
	input := func(digest string) WorkflowStatusInput {
		return WorkflowStatusInput{WorkflowID: "run", Status: "started", WorkflowSource: &db.RunWorkflowSource{
			CatalogPin: "pin2", Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: digest},
		}}
	}
	old := func() *db.RunWorkflowSource {
		return &db.RunWorkflowSource{CatalogPin: "pin1", Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: "wfc1:old"}}
	}
	record := func(s *sourceStore, in WorkflowStatusInput) error {
		return (&WorkflowStatusActivity{repo: s}).recordWorkflowSource(context.Background(), in)
	}

	t.Run("healthy store replaces it", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		require.NoError(t, record(s, input("wfc1:new")))
		assert.Equal(t, "wfc1:new", s.row.Root.ClosureDigest)
	})

	t.Run("failed write of a different digest clears the old one", func(t *testing.T) {
		// The first write fails, the clearing write succeeds.
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		s.failFrom = 1
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce}).recordWorkflowSource(context.Background(), input("wfc1:new")))
		assert.Empty(t, s.row.Root.ClosureDigest, "the stale digest is gone")
		assert.Equal(t, "pin2", s.row.CatalogPin)
	})

	t.Run("failed write of an empty digest clears the old one", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce}).recordWorkflowSource(context.Background(), input("")))
		assert.Empty(t, s.row.Root.ClosureDigest)
	})

	t.Run("a store that cannot even clear fails the activity with the stale error", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old(), failFrom: 1}
		err := record(s, input("wfc1:new"))
		require.Error(t, err)
		var stale *workflowSourceStaleError
		require.ErrorAs(t, err, &stale)
		assert.Equal(t, types.WorkflowSourceStaleErrType, stale.TemporalErrorType())
		retry, again := stale.RetryAfter()
		assert.True(t, again, "retried first: %v", retry)
		assert.Contains(t, err.Error(), "could not record the workflow's definition digest")
		assert.Equal(t, "wfc1:old", s.row.Root.ClosureDigest, "nothing was written, so the activity must retry")
	})

	t.Run("an unreadable row is treated as stale", func(t *testing.T) {
		// The write failed and the row cannot be read to say whether it
		// holds a digest: clear it, and when that fails too, the stale error.
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old(), failFrom: 1, readErr: errors.New("read down")}
		var stale *workflowSourceStaleError
		require.ErrorAs(t, record(s, input("wfc1:new")), &stale)

		s = &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old(), readErr: errors.New("read down")}
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce}).recordWorkflowSource(context.Background(), input("wfc1:new")))
		assert.Empty(t, s.row.Root.ClosureDigest, "cleared without knowing whether it was needed")
	})

	t.Run("failed write that changes nothing is let through", func(t *testing.T) {
		same := func(s *sourceStore) { s.row = old() }
		for name, digest := range map[string]string{"same digest": "wfc1:old"} {
			s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1}
			same(s)
			require.NoError(t, record(s, input(digest)), name)
		}
		// No digest on the row: nothing to go stale.
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1}
		require.NoError(t, record(s, input("wfc1:new")))
		s = &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, failFrom: 1, row: &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release"}}}
		require.NoError(t, record(s, input("wfc1:new")))
	})
}

// onceFailing fails the first write only.
type onceFailing struct{ *sourceStore }

func (o *onceFailing) RecordRunWorkflowSource(ctx context.Context, id string, src db.RunWorkflowSource) (bool, error) {
	o.writes++
	if o.writes == 1 {
		return false, errors.New("store down")
	}
	o.row = &src
	return true, nil
}

// The record path runs even when the "started" status write itself failed:
// the row may exist with an earlier digest (a retried or restarted start), and
// the activity must not report success over it. A failure of the status write
// alone, with nothing stale at risk, is reported as before.
func TestWorkflowStatus_StartedRecordsTheSourceEvenWhenTheStatusWriteFails(t *testing.T) {
	t.Parallel()
	workflows := &MockWorkflowRuns{
		LoadWorkflowFunc: func(context.Context, string) (*core.Workflow, error) {
			return &core.Workflow{ID: "run", Status: db.Completed()}, nil
		},
	}
	build := func(s *sourceStore) *WorkflowStatusActivity {
		s.UpdateWorkflowStatusFunc = func(context.Context, string, db.WorkflowStatus) error { return errors.New("status write failed") }
		s.CreateChatUpdateFunc = func(context.Context, string, reliantv1.ChatUpdateType, string, string) error { return nil }
		return NewWorkflowStatusActivity(WorkflowStatusDeps{
			Repo: s, Triggers: &MockStatusTriggers{}, Runs: &MockRunRecords{}, Workflows: workflows, RunEvents: runevents.NewStore(nil),
		})
	}
	in := WorkflowStatusInput{
		ChatID: "chat", WorkflowID: "run", WorkflowName: "release", Status: "started", Thread: "run",
		WorkflowSource: &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: "wfc1:new"}},
	}
	stale := func() *db.RunWorkflowSource {
		return &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: "wfc1:old"}}
	}

	t.Run("the source is recorded over the failed status write", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: stale()}
		_, err := build(s).Execute(context.Background(), in)
		require.NoError(t, err)
		assert.Equal(t, "wfc1:new", s.row.Root.ClosureDigest)
	})

	t.Run("a stale digest that cannot be cleared fails the activity with the stale error", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: stale(), failFrom: 1}
		out, err := build(s).Execute(context.Background(), in)
		var staleErr *workflowSourceStaleError
		require.ErrorAs(t, err, &staleErr)
		assert.False(t, out.Success)
		assert.Equal(t, "wfc1:old", s.row.Root.ClosureDigest)
	})

	t.Run("a stale digest that can be cleared is cleared over the failed status write", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: stale()}
		a := build(s)
		a.repo = &onceFailing{sourceStore: s}
		_, err := a.Execute(context.Background(), in)
		require.NoError(t, err)
		assert.Empty(t, s.row.Root.ClosureDigest)
	})
}
