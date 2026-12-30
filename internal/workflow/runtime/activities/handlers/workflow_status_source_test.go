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
	"github.com/reliant-labs/reliant/internal/dbconn"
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

func (s *sourceStore) RecordWorkflowSource(_ context.Context, _ string, sourceJSON string) (bool, error) {
	s.writes++
	if s.failFrom > 0 && s.writes >= s.failFrom {
		return false, errors.New("store down")
	}
	return s.store(sourceJSON)
}

// store keeps the recorded JSON as the row's source.
func (s *sourceStore) store(sourceJSON string) (bool, error) {
	src, err := db.DecodeRunWorkflowSource(&sourceJSON)
	if err != nil {
		return false, err
	}
	s.row = src
	return true, nil
}

func (s *sourceStore) GetWorkflowSourceJSON(context.Context, string) (*string, error) {
	if s.readErr != nil || s.row == nil {
		return nil, s.readErr
	}
	encoded, err := s.row.Encode()
	return &encoded, err
}

func (s *sourceStore) MarkWorkflowShadowedChildren(context.Context, string) error {
	if s.row != nil {
		s.row.ShadowedChildren = true
	}
	return nil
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
		return (&WorkflowStatusActivity{repo: s, sources: s}).recordWorkflowSource(context.Background(), in)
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
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce, sources: failOnce}).recordWorkflowSource(context.Background(), input("wfc1:new")))
		assert.Empty(t, s.row.Root.ClosureDigest, "the stale digest is gone")
		assert.Equal(t, "pin2", s.row.CatalogPin)
	})

	t.Run("failed write of an empty digest clears the old one", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}, row: old()}
		failOnce := &onceFailing{sourceStore: s}
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce, sources: failOnce}).recordWorkflowSource(context.Background(), input("")))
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
		require.NoError(t, (&WorkflowStatusActivity{repo: failOnce, sources: failOnce}).recordWorkflowSource(context.Background(), input("wfc1:new")))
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

func (o *onceFailing) RecordWorkflowSource(_ context.Context, _ string, sourceJSON string) (bool, error) {
	o.writes++
	if o.writes == 1 {
		return false, errors.New("store down")
	}
	return o.store(sourceJSON)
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
		s.GetThreadFunc = func(context.Context, string) (*db.Thread, error) { return &db.Thread{ID: "run", ChatID: "chat"}, nil }
		s.CreateChatUpdateFunc = func(context.Context, string, reliantv1.ChatUpdateType, string, string) error { return nil }
		return NewWorkflowStatusActivity(WorkflowStatusDeps{
			Repo: s, Triggers: &MockStatusTriggers{}, Runs: &MockRunRecords{}, Workflows: workflows, RunEvents: runevents.NewStore(nil), Sources: s,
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
		a.sources = &onceFailing{sourceStore: s}
		_, err := a.Execute(context.Background(), in)
		require.NoError(t, err)
		assert.Empty(t, s.row.Root.ClosureDigest)
	})
}

// Once the run's source is on its row, a later failure of the same started
// status says nothing about the digest: it is typed so the workflow never ends
// the run for it, however many attempts the retry budget (which now rides out
// a database outage) allowed. It must not be mistaken for an outage either, so
// it carries none of the failure's text.
func TestWorkflowStatus_StartedFailureAfterTheSourceLandedIsTyped(t *testing.T) {
	t.Parallel()
	workflows := &MockWorkflowRuns{
		LoadWorkflowFunc: func(context.Context, string) (*core.Workflow, error) {
			return &core.Workflow{ID: "run", Status: db.Completed()}, nil
		},
	}
	in := WorkflowStatusInput{
		ChatID: "chat", WorkflowID: "run", WorkflowName: "release", Status: "started", Thread: "run",
		WorkflowSource: &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release", Source: "user", ClosureDigest: "wfc1:new"}},
	}
	outage := errors.New("failed to create chat_update: terminating connection due to administrator command (SQLSTATE 57P01)")
	build := func(s *sourceStore, chatUpdate error) *WorkflowStatusActivity {
		s.UpdateWorkflowStatusFunc = func(context.Context, string, db.WorkflowStatus) error { return nil }
		s.GetThreadFunc = func(context.Context, string) (*db.Thread, error) { return &db.Thread{ID: "run", ChatID: "chat"}, nil }
		s.CreateChatUpdateFunc = func(context.Context, string, reliantv1.ChatUpdateType, string, string) error { return chatUpdate }
		return NewWorkflowStatusActivity(WorkflowStatusDeps{
			Repo: s, Triggers: &MockStatusTriggers{}, Runs: &MockRunRecords{}, Workflows: workflows, RunEvents: runevents.NewStore(nil), Sources: s,
		})
	}

	t.Run("a chat update that fails after the source was recorded", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
		out, err := build(s, outage).Execute(context.Background(), in)
		require.Error(t, err)
		assert.False(t, out.Success)
		require.NotNil(t, s.row, "the source landed before the chat update failed")
		assert.Equal(t, "wfc1:new", s.row.Root.ClosureDigest)

		var after *statusAfterSourceError
		require.ErrorAs(t, err, &after)
		assert.Equal(t, types.WorkflowStatusAfterSourceErrType, after.TemporalErrorType())
		assert.NotContains(t, err.Error(), "57P01", "the database's text must not make the wrapper hold and retype this attempt as an outage")
		assert.False(t, dbconn.Unavailable(err))
		_, retry := after.RetryAfter()
		assert.True(t, retry, "a first failure is retried")
	})

	t.Run("a failure of a status that carries no source is reported as it always was", func(t *testing.T) {
		s := &sourceStore{MockWorkflowStatusStore: &MockWorkflowStatusStore{}}
		bare := in
		bare.WorkflowSource = nil
		_, err := build(s, outage).Execute(context.Background(), bare)
		require.Error(t, err)
		var after *statusAfterSourceError
		assert.False(t, errors.As(err, &after))
		assert.Contains(t, err.Error(), "failed to create chat_update")
	})

	t.Run("it gives up after the attempts every started status always had", func(t *testing.T) {
		assert.Equal(t, 3, statusAfterSourceAttempts)
		_, retry := (&statusAfterSourceError{why: "x", retry: false}).RetryAfter()
		assert.False(t, retry)
	})
}

// A worker built with no run-record store has nothing to record a source on,
// so there is no digest of ours to go stale. Its started status has always
// failed (and the run gone on); that must not turn into ten minutes of retries
// that end every run. The failure is typed so the workflow never counts it,
// and it is retried no more than before.
func TestWorkflowStatus_StartedOnAWorkerWithNoStoreIsNotStaleRisk(t *testing.T) {
	t.Parallel()
	in := WorkflowStatusInput{
		ChatID: "chat", WorkflowID: "run", Status: "started",
		WorkflowSource: &db.RunWorkflowSource{Root: db.RunRootDefinition{Ref: "release", ClosureDigest: "wfc1:new"}},
	}

	for name, a := range map[string]*WorkflowStatusActivity{
		"no deps at all": NewWorkflowStatusActivity(WorkflowStatusDeps{}),
		"no run events":  NewWorkflowStatusActivity(WorkflowStatusDeps{Repo: &MockWorkflowStatusStore{}, Triggers: &MockStatusTriggers{}, Runs: &MockRunRecords{}, Workflows: &MockWorkflowRuns{}}),
	} {
		_, err := a.Execute(context.Background(), in)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "not configured", name)
		var after *statusAfterSourceError
		require.ErrorAs(t, err, &after, name)
		assert.Equal(t, types.WorkflowStatusAfterSourceErrType, after.TemporalErrorType(), name)
		var stale *workflowSourceStaleError
		assert.False(t, errors.As(err, &stale), "%s: nothing was at risk", name)
	}

	// A status that carries no source keeps the plain error.
	bare := in
	bare.WorkflowSource = nil
	_, err := NewWorkflowStatusActivity(WorkflowStatusDeps{}).Execute(context.Background(), bare)
	require.ErrorContains(t, err, "not configured")
	var after *statusAfterSourceError
	assert.False(t, errors.As(err, &after))
}
