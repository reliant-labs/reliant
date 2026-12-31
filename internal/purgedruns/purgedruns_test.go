// Copyright (c) 2026 Reliant Labs
package purgedruns_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/purgedruns"
	"github.com/reliant-labs/reliant/internal/store"
)

// openRuns is a Temporal whose list is the pages it is given.
type openRuns struct {
	pages [][]string
	// failAt is the page whose list fails; 0 is none.
	failAt int
	// fail, gone and hang are the runs whose terminate fails, finds them
	// closed, or never answers.
	fail, gone, hang string
	queries          []string
	ended            []string
}

func (o *openRuns) ListWorkflow(_ context.Context, req *workflowservice.ListWorkflowExecutionsRequest) (*workflowservice.ListWorkflowExecutionsResponse, error) {
	o.queries = append(o.queries, req.GetQuery())
	page := len(req.GetNextPageToken())
	if o.failAt != 0 && page+1 == o.failAt {
		return nil, errors.New("test: the list was cut off")
	}
	resp := &workflowservice.ListWorkflowExecutionsResponse{}
	for _, id := range o.pages[page] {
		resp.Executions = append(resp.Executions, &workflowpb.WorkflowExecutionInfo{
			Execution: &commonpb.WorkflowExecution{WorkflowId: id, RunId: "execution-of-" + id},
			Status:    enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING,
		})
	}
	if page+1 < len(o.pages) {
		resp.NextPageToken = make([]byte, page+1)
	}
	return resp, nil
}

func (o *openRuns) TerminateWorkflow(ctx context.Context, id, runID, _ string, _ ...interface{}) error {
	switch id {
	case o.fail:
		return errors.New("test: Temporal is unavailable")
	case o.gone:
		return serviceerror.NewNotFound("workflow execution already completed")
	case o.hang:
		<-ctx.Done()
		return ctx.Err()
	}
	o.ended = append(o.ended, id+"/"+runID)
	return nil
}

// deleted is a record of the runs that were deleted.
type deleted []string

func (d deleted) ListPurgedWorkflowIDs(_ context.Context, ids []string) ([]string, error) {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return !slices.Contains(d, id) }), nil
}

func newSweeper(t *testing.T, temporal purgedruns.Temporal, records purgedruns.Records) *purgedruns.Sweeper {
	t.Helper()
	s, err := purgedruns.New(purgedruns.Deps{Temporal: temporal, Records: records})
	require.NoError(t, err)
	return s
}

// Every page is read, and only the executions of deleted runs end, each by the
// run id it was listed with.
func TestPass_EndsTheDeletedRunsOfEveryPage(t *testing.T) {
	temporal := &openRuns{pages: [][]string{{"kept", "gone-1"}, {"gone-2", "kept-2"}}}

	ended, err := newSweeper(t, temporal, deleted{"gone-1", "gone-2"}).Pass(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 2, ended)
	assert.Equal(t, []string{"gone-1/execution-of-gone-1", "gone-2/execution-of-gone-2"}, temporal.ended)
	assert.Len(t, temporal.queries, 2)
}

// The list is eventually consistent: what one pass does not see, the next does.
func TestPass_AnExecutionMissingFromTheListIsEndedByALaterPass(t *testing.T) {
	temporal := &openRuns{pages: [][]string{{"kept"}}}
	sweeper := newSweeper(t, temporal, deleted{"gone"})

	ended, err := sweeper.Pass(t.Context())
	require.NoError(t, err)
	assert.Zero(t, ended)

	temporal.pages = [][]string{{"kept", "gone"}}
	ended, err = sweeper.Pass(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, ended)
	assert.Equal(t, []string{"gone/execution-of-gone"}, temporal.ended)
}

// A list that is cut off has ended what it found, and the pass says it failed.
func TestPass_AListThatIsCutOffHasEndedWhatItFound(t *testing.T) {
	temporal := &openRuns{pages: [][]string{{"gone-1"}, {"gone-2"}}, failAt: 2}

	ended, err := newSweeper(t, temporal, deleted{"gone-1", "gone-2"}).Pass(t.Context())

	require.ErrorContains(t, err, "cut off")
	assert.Equal(t, 1, ended)
	assert.Equal(t, []string{"gone-1/execution-of-gone-1"}, temporal.ended)
}

// One run that cannot be ended, or that does not answer, does not keep the
// others open. One that closed meanwhile is no failure and is not counted.
func TestPass_OneRunThatCannotBeEndedDoesNotStopTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		temporal := &openRuns{pages: [][]string{{"broken", "closed", "stuck", "gone"}}, fail: "broken", gone: "closed", hang: "stuck"}
		start := time.Now()

		ended, err := newSweeper(t, temporal, deleted{"broken", "closed", "stuck", "gone"}).Pass(t.Context())

		require.ErrorContains(t, err, "end run broken")
		require.ErrorContains(t, err, "end run stuck")
		assert.NotContains(t, err.Error(), "closed")
		assert.Equal(t, 1, ended)
		assert.Equal(t, []string{"gone/execution-of-gone"}, temporal.ended)
		assert.Equal(t, 5*time.Second, time.Since(start))
	})
}

// The rows said that these runs had ended long ago, so neither deletion ended
// them; their executions are open. The pass finds both by the record alone. A
// chat that lives on is left alone, and so is one created again under a deleted
// chat's id.
func TestPass_EndsWhatADeletionLeftOpenAndNothingElse(t *testing.T) {
	repo, d, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	now := time.Now().UTC()
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := d.ExecContext(t.Context(), query, args...)
		require.NoError(t, err)
	}
	addChat := func(chat, project, user string) {
		t.Helper()
		exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
			VALUES ($1, $1, $2, $3, $4, $4, $4)`, chat, project, user, now)
		exec(`INSERT INTO workflows (id, chat_id, thread, workflow_name, state, stop_reason, created_at, completed_at)
			VALUES ($1, $1, $1, 'builtin://agent', 3, 2, $2, $2)`, chat, now.Add(-30*24*time.Hour))
	}
	for _, user := range []string{"user-gone", "user-stays"} {
		exec(`INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active)
			VALUES ($1, $1, '/srv/' || $1, $2, true, $3, $3, $3)`, "project-"+user, user, now)
	}
	addChat("of-the-account", "project-user-gone", "user-gone")
	for _, chat := range []string{"deleted-chat", "created-again", "living"} {
		addChat(chat, "project-user-stays", "user-stays")
	}

	_, err := purgetest.New(t, repo).Purge(t.Context(), "user-gone")
	require.NoError(t, err)
	for _, chat := range []string{"deleted-chat", "created-again"} {
		require.NoError(t, store.RemoveChat(t.Context(), repo.ORM(), chat))
	}
	addChat("created-again", "project-user-stays", "user-stays")

	temporal := &openRuns{pages: [][]string{{"living", "of-the-account", "created-again", "deleted-chat", "never-recorded"}}}
	ended, err := newSweeper(t, temporal, store.NewWorkflowExtStore(repo.ORM())).Pass(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 2, ended)
	assert.Equal(t, []string{"deleted-chat/execution-of-deleted-chat", "of-the-account/execution-of-of-the-account"}, temporal.ended)
}
