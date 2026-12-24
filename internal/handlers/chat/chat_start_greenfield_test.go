// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// codePresenceHangingRouter is a daemon that never answers the greenfield
// code-presence probe — the remote, suspended or cold machine the request
// path must not wait on. Every other command behaves like the plain fake.
//
// probed is closed the moment the probe is first sent, so a test learns that
// the request path reached the daemon from the event itself rather than by
// timing the call against a wall clock: StartChat's real database work can
// take seconds on a loaded machine, and a budget it overruns is not the probe.
type codePresenceHangingRouter struct {
	*wakeRecordingRouter
	release chan struct{}
	probed  chan struct{}

	mu     sync.Mutex
	probes int
}

func newCodePresenceHangingRouter(t *testing.T, inner *wakeRecordingRouter) *codePresenceHangingRouter {
	t.Helper()
	r := &codePresenceHangingRouter{
		wakeRecordingRouter: inner,
		release:             make(chan struct{}),
		probed:              make(chan struct{}),
	}
	t.Cleanup(func() { close(r.release) })
	return r
}

func (r *codePresenceHangingRouter) SendDaemonCommand(ctx context.Context, userID string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if commandType == "project.code_presence" {
		r.mu.Lock()
		r.probes++
		if r.probes == 1 {
			close(r.probed)
		}
		r.mu.Unlock()
		// Deliberately ignores ctx: a hung daemon is exactly the case where
		// nothing on the far side honours the caller's deadline.
		<-r.release
		return nil, errors.New("daemon never answered")
	}
	return r.wakeRecordingRouter.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
}

func (r *codePresenceHangingRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, _ string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return r.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
}

func (r *codePresenceHangingRouter) probeCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.probes
}

// StartChat returns once the chat and its first message are committed and
// Temporal has accepted the run. Whether the project directory holds code is
// a question for the user's daemon, which may be remote, suspended or cold, so
// it is asked inside the run — never on the request path, where a daemon that
// does not answer used to hold the response for the probe's whole timeout.
func TestStartChatDoesNotWaitOnTheGreenfieldProbe(t *testing.T) {
	e := newStartDaemonEnv(t)
	router := newCodePresenceHangingRouter(t, e.router)
	e.svc = &Service{
		deps: Deps{
			Writer: messagewrite.Over(e.repo), Repo: catalogpintest.Repo(t, e.repo), Projects: projectaccesstest.For(e.repo),
			Workflows:   store.NewWorkflowExtStore(e.repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(e.repo.ORM()),
			ProjectRows: store.NewProjectExtStore(e.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(e.repo.ORM()),
			Spawns: store.NewToolCallExtStore(e.repo.ORM()), Selections: store.NewChatSelectionExtStore(e.repo.ORM()), Messages: store.NewMessageExtStore(e.repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(e.repo.ORM()), Senders: store.NewThreadExtStore(e.repo.ORM()), Temporal: e.temporal, Router: router,
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(e.repo.ORM()), Announcer: chatupdates.Over(e.repo)}),
			AgentMessages: store.NewAgentMessageExtStore(e.repo.ORM()),
		}, threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(e.repo), Messages: store.NewMessageExtStore(e.repo.ORM()), Senders: store.NewThreadExtStore(e.repo.ORM())}),
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(e.repo), Locks: locks.NewFromORM(e.repo.ORM()), Resolver: questions.NewFromRepo(e.repo), Chats: store.NewChatsWithActivityExtStore(e.repo.ORM()), Workflows: store.NewWorkflowExtStore(e.repo.ORM()), Questions: store.NewQuestionExtStore(e.repo.ORM()), Temporal: e.temporal, Pause: nil}),
	}

	type outcome struct {
		resp *connect.Response[reliantv1.StartChatResponse]
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		resp, err := e.start(t, nil)
		done <- outcome{resp: resp, err: err}
	}()

	// The probe never answers, so a StartChat that sends it never returns:
	// whichever of the two happens first is the verdict, at any machine load.
	var got outcome
	select {
	case got = <-done:
	case <-router.probed:
		t.Fatal("StartChat is waiting on the daemon's project.code_presence probe; " +
			"the request path must return once the chat is committed and the run accepted")
	}
	require.NoError(t, got.err)
	require.NotNil(t, got.resp.Msg.GetChat())

	assert.Zero(t, router.probeCount(),
		"StartChat must not reach the daemon for the greenfield probe at all")
	require.Len(t, e.temporal.inputs, 1)
	assert.True(t, e.temporal.inputs[0].GreenfieldProbe,
		"a new chat's first run must be the one that asks")
}

// sendRecordingTemporal records the WorkflowInput of each root run SendMessage
// starts.
type sendRecordingTemporal struct {
	absorbTestTemporalClient
	mu     sync.Mutex
	inputs []v2.WorkflowInput
}

func (c *sendRecordingTemporal) ExecuteWorkflow(
	ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{},
) (client.WorkflowRun, error) {
	c.mu.Lock()
	for _, a := range args {
		if in, ok := a.(v2.WorkflowInput); ok {
			c.inputs = append(c.inputs, in)
		}
	}
	c.mu.Unlock()
	return c.absorbTestTemporalClient.ExecuteWorkflow(ctx, options, wf, args...)
}

func (c *sendRecordingTemporal) lastInput(t *testing.T) v2.WorkflowInput {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	require.NotEmpty(t, c.inputs, "SendMessage started no run")
	return c.inputs[len(c.inputs)-1]
}

// newFirstTurnSendFixture is a started chat whose run completed, with a daemon
// that never answers the code-presence probe.
func newFirstTurnSendFixture(t *testing.T) (*Service, *codePresenceHangingRouter, *sendRecordingTemporal, *db.TestDB, context.Context, absorbFixture) {
	t.Helper()
	return newClosedRunSendFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
}

// newClosedRunSendFixture is a started chat whose run closed with status,
// which Temporal reports as temporalStatus.
func newClosedRunSendFixture(t *testing.T, status db.WorkflowStatus, temporalStatus enums.WorkflowExecutionStatus) (*Service, *codePresenceHangingRouter, *sendRecordingTemporal, *db.TestDB, context.Context, absorbFixture) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "test-user", status)

	router := newCodePresenceHangingRouter(t, &wakeRecordingRouter{Recorder: &toolexectest.Recorder{}})
	temporal := &sendRecordingTemporal{absorbTestTemporalClient: absorbTestTemporalClient{
		exists: true, status: temporalStatus,
	}}
	svc := &Service{
		deps: Deps{
			Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo),
			Workflows:   store.NewWorkflowExtStore(repo.ORM()),
			Worktrees:   store.NewWorktreeExtStore(repo.ORM()),
			ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
			Spawns: store.NewToolCallExtStore(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal, Router: router,
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil}),
	}
	return svc, router, temporal, repo, ctx, fx
}

// A started chat that already has a turn is past the point the guidance is
// about, so its next run does not probe.
func TestSendMessageLaterTurnDoesNotProbe(t *testing.T) {
	t.Parallel()

	svc, router, temporal, repo, ctx, fx := newFirstTurnSendFixture(t)
	_, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.rootThreadID,
		int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "an earlier turn", nil, nil, nil)
	require.NoError(t, err)

	_, err = svc.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "and another thing"))
	require.NoError(t, err)

	assert.False(t, temporal.lastInput(t).GreenfieldProbe)
	assert.Zero(t, router.probeCount())
}

// A fresh run of a started chat that still has no messages is that chat's
// first turn. SendMessage gets there through the same in-run probe as
// StartChat, and does not wait on the daemon either.
func TestSendMessageFirstTurnDoesNotWaitOnTheGreenfieldProbe(t *testing.T) {
	t.Parallel()

	svc, router, temporal, _, ctx, fx := newFirstTurnSendFixture(t)

	done := make(chan error, 1)
	go func() {
		_, err := svc.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "build me a landing page"))
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-router.probed:
		t.Fatal("SendMessage is waiting on the daemon's project.code_presence probe")
	}
	assert.Zero(t, router.probeCount(),
		"SendMessage must not reach the daemon for the greenfield probe at all")
	assert.True(t, temporal.lastInput(t).GreenfieldProbe,
		"a chat with no messages yet is on its first turn, so its run asks")
}
