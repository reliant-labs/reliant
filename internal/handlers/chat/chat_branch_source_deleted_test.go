// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// A branch reads the history it inherits through its source chat's context
// windows. Deleting the source takes those; the branch keeps what is its own,
// shows it, and answers on it.

// endedTemporal answers as Temporal does for runs that have ended.
type endedTemporal struct{ *branchTemporal }

func (endedTemporal) CancelWorkflow(context.Context, string, string) error {
	return serviceerror.NewNotFound("workflow execution already completed")
}

func (endedTemporal) DescribeWorkflowExecution(context.Context, string, string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED,
	}}, nil
}

type sourceDeletedEnv struct {
	*branchContinueEnv
	branchID string
}

// useEndedRuns gives the service a run registry over temporal.
func (e *sourceDeletedEnv) useEndedRuns(temporal endedTemporal) {
	o := e.repo.ORM()
	e.svc.deps.Questions = store.NewQuestionExtStore(o)
	e.svc.runs = runs.New(runs.Deps{Repo: rowreads.WithRepo(e.repo), Locks: locks.NewFromORM(o), Resolver: questions.NewFromRepo(e.repo),
		Chats: store.NewChatsWithActivityExtStore(o), Workflows: store.NewWorkflowExtStore(o), Questions: store.NewQuestionExtStore(o), Temporal: temporal, Pause: nil, Waits: nil})
}

// newSourceDeletedEnv is a finished source chat ("hello", "source answer") and
// a branch of it, whose runs have ended.
func newSourceDeletedEnv(t *testing.T) *sourceDeletedEnv {
	t.Helper()
	e := &sourceDeletedEnv{branchContinueEnv: newBranchContinueEnv(t)}
	temporal := endedTemporal{e.temporal}
	e.svc.deps.Temporal = temporal
	e.useEndedRuns(temporal)
	e.answer(t, e.sourceID, "source answer")
	branch, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: e.sourceID, MessageId: e.lastMessageID(t)}))
	require.NoError(t, err)
	e.branchID = branch.Msg.GetChat().GetId()
	return e
}

func (e *sourceDeletedEnv) answer(t *testing.T, chatID, text string) {
	t.Helper()
	_, err := e.svc.deps.Writer.SaveMessageToThread(e.ctx, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), text, &chatID, nil, nil)
	require.NoError(t, err)
	require.NoError(t, store.UpdateWorkflowStatus(e.ctx, e.repo.ORM(), chatID, db.Completed()))
}

// startBranch sends the branch's first message.
func (e *sourceDeletedEnv) startBranch(t *testing.T, text string) {
	t.Helper()
	_, err := e.start(t, func(r *reliantv1.StartChatRequest) {
		r.ChatId, r.ProjectId, r.Messages[0].Content = &e.branchID, "", text
	})
	require.NoError(t, err)
}

func (e *sourceDeletedEnv) deleteSource(t *testing.T) {
	t.Helper()
	_, err := e.svc.UpdateChatState(e.ctx, connect.NewRequest(&reliantv1.UpdateChatStateRequest{ChatId: e.sourceID, State: db.ChatStateArchived}))
	require.NoError(t, err)
	_, err = e.svc.DeleteChat(e.ctx, connect.NewRequest(&reliantv1.DeleteChatRequest{ChatId: e.sourceID}))
	require.NoError(t, err)
}

// moveBranchAndPurgeProject moves the branch to a project of its own and purges
// the one its source stayed in.
func (e *sourceDeletedEnv) moveBranchAndPurgeProject(t *testing.T) {
	t.Helper()
	other, _ := newInvariantTestProject(t, e.ctx, e.repo, true)
	_, err := e.svc.MoveChatToProject(e.ctx, connect.NewRequest(&reliantv1.MoveChatToProjectRequest{ChatId: e.branchID, ProjectId: other}))
	require.NoError(t, err)

	project, err := store.GetProject(e.ctx, e.repo.ORM(), e.projectID)
	require.NoError(t, err)
	purges := projectpurge.New(projectpurge.Deps{DB: e.repo.ORM()})
	claim, err := purges.ClaimProjectPurgeNow(e.ctx, project.ID, project.Decision())
	require.NoError(t, err)
	_, err = purges.PurgeClaimedProject(e.ctx, claim)
	require.NoError(t, err)
	_, err = store.GetChat(e.ctx, e.repo.ORM(), e.sourceID)
	require.True(t, svcerr.IsNotFound(err), "%v", err)
}

// page is a ListMessages answer: the messages' texts, and what it says about
// older ones. A recent of 0 asks for the whole chat.
func (e *sourceDeletedEnv) page(t *testing.T, recent int32, before int64) (texts []string, oldest int64, more bool) {
	t.Helper()
	req := &reliantv1.ListMessagesRequest{ChatId: e.branchID}
	if recent > 0 {
		req.Recent = ptr.Of(recent)
	}
	if before > 0 {
		req.BeforeSeq = ptr.Of(before)
	}
	resp, err := e.svc.ListMessages(e.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	texts = []string{}
	for _, m := range resp.Msg.GetMessages() {
		for _, b := range m.GetContentBlocks() {
			texts = append(texts, b.GetContent())
		}
	}
	return texts, resp.Msg.GetOldestSeq(), resp.Msg.GetHasMore()
}

func (e *sourceDeletedEnv) requireTranscript(t *testing.T, want ...string) {
	t.Helper()
	for _, recent := range []int32{0, 50} {
		texts, _, more := e.page(t, recent, 0)
		require.Equal(t, append([]string{}, want...), texts, "recent=%d", recent)
		require.False(t, more, "recent=%d: nothing older is left", recent)
	}
}

// history is what the model is sent, hidden notes left out.
func (e *sourceDeletedEnv) history(t *testing.T) []string {
	t.Helper()
	msgs, err := handlers.LoadMessagesForLLM(e.ctx, rowreads.WithRepo(e.repo), handlers.NewToolCalls(e.repo.ORM()), e.branchID, e.branchID, nil)
	require.NoError(t, err)
	var texts []string
	for _, m := range msgs {
		if text := m.Content().Text; m.Role != "system" || text == "summary" {
			texts = append(texts, text)
		}
	}
	return texts
}

func TestABranchOutlivesItsDeletedSourceChat(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	e.answer(t, e.branchID, "branch answer")
	e.requireTranscript(t, "hello", "source answer", "branch question", "branch answer")

	e.deleteSource(t)
	e.requireTranscript(t, "branch question", "branch answer")

	// Scrolling back page by page ends at the branch's own first message.
	texts, oldest, more := e.page(t, 1, 0)
	assert.Equal(t, []string{"branch answer"}, texts)
	assert.True(t, more)
	texts, oldest, more = e.page(t, 1, oldest)
	assert.Equal(t, []string{"branch question"}, texts)
	assert.False(t, more)
	texts, _, more = e.page(t, 1, oldest)
	assert.Empty(t, texts)
	assert.False(t, more)

	_, err := e.svc.SendMessage(e.ctx, sendMessageRequest(t, e.branchID, "and now?"))
	require.NoError(t, err)
	assert.Len(t, e.temporal.runsFor(e.branchID), 2)
	assert.Equal(t, []string{"branch question", "branch answer", "and now?"}, e.history(t))
}

func TestABranchNeverStartedOutlivesItsDeletedSourceChat(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.deleteSource(t)
	e.requireTranscript(t)

	e.startBranch(t, "branch question")
	e.requireTranscript(t, "branch question")
	assert.Equal(t, []string{"branch question"}, e.history(t))
}

func TestACompactedBranchOutlivesItsDeletedSourceChat(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	// As the Compact activity saves its summary.
	saved, err := e.svc.threads.SaveMessage(e.ctx, threads.SaveMessageOpts{ChatID: e.branchID, Thread: e.branchID,
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), Content: "summary",
		DisplayStyle: int32(reliantv1.DisplayStyle_DISPLAY_STYLE_INFO), NewContextSequence: true, ActivityID: ptr.Of("compact"), AttemptNumber: 1})
	require.NoError(t, err)
	_, err = rowreads.Of(e.repo).SetCompactionSummaryMessage(e.ctx, saved.ContextWindowID, saved.MessageID)
	require.NoError(t, err)
	e.answer(t, e.branchID, "branch answer")

	e.deleteSource(t)
	e.requireTranscript(t, "branch question", "summary", "branch answer")
	assert.Equal(t, []string{"summary", "branch answer"}, e.history(t))
}

// A branch is made in its source's project, but can be moved; the source then
// goes with the project it stayed in.
func TestAMovedBranchOutlivesItsSourceChatsPurgedProject(t *testing.T) {
	e := newSourceDeletedEnv(t)
	e.startBranch(t, "branch question")
	e.answer(t, e.branchID, "branch answer")
	e.moveBranchAndPurgeProject(t)

	e.requireTranscript(t, "branch question", "branch answer")
	assert.Equal(t, []string{"branch question", "branch answer"}, e.history(t))
}
