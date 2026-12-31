// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatselection"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/handlers/tool_call"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// An owner can always stop their chat. These go through the real handlers,
// run lifecycle, pause service and database; only Temporal and the machine
// are fakes, which record what reached them.

const (
	stopOwner = "stop-owner"
	stopOrg   = "acme"
)

// stopTemporal is a Temporal with executions that run until they are
// cancelled or terminated.
type stopTemporal struct {
	client.Client

	mu      sync.Mutex
	closed  map[string]bool
	cancels []string
	signals []string // "<workflow id> <signal name>"
}

func (s *stopTemporal) DescribeWorkflowExecution(_ context.Context, workflowID, _ string) (*workflowservice.DescribeWorkflowExecutionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	status := enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	if s.closed[workflowID] {
		status = enums.WORKFLOW_EXECUTION_STATUS_CANCELED
	}
	return &workflowservice.DescribeWorkflowExecutionResponse{WorkflowExecutionInfo: &workflowpb.WorkflowExecutionInfo{
		Status: status, Execution: &commonpb.WorkflowExecution{WorkflowId: workflowID, RunId: "run-1"},
	}}, nil
}

func (s *stopTemporal) CancelWorkflow(_ context.Context, workflowID, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed[workflowID] = true
	s.cancels = append(s.cancels, workflowID)
	return nil
}

func (s *stopTemporal) QueryWorkflow(context.Context, string, string, string, ...interface{}) (converter.EncodedValue, error) {
	return nil, errors.New("this fake answers no query")
}

func (s *stopTemporal) SignalWorkflow(_ context.Context, workflowID, _, signal string, _ interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signals = append(s.signals, workflowID+" "+signal)
	return nil
}

// stopMembers is an org's membership answer: who is a member, or an outage.
type stopMembers struct {
	members map[string]bool
	err     error
}

func (m stopMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	if m.err != nil {
		return false, true, m.err
	}
	return m.members[userID+"/"+orgID], true, nil
}

func stopCtx(userID string, m stopMembers) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	return authz.WithMembership(ctx, m)
}

func stopMember() stopMembers {
	return stopMembers{members: map[string]bool{stopOwner + "/" + stopOrg: true}}
}

// runningChat is a chat with a run in progress: a tool call executing on its
// root thread.
type runningChat struct {
	projectID, chatID, callID string
}

type stopHarness struct {
	repo     *db.TestDB
	temporal *stopTemporal
	router   *toolexectest.Recorder
	chat     *Service
	run      *run.Service
	toolCall *tool_call.Service
}

func newStopHarness(t *testing.T, repo *db.TestDB) *stopHarness {
	t.Helper()
	h := &stopHarness{repo: repo, temporal: &stopTemporal{closed: map[string]bool{}}, router: &toolexectest.Recorder{}}
	workflows := store.NewWorkflowExtStore(repo.ORM())
	pause := workflow.NewPauseService(workflow.PauseServiceDeps{
		Temporal: h.temporal, Store: rowreads.WithRepo(repo), Workflows: workflows,
		MachinePause: store.NewChatExtStore(repo.ORM()),
	})
	h.chat = NewTestChat(t, WithChatDeps(Deps{
		Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo),
		Chats: chataccess.NewFromORM(repo.ORM()), Locks: locks.NewFromORM(repo.ORM()),
		ChatRows: store.NewChatExtStore(repo.ORM()), ChatViews: store.NewChatsWithActivityExtStore(repo.ORM()),
		Workflows: workflows, Questions: store.NewQuestionExtStore(repo.ORM()),
		QuestionResolver: questions.NewFromRepo(repo),
		Temporal:         h.temporal, Pause: pause, Router: &stopRouter{Recorder: h.router},

		// Stopping reaches none of these.
		Logger: testkit.Logger(t), Config: &typedconfig.Config{},
		ChatLists: &MockChatLists{}, StepExecutions: &MockStepExecutions{}, LastRequests: &MockLastRequests{},
		Backoff: &StubBackoff{}, Spawns: &MockSpawns{}, ChatProjects: &MockChatProjects{}, Selections: &chatselection.MockStore{},
		Mailbox: &MockMailbox{}, AgentMessages: &MockAgentMessages{}, Messages: &MockMessages{}, ToolBlocks: &MockToolBlocks{},
		MessageReads: &MockMessageReads{}, ContentBlockReads: &MockContentBlockReads{}, Senders: &MockSenders{},
		Worktrees: &launch.MockWorktreeReader{}, ProjectRows: &launch.MockProjectReader{},
		TriggerEvents: &launch.MockTriggerEventStore{}, TriggerReads: &MockTriggerReads{},
		Plans: &MockPlans{}, Attendance: &MockChatAttendance{},
	}))
	var err error
	h.run, err = run.New(run.Deps{
		Logger: testkit.Logger(t), Config: &typedconfig.Config{}, Repo: rowreads.WithRepo(repo),
		RunLists: store.NewRunListExtStore(repo.ORM()), Workflows: workflows,
		ChatRows: store.NewChatExtStore(repo.ORM()), ChatViews: store.NewChatsWithActivityExtStore(repo.ORM()),
		Chats: h.chat,
	})
	require.NoError(t, err)
	h.toolCall, err = tool_call.New(tool_call.Deps{
		Logger: testkit.Logger(t), Config: &typedconfig.Config{}, Repo: rowreads.WithRepo(repo), Workflows: workflows,
		Chats: store.NewChatExtStore(repo.ORM()), Temporal: h.temporal, Router: h.router,
	})
	require.NoError(t, err)
	return h
}

// stopRouter is the chat service's Router over the recorder of the cancels
// sent to machines.
type stopRouter struct {
	*toolexectest.Recorder
	toolexectest.Stub
}

func (r *stopRouter) SendToolExecutionCancel(ctx context.Context, userID, requestID, reason string) error {
	return r.Recorder.SendToolExecutionCancel(ctx, userID, requestID, reason)
}

func (h *stopHarness) seed(t *testing.T) runningChat {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	org := stopOrg
	c := runningChat{projectID: "stop-project-" + uuid.NewString(), chatID: uuid.NewString(), callID: "toolu_" + uuid.NewString()}
	require.NoError(t, rowreads.Of(h.repo).CreateProject(ctx, &db.Project{
		ID: c.projectID, UserID: stopOwner, OrgID: &org, Name: "Stop", Path: "/tmp/" + c.projectID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	require.NoError(t, rowreads.Of(h.repo).CreateChat(ctx, &db.Chat{
		ID: c.chatID, UserID: stopOwner, OrgID: &org, Title: "Running", ProjectID: c.projectID,
		State: db.ChatStateIdle, WorkflowID: &c.chatID, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(h.repo).CreateThread(ctx, &db.Thread{
		ID: c.chatID, ChatID: c.chatID, Origin: db.ThreadOriginMain, Status: db.ThreadStatusRunning, CreatedAt: now,
	})
	require.NoError(t, err)
	window := uuid.NewString()
	_, err = store.InsertContextWindow(ctx, h.repo.ORM(), &db.ContextWindow{ID: window, ThreadID: c.chatID, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(h.repo).CreateWorkflow(ctx, &db.Workflow{
		ID: c.chatID, ChatID: c.chatID, WorkflowName: "builtin://agent", Thread: c.chatID, Status: db.Active(), CreatedAt: now,
	}))
	messageID := uuid.NewString()
	require.NoError(t, messagewrite.Over(h.repo).CreateMessage(ctx, &db.Message{
		ID: messageID, ChatID: c.chatID, Ordinal: 1, Seq: 1, ThreadID: c.chatID, ContextWindowID: window,
		Role: reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: now, UpdatedAt: now,
	}))
	version := 1
	require.NoError(t, messagewrite.Over(h.repo).CreateContentBlock(ctx, &db.MessageContentBlock{
		ID: uuid.NewString(), MessageID: messageID, BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
		ToolCallID: &c.callID, Version: &version, CreatedAt: now, UpdatedAt: now,
	}))
	require.NoError(t, store.UpsertToolCall(ctx, h.repo.ORM(), &db.ToolCall{
		ID: c.callID, ChatID: c.chatID, ThreadID: &c.chatID, MessageID: &messageID, ToolName: "bash",
		Status: core.ToolCallStatusExecuting, RequestedAt: now, StartedAt: &now, CreatedAt: now, UpdatedAt: now,
	}))
	return c
}

func deleteStopProject(t *testing.T, h *stopHarness, c runningChat) {
	t.Helper()
	org := stopOrg
	_, err := projectpurge.New(projectpurge.Deps{DB: h.repo.ORM()}).ScheduleProjectDeletion(context.Background(), c.projectID, stopOwner,
		time.Now().Add(24*time.Hour), core.ProjectDecision{OwnerUserID: stopOwner, OrgID: &org})
	require.NoError(t, err)
}

// reached is what has reached Temporal and the machine so far.
func (h *stopHarness) reached() (cancels, signals, toolCancels []string) {
	h.temporal.mu.Lock()
	defer h.temporal.mu.Unlock()
	for _, call := range h.router.CancelCalls {
		toolCancels = append(toolCancels, call.RequestID)
	}
	return append([]string(nil), h.temporal.cancels...), append([]string(nil), h.temporal.signals...), toolCancels
}

func (h *stopHarness) runStatus(t *testing.T, c runningChat) db.WorkflowStatus {
	t.Helper()
	wf, err := store.LoadWorkflow(context.Background(), h.repo.ORM(), c.chatID)
	require.NoError(t, err)
	return wf.Status
}

func (h *stopHarness) callStatus(t *testing.T, c runningChat) core.ToolCallStatus {
	t.Helper()
	call, err := rowreads.WithRepo(h.repo).GetToolCall(context.Background(), c.callID)
	require.NoError(t, err)
	return call.Status
}

type stopCall struct {
	name string
	// missing is what a caller who may not is answered.
	missing string
	call    func(ctx context.Context, h *stopHarness, c runningChat) error
	// stopped asserts the call's effect below the handler.
	stopped func(t *testing.T, h *stopHarness, c runningChat)
}

func stopCalls() []stopCall {
	paused := func(t *testing.T, h *stopHarness, c runningChat) {
		_, signals, toolCancels := h.reached()
		assert.Contains(t, signals, c.chatID+" "+workflow.SignalPause, "the run is told to pause")
		assert.Contains(t, toolCancels, c.callID, "the running tool is told to stop")
		assert.Equal(t, db.Paused(), h.runStatus(t, c))
		assert.Equal(t, core.ToolCallStatusCancelled, h.callStatus(t, c))
	}
	ended := func(t *testing.T, h *stopHarness, c runningChat) {
		cancels, _, _ := h.reached()
		assert.Contains(t, cancels, c.chatID, "the execution is cancelled")
		assert.Equal(t, db.Cancelled(), h.runStatus(t, c))
	}
	interrupted := func(t *testing.T, h *stopHarness, c runningChat) {
		_, signals, toolCancels := h.reached()
		assert.Contains(t, signals, c.chatID+" "+v2.InterruptThreadSignalName, "the thread is interrupted")
		assert.Contains(t, toolCancels, c.callID, "the running tool is told to stop")
		assert.Equal(t, core.ToolCallStatusCancelled, h.callStatus(t, c))
	}
	return []stopCall{
		{"PauseChat", "chat not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.chat.PauseChat(ctx, connect.NewRequest(&reliantv1.PauseChatRequest{ChatId: c.chatID}))
			return err
		}, paused},
		{"TerminateChat", "chat not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.chat.TerminateChat(ctx, connect.NewRequest(&reliantv1.TerminateChatRequest{ChatId: c.chatID}))
			return err
		}, ended},
		{"InterruptThread", "chat not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.chat.InterruptThread(ctx, connect.NewRequest(&reliantv1.InterruptThreadRequest{ChatId: c.chatID, ThreadId: c.chatID}))
			return err
		}, interrupted},
		{"CancelToolCall", "chat not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.toolCall.CancelToolCall(ctx, connect.NewRequest(&reliantv1.CancelToolCallRequest{ToolCallId: c.callID}))
			return err
		}, func(t *testing.T, h *stopHarness, c runningChat) {
			_, _, toolCancels := h.reached()
			assert.Contains(t, toolCancels, c.callID, "the running tool is told to stop")
			assert.Equal(t, core.ToolCallStatusCancelled, h.callStatus(t, c))
		}},
		{"PauseRun", "run not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.PauseRun(ctx, connect.NewRequest(&reliantv1.PauseRunRequest{RunId: c.chatID}))
			return err
		}, paused},
		{"CancelRun", "run not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.CancelRun(ctx, connect.NewRequest(&reliantv1.CancelRunRequest{RunId: c.chatID}))
			return err
		}, ended},
		{"InterruptRun", "run not found", func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.InterruptRun(ctx, connect.NewRequest(&reliantv1.InterruptRunRequest{RunId: c.chatID}))
			return err
		}, interrupted},
	}
}

func TestTheOwnerOfAChatCanAlwaysStopIt(t *testing.T) {
	testkit.Slow(t, "stops a seeded run in Postgres once per call and state")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	states := []struct {
		name    string
		prepare func(t *testing.T, h *stopHarness, c runningChat)
		ctx     context.Context
	}{
		{"an ordinary chat", nil, stopCtx(stopOwner, stopMember())},
		{"the project is scheduled for deletion", deleteStopProject, stopCtx(stopOwner, stopMember())},
		{"the owner is no longer in the org", nil, stopCtx(stopOwner, stopMembers{})},
		{"membership cannot be read", nil, stopCtx(stopOwner, stopMembers{err: errors.New("unavailable")})},
		{"a credential of the chat's org", nil, authz.WithCredentialOrg(stopCtx(stopOwner, stopMember()), stopOrg)},
	}
	for _, state := range states {
		for _, sc := range stopCalls() {
			t.Run(state.name+"/"+sc.name, func(t *testing.T) {
				h := newStopHarness(t, repo)
				c := h.seed(t)
				if state.prepare != nil {
					state.prepare(t, h, c)
				}
				require.NoError(t, sc.call(state.ctx, h, c))
				sc.stopped(t, h, c)
			})
		}
	}
}

func TestNobodyElseCanStopAChat(t *testing.T) {
	testkit.Slow(t, "seeds a run in Postgres once per call and caller")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	everyone := stopMembers{members: map[string]bool{
		stopOwner + "/" + stopOrg: true, stopOwner + "/globex": true, "stranger/" + stopOrg: true,
	}}
	callers := map[string]context.Context{
		"a stranger":                  stopCtx("stranger", everyone),
		"an end user's session":       authz.WithEndUser(stopCtx(stopOwner, everyone), "another-end-user"),
		"a credential of another org": authz.WithCredentialOrg(stopCtx(stopOwner, everyone), "globex"),
	}
	for name, ctx := range callers {
		for _, sc := range stopCalls() {
			t.Run(name+"/"+sc.name, func(t *testing.T) {
				h := newStopHarness(t, repo)
				c := h.seed(t)
				err := sc.call(ctx, h, c)
				require.Error(t, err)
				ce := svcerr.ToConnect(err)
				assert.Equal(t, connect.CodeNotFound, ce.Code())
				assert.Equal(t, sc.missing, ce.Message())

				cancels, signals, toolCancels := h.reached()
				assert.Empty(t, cancels)
				assert.Empty(t, signals)
				assert.Empty(t, toolCancels)
				assert.Equal(t, db.Active(), h.runStatus(t, c))
				assert.Equal(t, core.ToolCallStatusExecuting, h.callStatus(t, c))
			})
		}
	}
}

// Stopping is all that widens: resuming, reading and signalling a run keep
// asking for a chat the caller may still use.
func TestOnlyStoppingIsOpenToAnOwnerWhoCanNoLongerUseTheChat(t *testing.T) {
	testkit.Slow(t, "seeds runs in Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)

	calls := map[string]func(ctx context.Context, h *stopHarness, c runningChat) error{
		"ResumeChat": func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.chat.ResumeChat(ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: c.chatID}))
			return err
		},
		"ResumeRun": func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.ResumeRun(ctx, connect.NewRequest(&reliantv1.ResumeRunRequest{RunId: c.chatID}))
			return err
		},
		"GetRun": func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.GetRun(ctx, connect.NewRequest(&reliantv1.GetRunRequest{RunId: c.chatID}))
			return err
		},
		"SignalRun": func(ctx context.Context, h *stopHarness, c runningChat) error {
			_, err := h.run.SignalRun(ctx, connect.NewRequest(&reliantv1.SignalRunRequest{RunId: c.chatID}))
			return err
		},
	}
	states := []struct {
		name    string
		prepare func(t *testing.T, h *stopHarness, c runningChat)
		ctx     context.Context
	}{
		{"the project is scheduled for deletion", deleteStopProject, stopCtx(stopOwner, stopMember())},
		{"the owner is no longer in the org", nil, stopCtx(stopOwner, stopMembers{})},
	}
	for _, state := range states {
		for name, call := range calls {
			t.Run(state.name+"/"+name, func(t *testing.T) {
				h := newStopHarness(t, repo)
				c := h.seed(t)
				if state.prepare != nil {
					state.prepare(t, h, c)
				}
				err := call(state.ctx, h, c)
				require.Error(t, err)
				assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%v", err)
				_, signals, _ := h.reached()
				assert.Empty(t, signals)
			})
		}
	}
}
