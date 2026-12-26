// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/machinewait"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// "Continue without machine" from a chat whose last question nothing answered
// has to answer it: the branch starts on the inherited message.

// branchTemporal records run starts and signals, and can refuse to start.
type branchTemporal struct {
	*inputRecordingTemporal
	mu      sync.Mutex
	down    bool
	signals []machinewait.Signal
}

func (c *branchTemporal) ExecuteWorkflow(
	ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{},
) (client.WorkflowRun, error) {
	c.mu.Lock()
	down := c.down
	c.mu.Unlock()
	if down {
		return nil, errors.New("temporal is unavailable")
	}
	return c.inputRecordingTemporal.ExecuteWorkflow(ctx, options, wf, args...)
}

func (c *branchTemporal) SignalWorkflow(_ context.Context, _, _, _ string, arg interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if signal, ok := arg.(machinewait.Signal); ok {
		c.signals = append(c.signals, signal)
	}
	return nil
}

func (c *branchTemporal) setDown(down bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.down = down
}

// runsFor is the inputs of every run started for chatID.
func (c *branchTemporal) runsFor(chatID string) []v2.WorkflowInput {
	c.inputRecordingTemporal.mu.Lock()
	defer c.inputRecordingTemporal.mu.Unlock()
	var out []v2.WorkflowInput
	for _, in := range c.inputs {
		if in.ChatID == chatID {
			out = append(out, in)
		}
	}
	return out
}

type branchContinueEnv struct {
	*startDaemonEnv
	temporal *branchTemporal
	sourceID string
}

// newBranchContinueEnv is a chat on a machine whose only message, "hello", is
// unanswered. Its tests are not parallel: newStartDaemonEnv sets test-user's
// session for the whole process, and parallel tests expect there to be none.
func newBranchContinueEnv(t *testing.T, mutate ...func(*startDaemonEnv, *reliantv1.StartChatRequest)) *branchContinueEnv {
	t.Helper()
	e := newStartDaemonEnv(t)
	temporal := &branchTemporal{inputRecordingTemporal: e.temporal}
	e.svc.deps.Temporal = temporal
	e.svc.deps.ChatProjects = store.NewChatProjectExtStore(e.repo.ORM())
	daemonID := e.daemon(t, "test-user")
	resp, err := e.start(t, func(r *reliantv1.StartChatRequest) {
		r.DaemonId = ptr.Of(daemonID)
		for _, m := range mutate {
			m(e, r)
		}
	})
	require.NoError(t, err)
	return &branchContinueEnv{startDaemonEnv: e, temporal: temporal, sourceID: resp.Msg.GetChat().GetId()}
}

func (e *branchContinueEnv) transcript(t *testing.T, chatID string) []*db.Message {
	t.Helper()
	msgs, err := e.svc.threads.LoadCurrentMessages(e.ctx, chatID)
	require.NoError(t, err)
	return msgs
}

func (e *branchContinueEnv) lastMessageID(t *testing.T) string {
	t.Helper()
	msgs := e.transcript(t, e.sourceID)
	require.NotEmpty(t, msgs)
	return msgs[len(msgs)-1].ID
}

func (e *branchContinueEnv) userTexts(t *testing.T, chatID string) []string {
	t.Helper()
	var texts []string
	for _, m := range e.transcript(t, chatID) {
		if m.Role != reliantv1.MessageRole_MESSAGE_ROLE_USER {
			continue
		}
		blocks, err := rowreads.Of(e.repo).ListContentBlocks(e.ctx, m.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT && b.Content != nil {
				texts = append(texts, *b.Content)
			}
		}
	}
	return texts
}

func (e *branchContinueEnv) continueWithoutMachine(ctx context.Context, messageID string) (*reliantv1.BranchChatResponse, error) {
	resp, err := e.svc.BranchChat(ctx, connect.NewRequest(&reliantv1.BranchChatRequest{
		ChatId: e.sourceID, MessageId: messageID, NoMachine: boolPtr(true),
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// waitForMachine puts the source chat where "Continue without machine" is
// offered: its run parked until the machine comes up.
func (e *branchContinueEnv) waitForMachine(t *testing.T) {
	t.Helper()
	require.NoError(t, rowreads.WithRepo(e.repo).SetChatDaemonBlocked(e.ctx, e.sourceID, true))
}

func (e *branchContinueEnv) queue(t *testing.T, text string) {
	t.Helper()
	chat, err := store.GetChat(e.ctx, e.repo.ORM(), e.sourceID)
	require.NoError(t, err)
	_, err = e.svc.queueIncomingMessage(e.ctx, sendMessageRequest(t, e.sourceID, text), chat, "test-user", "", e.sourceID, e.sourceID, nil, text)
	require.NoError(t, err)
}

func (e *branchContinueEnv) queuedInSource(t *testing.T) []*db.AgentMessage {
	t.Helper()
	queued, err := e.svc.deps.AgentMessages.ListQueuedAgentMessagesForThread(e.ctx, e.sourceID)
	require.NoError(t, err)
	return queued
}

func TestContinueWithoutMachineAnswersTheUnansweredMessageOnce(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	question := e.lastMessageID(t)
	wakes := len(e.router.selectors)

	first, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)
	branchID := first.GetChat().GetId()

	assert.Empty(t, first.GetStartError())
	assert.NotEqual(t, reliantv1.WorkflowState_WORKFLOW_STATE_PENDING, first.GetChat().GetWorkflowState(), "the branch is running")
	assert.NotEqual(t, reliantv1.ChatActivity_CHAT_ACTIVITY_IDLE, first.GetChat().GetActivity(), "and reads as working")
	runs := e.temporal.runsFor(branchID)
	require.Len(t, runs, 1, "the branch starts answering without the person typing anything")
	assert.NotContains(t, runs[0].Inputs, "session_daemon_id")
	assert.Equal(t, branchID, runs[0].ExecContext.Thread, "on the thread that inherited the question")
	assert.Equal(t, []string{"hello"}, e.userTexts(t, branchID), "the question is in the transcript once")
	assert.Len(t, e.router.selectors, wakes, "nothing wakes a machine")
	require.Len(t, e.temporal.signals, 1, "the original stops waiting to answer the same question")
	assert.True(t, e.temporal.signals[0].Abandon)

	again, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)
	assert.Equal(t, branchID, again.GetChat().GetId(), "a repeated request is the same branch")
	assert.Len(t, e.temporal.runsFor(branchID), 1)
}

func TestContinueWithoutMachineDoubleClickStartsOneRun(t *testing.T) {
	e := newBranchContinueEnv(t)
	question := e.lastMessageID(t)

	var wg sync.WaitGroup
	ids := make([]string, 2)
	errs := make([]error, 2)
	for i := range ids {
		wg.Go(func() {
			resp, err := e.continueWithoutMachine(e.ctx, question)
			ids[i], errs[i] = resp.GetChat().GetId(), err
		})
	}
	wg.Wait()

	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, ids[0], ids[1])
	assert.Len(t, e.temporal.runsFor(ids[0]), 1)
}

func TestContinueWithoutMachineCarriesAttachments(t *testing.T) {
	attachmentID := uuid.NewString()
	e := newBranchContinueEnv(t, func(env *startDaemonEnv, r *reliantv1.StartChatRequest) {
		require.NoError(t, rowreads.Of(env.repo).CreateAttachment(env.ctx, &db.Attachment{
			ID: attachmentID, UserID: "test-user", Filename: "a.png", MimeType: "image/png", AttachmentType: "image", Content: []byte("png"),
		}))
		r.Attachments = []string{attachmentID}
	})

	resp, err := e.continueWithoutMachine(e.ctx, e.lastMessageID(t))
	require.NoError(t, err)

	assert.Len(t, e.temporal.runsFor(resp.GetChat().GetId()), 1)
	msgs := e.transcript(t, resp.GetChat().GetId())
	var users []*db.Message
	for _, m := range msgs {
		if m.Role == reliantv1.MessageRole_MESSAGE_ROLE_USER {
			users = append(users, m)
		}
	}
	require.Len(t, users, 1)
	blocks, err := rowreads.Of(e.repo).ListContentBlocks(e.ctx, users[0].ID)
	require.NoError(t, err)
	assert.Len(t, blocks, 2, "the inherited message keeps its text and its attachment")
}

// A message sent while the run waits for its machine sits in the mailbox, not
// the transcript. The branch has to take it too.
func TestContinueWithoutMachineAnswersAQueuedMessage(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	_, err := e.svc.deps.Writer.SaveMessageToThread(e.ctx, e.sourceID, e.sourceID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), "hi", &e.sourceID, nil, nil)
	require.NoError(t, err)
	answered := e.lastMessageID(t)
	e.queue(t, "and what about tomorrow?")

	resp, err := e.continueWithoutMachine(e.ctx, answered)
	require.NoError(t, err)

	branchID := resp.GetChat().GetId()
	assert.Len(t, e.temporal.runsFor(branchID), 1)
	assert.Equal(t, []string{"hello", "and what about tomorrow?"}, e.userTexts(t, branchID))
	assert.Empty(t, e.queuedInSource(t), "the message moved, so the original cannot answer it too")

	// The message is off the original now, so the repeat finds nothing owed
	// there; it is still the same request.
	runs := len(e.temporal.inputs)
	again, err := e.continueWithoutMachine(e.ctx, answered)
	require.NoError(t, err)
	assert.Equal(t, branchID, again.GetChat().GetId())
	assert.Len(t, e.temporal.inputs, runs, "a repeated request starts nothing")
}

// Each batch of messages queued at the same point is a request of its own: the
// repeat of the latest finds the branch that holds it, not an earlier one, and
// not a branch its owner archived.
func TestContinueWithoutMachineRepeatFindsTheLatestQueuedBranch(t *testing.T) {
	for _, answered := range []bool{true, false} {
		t.Run(fmt.Sprintf("answered=%t", answered), func(t *testing.T) {
			e := newBranchContinueEnv(t)
			e.waitForMachine(t)
			if answered {
				_, err := e.svc.deps.Writer.SaveMessageToThread(e.ctx, e.sourceID, e.sourceID,
					int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), "hi", &e.sourceID, nil, nil)
				require.NoError(t, err)
			}
			at := e.lastMessageID(t)
			continueAt := func() string {
				resp, err := e.continueWithoutMachine(e.ctx, at)
				require.NoError(t, err)
				return resp.GetChat().GetId()
			}

			e.queue(t, "first")
			first := continueAt()
			e.queue(t, "second")
			second := continueAt()
			require.NotEqual(t, first, second, "a message queued since is a new request")
			assert.Equal(t, "second", e.userTexts(t, second)[len(e.userTexts(t, second))-1])
			assert.Equal(t, second, continueAt(), "the repeat is the latest branch")

			require.NoError(t, e.svc.deps.Repo.UpdateChatState(e.ctx, first, db.ChatStateArchived, "put away"))
			assert.Equal(t, second, continueAt(), "archiving the earlier one changes nothing")

			require.NoError(t, e.svc.deps.Repo.UpdateChatState(e.ctx, second, db.ChatStateArchived, "put away"))
			e.queue(t, "third")
			third := continueAt()
			assert.NotContains(t, []string{first, second}, third)
			assert.Equal(t, third, continueAt(), "a branch made after archived ones is found too")
		})
	}
}

func TestContinueWithoutMachineLeavesAnAnsweredChatIdle(t *testing.T) {
	e := newBranchContinueEnv(t)
	question := e.lastMessageID(t)
	_, err := e.svc.deps.Writer.SaveMessageToThread(e.ctx, e.sourceID, e.sourceID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), "hi", &e.sourceID, nil, nil)
	require.NoError(t, err)

	// At the answer, and at the question that answer is to.
	for _, at := range []string{e.lastMessageID(t), question} {
		resp, err := e.continueWithoutMachine(e.ctx, at)
		require.NoError(t, err)
		assert.Equal(t, reliantv1.WorkflowState_WORKFLOW_STATE_PENDING, resp.GetChat().GetWorkflowState())
		assert.Empty(t, e.temporal.runsFor(resp.GetChat().GetId()))
	}
}

func TestOrdinaryBranchStaysIdle(t *testing.T) {
	e := newBranchContinueEnv(t)

	resp, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{
		ChatId: e.sourceID, MessageId: e.lastMessageID(t),
	}))
	require.NoError(t, err)

	assert.Equal(t, reliantv1.WorkflowState_WORKFLOW_STATE_PENDING, resp.Msg.GetChat().GetWorkflowState())
	assert.Empty(t, e.temporal.runsFor(resp.Msg.GetChat().GetId()), "a person picks a workflow before sending")
}

// A branch that cannot start says so, and the original keeps the question: it
// is still answered when the machine returns. Asking again starts the branch.
func TestContinueWithoutMachineFailedStartKeepsTheQuestionAndRetries(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	question := e.lastMessageID(t)
	_, err := store.SetChatQueuedForMachine(e.ctx, e.repo.ORM(), e.sourceID, true)
	require.NoError(t, err)
	e.temporal.setDown(true)

	failed, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err, "the branch was made")

	branchID := failed.GetChat().GetId()
	assert.Equal(t, "failed to start workflow", failed.GetStartError())
	assert.Equal(t, reliantv1.WorkflowState_WORKFLOW_STATE_PENDING, failed.GetChat().GetWorkflowState())
	assert.Empty(t, e.temporal.signals, "the original is left waiting for its machine")
	changed, err := store.SetChatQueuedForMachine(e.ctx, e.repo.ORM(), e.sourceID, true)
	require.NoError(t, err)
	assert.False(t, changed, "and still owes the message")

	e.temporal.setDown(false)
	retried, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)

	assert.Equal(t, branchID, retried.GetChat().GetId())
	assert.Empty(t, retried.GetStartError())
	assert.Len(t, e.temporal.runsFor(branchID), 1)
	assert.Equal(t, []string{"hello"}, e.userTexts(t, branchID))
	require.Len(t, e.temporal.signals, 1)
}

func TestContinueWithoutMachineRefusesSomeoneElse(t *testing.T) {
	e := newBranchContinueEnv(t)
	question := e.lastMessageID(t)
	stranger := context.WithValue(e.ctx, auth.UserIDContextKey, "someone-else")
	before := len(e.temporal.inputs)

	_, err := e.continueWithoutMachine(stranger, question)

	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.Len(t, e.temporal.inputs, before)
}

// A branch its owner archived is not the answer to a new request.
func TestContinueWithoutMachineAfterArchivingTheBranchMakesANewOne(t *testing.T) {
	e := newBranchContinueEnv(t)
	question := e.lastMessageID(t)
	first, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)
	require.NoError(t, e.svc.deps.Repo.UpdateChatState(e.ctx, first.GetChat().GetId(), db.ChatStateArchived, "put away"))

	second, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)

	assert.NotEqual(t, first.GetChat().GetId(), second.GetChat().GetId())
	assert.Len(t, e.temporal.runsFor(second.GetChat().GetId()), 1)
}

// The toast after a failed start says to send a message in the new chat: that
// has to start it, on the question it holds. The queued message stays with the
// original until a branch has started on it.
func TestContinueWithoutMachineFailedStartThenSendingStartsTheBranch(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	question := e.lastMessageID(t)
	e.queue(t, "and tomorrow?")
	e.temporal.setDown(true)
	failed, err := e.continueWithoutMachine(e.ctx, question)
	require.NoError(t, err)
	require.NotEmpty(t, failed.GetStartError())
	assert.Len(t, e.queuedInSource(t), 1, "the original still holds it")
	e.temporal.setDown(false)
	branchID := failed.GetChat().GetId()

	_, err = e.start(t, func(r *reliantv1.StartChatRequest) {
		r.ChatId = &branchID
		r.ProjectId = ""
		r.Messages[0].Content = "are you there?"
	})
	require.NoError(t, err)

	assert.Len(t, e.temporal.runsFor(branchID), 1)
	assert.Equal(t, []string{"hello", "and tomorrow?", "are you there?"}, e.userTexts(t, branchID))
}

// A branch that is refused is never made, so the original keeps its question
// and goes on waiting.
func TestContinueWithoutMachineRefusedWorkflowLeavesTheOriginalAlone(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	question := e.lastMessageID(t)
	_, err := store.SetChatQueuedForMachine(e.ctx, e.repo.ORM(), e.sourceID, true)
	require.NoError(t, err)
	chat, err := store.GetChat(e.ctx, e.repo.ORM(), e.sourceID)
	require.NoError(t, err)
	chat.WorkflowName = ptr.Of("builtin://parallel-compete")
	require.NoError(t, e.svc.deps.Repo.UpdateChat(e.ctx, chat))
	before := len(e.temporal.inputs)

	_, err = e.continueWithoutMachine(e.ctx, question)

	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.Contains(t, err.Error(), "needs a machine")
	assert.Len(t, e.temporal.inputs, before)
	assert.Empty(t, e.temporal.signals)
	changed, err := store.SetChatQueuedForMachine(e.ctx, e.repo.ORM(), e.sourceID, true)
	require.NoError(t, err)
	assert.False(t, changed, "the question is still owed")
}

// A client that branched from a stale transcript does not hold the newer
// question, so the original keeps it.
func TestContinueWithoutMachineFromAStalePointKeepsTheNewerQuestion(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.waitForMachine(t)
	_, err := e.svc.deps.Writer.SaveMessageToThread(e.ctx, e.sourceID, e.sourceID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), "hi", &e.sourceID, nil, nil)
	require.NoError(t, err)
	stale := e.lastMessageID(t)
	_, err = e.svc.deps.Writer.SaveMessageToThread(e.ctx, e.sourceID, e.sourceID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "a newer question", &e.sourceID, nil, nil)
	require.NoError(t, err)

	resp, err := e.continueWithoutMachine(e.ctx, stale)
	require.NoError(t, err)

	assert.Empty(t, e.temporal.runsFor(resp.GetChat().GetId()))
	assert.Empty(t, e.temporal.signals, "the original goes on waiting to answer it")
}

// What counts as a message the person is still owed a reply to.
func TestUnansweredForkPoints(t *testing.T) {
	message := func(id string, role reliantv1.MessageRole) *db.Message { return &db.Message{ID: id, Role: role} }
	person := message("u", reliantv1.MessageRole_MESSAGE_ROLE_USER)
	reply := message("a", reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT)
	tool := message("t", reliantv1.MessageRole_MESSAGE_ROLE_TOOL)
	note := message("s", reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM)
	spoken := message("v", reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT)
	spoken.DisplayStyle = reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT.Enum()
	nudge := message("h", reliantv1.MessageRole_MESSAGE_ROLE_USER)
	nudge.DisplayStyle = reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN.Enum()
	agent := message("p", reliantv1.MessageRole_MESSAGE_ROLE_USER)
	agent.SenderThreadID = ptr.Of("other-thread")

	for name, tc := range map[string]struct {
		history []*db.Message
		at      *db.Message
		want    []string
	}{
		"the person's message":                 {[]*db.Message{reply, person}, person, []string{"u"}},
		"followed by notes and spoken turns":   {[]*db.Message{person, note, spoken}, spoken, []string{"v", "s", "u"}},
		"answered":                             {[]*db.Message{person, reply}, reply, nil},
		"a question answered after the point":  {[]*db.Message{person, reply}, person, nil},
		"cut off mid-turn":                     {[]*db.Message{person, reply, tool}, tool, nil},
		"written for the model by the server":  {[]*db.Message{reply, nudge}, nudge, nil},
		"sent by another agent":                {[]*db.Message{reply, agent}, agent, nil},
		"compacted away, so not known":         {[]*db.Message{note}, person, nil},
		"a thread of notes has nothing to owe": {[]*db.Message{note}, note, nil},
	} {
		assert.Equal(t, tc.want, unansweredForkPoints(tc.history, tc.at), name)
	}
}
