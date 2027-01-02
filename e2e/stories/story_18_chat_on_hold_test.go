// Copyright (c) 2027 Reliant Labs
//
//go:build e2e

package stories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"google.golang.org/grpc"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/holdsweep"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// heldStory is a run that waits for an answer, in a project that is deleted and
// restored around it.
type heldStory struct {
	*Harness
	chatID, workflowID string
	question           *db.Question
}

func startHeldStory(t *testing.T) *heldStory {
	t.Helper()
	h := newHarness(t, NewScriptedLLM(Turn{Text: "Here is my first answer."}, Turn{Text: "Here is my second answer."}))
	created := h.StartChat("builtin://agent", "Answer, then wait for me", map[string]any{"mode": "auto", "ask": true})
	s := &heldStory{Harness: h, chatID: created.Chat.Id, workflowID: created.WorkflowId}
	s.question = h.WaitPendingQuestion(s.chatID)
	h.WaitWorkflowStatus(s.workflowID, db.Active())
	return s
}

// noCommands is a machine that runs nothing, so there is nothing to cancel.
type noCommands struct{}

func (noCommands) SendToolExecutionCancel(context.Context, string, string, string) error { return nil }

var errProcessDied = errors.New("the process died")

// dyingRuns is a pass whose process dies around the send of a pause: before the
// pause went out, or after, before the run's row was written.
type dyingRuns struct {
	holdsweep.Runs
	temporal temporalclient.Client
	sends    bool
}

func (r dyingRuns) PauseWorkflow(ctx context.Context, workflowID, _, _ string) error {
	if r.sends {
		if err := r.temporal.SignalWorkflow(ctx, workflowID, "", workflow.SignalPause, nil); err != nil {
			return err
		}
	}
	return errProcessDied
}

// pass is one pass of the production sweeper over this database, which stops
// runs through pauses.
func (s *heldStory) pass(pauses holdsweep.Runs) error {
	s.T.Helper()
	return s.sweeper(pauses).Pass(context.Background())
}

func (s *heldStory) sweeper(pauses holdsweep.Runs) *holdsweep.Sweeper {
	s.T.Helper()
	orm := s.Stack.Repo.ORM()
	elect, err := dblock.New(dblock.Deps{Sessions: s.Stack.Repo.DB()})
	require.NoError(s.T, err)
	control := runs.New(runs.Deps{
		Repo: rowreads.WithRepo(s.Stack.Repo), Locks: locks.NewFromORM(orm), Resolver: questions.NewFromRepo(s.Stack.Repo),
		Chats: store.NewChatsWithActivityExtStore(orm), Workflows: store.NewWorkflowExtStore(orm), Questions: store.NewQuestionExtStore(orm),
		Temporal: s.Stack.Temporal, Pause: s.Pause, Waits: nil,
	})
	sweeper, err := holdsweep.New(holdsweep.Deps{
		Mode: holdsweep.On, Store: store.NewChatHoldExtStore(orm), Chats: store.NewChatExtStore(orm), Runs: pauses,
		ChatLocks: control, Compactions: control,
		ToolCalls: threads.New(threads.Deps{
			Repo: rowreads.WithRepo(s.Stack.Repo), Chats: chataccess.NewFromORM(orm), Messages: store.NewMessageExtStore(orm),
			Senders: store.NewThreadExtStore(orm), Signaler: s.Stack.Temporal, ToolCanceler: noCommands{},
		}),
		Locks: elect, Overdue: func(int) {},
	})
	require.NoError(s.T, err)
	return sweeper
}

func (s *heldStory) inProject(do func(ctx context.Context, project *db.Project) error) {
	s.T.Helper()
	project, err := store.GetProject(s.Ctx, s.Stack.Repo.ORM(), s.ProjectID)
	require.NoError(s.T, err)
	require.NoError(s.T, s.Stack.Repo.ORM().RunTx(s.Ctx, orm.ReadCommitted, func(ctx context.Context) error { return do(ctx, project) }))
}

func (s *heldStory) deleteProject() {
	s.T.Helper()
	s.inProject(func(ctx context.Context, project *db.Project) error {
		_, err := store.ScheduleProjectDeletion(ctx, s.Stack.Repo.ORM(), project.ID, s.UserID, time.Now().Add(7*24*time.Hour), project.Decision())
		return err
	})
}

func (s *heldStory) restoreProject() {
	s.T.Helper()
	s.inProject(func(ctx context.Context, project *db.Project) error {
		_, err := store.RestoreProjectDeletion(ctx, s.Stack.Repo.ORM(), project.ID, project.Decision())
		return err
	})
}

// diesAroundThePause deletes the project, lets the pass that pauses the run die
// before or after the pause went out, and restores the project. The run's row
// reads running and the hold has ended.
func (s *heldStory) diesAroundThePause(sent bool) {
	s.T.Helper()
	s.deleteProject()
	require.ErrorIs(s.T, s.pass(dyingRuns{Runs: s.Pause, temporal: s.Stack.Temporal, sends: sent}), errProcessDied)
	require.Equal(s.T, []core.ChatHold{{Reason: core.ChatHoldProjectDeleted}}, s.holds())
	s.restoreProject()
	require.Equal(s.T, endedHold, s.holds())
	require.Equal(s.T, db.Active(), s.status())
}

var endedHold = []core.ChatHold{{Reason: core.ChatHoldProjectDeleted, Ended: true}}

// aMinutePasses is the time after which a pause that was about to be sent has
// either arrived or never will.
func (s *heldStory) aMinutePasses() {
	s.T.Helper()
	_, err := s.Stack.Repo.ORM().Exec(s.Ctx, `UPDATE chat_holds SET pause_sent_at = pause_sent_at - interval '61 seconds' WHERE chat_id = $1`, s.chatID)
	require.NoError(s.T, err)
}

func (s *heldStory) holds() []core.ChatHold {
	s.T.Helper()
	holds, err := store.ListChatHolds(s.Ctx, s.Stack.Repo.ORM(), s.chatID)
	require.NoError(s.T, err)
	return holds
}

func (s *heldStory) status() db.WorkflowStatus {
	s.T.Helper()
	wf, err := store.LoadWorkflow(s.Ctx, s.Stack.Repo.ORM(), s.workflowID)
	require.NoError(s.T, err)
	return wf.Status
}

// lateMessage is the end of a send that found the run's agent still listening:
// the message is queued and the run told, whatever the run does by then.
func (s *heldStory) lateMessage(text string) {
	s.T.Helper()
	mailbox := agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(s.Stack.Repo.ORM()), Announcer: chatupdates.Over(s.Stack.Repo)})
	require.NoError(s.T, mailbox.EnqueueAgentMessage(s.Ctx, &db.AgentMessage{
		ID: uuid.NewString(), ChatID: s.chatID, FromThreadID: s.workflowID, ToThreadID: s.workflowID,
		Kind: core.AgentMessageKindHumanMessage, Body: text, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now(),
	}))
	require.NoError(s.T, s.Stack.Temporal.SignalWorkflow(s.Ctx, s.workflowID, "", threadwake.SignalName,
		threadwake.Signal{Thread: s.workflowID, Reason: threadwake.ReasonMailbox, FromUser: true}))
}

// waitParked waits until the run has nothing under way: no activity, and no
// workflow task that could start one.
func (s *heldStory) waitParked() {
	s.T.Helper()
	s.eventually("the run to stop working", func() (bool, string) {
		d, err := s.Stack.Temporal.DescribeWorkflowExecution(s.Ctx, s.workflowID, "")
		if err != nil {
			return false, err.Error()
		}
		return len(d.GetPendingActivities()) == 0 && d.GetPendingWorkflowTask() == nil,
			fmt.Sprintf("%d activities pending", len(d.GetPendingActivities()))
	})
}

func (s *heldStory) resume() error {
	_, err := s.ChatSvc.ResumeChat(s.Ctx, connect.NewRequest(&reliantv1.ResumeChatRequest{ChatId: s.chatID}))
	return err
}

func (s *heldStory) requireAnswerRefused() {
	s.T.Helper()
	answer := `{"answers":[{"question":"","selected":["Continue"],"freetext":""}]}`
	_, err := s.QuestionSvc.ResolveQuestion(s.Ctx, connect.NewRequest(&reliantv1.ResolveQuestionRequest{QuestionId: s.question.ID, Action: "reply", ResponseData: &answer}))
	require.Error(s.T, err)
	require.True(s.T, chathold.Held(err), "%v", err)
	pending, err := s.NewestPendingQuestion(s.chatID)
	require.NoError(s.T, err)
	require.NotNil(s.T, pending, "the question stays open")
}

// goesOn checks that the chat is free and its run takes an answer: one more
// turn, and it finishes.
func (s *heldStory) goesOn() {
	s.T.Helper()
	require.Empty(s.T, s.holds())
	require.Equal(s.T, db.Active(), s.status())
	require.Len(s.T, s.LLM.StreamCalls(), 1)
	s.ResolveQuestion(s.question.ID, []string{"Provide feedback"}, "Say it again")
	next := s.WaitPendingQuestion(s.chatID)
	require.NotEqual(s.T, s.question.ID, next.ID)
	s.ResolveQuestion(next.ID, []string{"Continue"}, "")
	s.WaitTemporalWorkflowDone(s.workflowID)
	s.WaitWorkflowStatus(s.workflowID, db.Completed())
	assert.Len(s.T, s.LLM.StreamCalls(), 2)
}

// unreadableHistory is a Temporal that takes signals and cannot say what is in
// a run's history.
type unreadableHistory struct{ temporalclient.Client }

type noReverseHistory struct {
	workflowservice.WorkflowServiceClient
}

func (c unreadableHistory) WorkflowService() workflowservice.WorkflowServiceClient {
	return noReverseHistory{c.Client.WorkflowService()}
}

func (noReverseHistory) GetWorkflowExecutionHistoryReverse(context.Context, *workflowservice.GetWorkflowExecutionHistoryReverseRequest, ...grpc.CallOption) (*workflowservice.GetWorkflowExecutionHistoryReverseResponse, error) {
	return nil, errors.New("unreachable")
}

// activityGate stops a run at the start of one activity until the story lets it
// go on.
type activityGate struct {
	name, status     string
	reached, release chan struct{}
	once             sync.Once
}

func newActivityGate(t *testing.T, name, status string) *activityGate {
	g := &activityGate{name: name, status: status, reached: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(g.open)
	return g
}

func (g *activityGate) open() { g.once.Do(func() { close(g.release) }) }

// stop is called at the start of the activity called name, with what it was
// given.
func (g *activityGate) stop(name string, given []byte) {
	if name != g.name || (g.status != "" && !strings.Contains(string(given), `"status":"`+g.status+`"`)) {
		return
	}
	select {
	case <-g.reached: // only the first time
	default:
		close(g.reached)
		<-g.release
	}
}

// Story 18: a chat's project is deleted while its run waits for an answer. The
// run is paused and goes on only when its owner continues it after a restore,
// also when the process that paused it died around the pause.
//
// The cases run one after another: a pass sees every deleted project in the
// database the stories share.
func TestStory18_ChatOnHold(t *testing.T) {
	t.Parallel()

	t.Run("paused, restored and continued", func(t *testing.T) {
		s := startHeldStory(t)
		s.deleteProject()
		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status())
		s.restoreProject()
		require.Equal(t, endedHold, s.holds())
		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status(), "nothing goes on by itself")
		s.requireAnswerRefused()
		require.NoError(t, s.resume())
		s.goesOn()
	})

	t.Run("the pause never went out, the loop comes first", func(t *testing.T) {
		s := startHeldStory(t)
		s.diesAroundThePause(false)
		require.Error(t, s.pass(s.Pause), "the pause may still be on its way")
		err := s.resume()
		require.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
		s.requireAnswerRefused()
		s.aMinutePasses()
		require.NoError(t, s.pass(s.Pause))
		s.goesOn()
	})

	t.Run("the pause went out, the loop comes first", func(t *testing.T) {
		s := startHeldStory(t)
		s.diesAroundThePause(true)
		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status())
		require.Equal(t, endedHold, s.holds())
		require.NoError(t, s.resume())
		s.goesOn()
	})

	t.Run("the pause never went out, the owner comes first", func(t *testing.T) {
		s := startHeldStory(t)
		s.diesAroundThePause(false)
		s.aMinutePasses()
		require.NoError(t, s.resume())
		s.goesOn()
	})

	t.Run("the pause went out, the owner comes first", func(t *testing.T) {
		s := startHeldStory(t)
		s.diesAroundThePause(true)
		require.NoError(t, s.resume())
		s.goesOn()
	})

	t.Run("an earlier pause that was ended does not count", func(t *testing.T) {
		s := startHeldStory(t)
		_, err := s.ChatSvc.PauseChat(s.Ctx, connect.NewRequest(&reliantv1.PauseChatRequest{ChatId: s.chatID}))
		require.NoError(t, err)
		require.NoError(t, s.resume())
		s.WaitWorkflowStatus(s.workflowID, db.Active())
		s.diesAroundThePause(false)
		s.aMinutePasses()
		require.NoError(t, s.pass(s.Pause))
		s.goesOn()
	})

	t.Run("an unreadable history changes nothing until it can be read", func(t *testing.T) {
		s := startHeldStory(t)
		s.diesAroundThePause(true)
		s.aMinutePasses()
		repo := s.Stack.Repo
		blind := workflow.NewPauseService(workflow.PauseServiceDeps{Temporal: unreadableHistory{s.Stack.Temporal}, Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
		require.Error(t, s.pass(blind))
		require.Equal(t, endedHold, s.holds())
		require.Equal(t, db.Active(), s.status())
		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status())
		require.NoError(t, s.resume())
		s.goesOn()
	})

	// A message that reaches a run as it ends is taken up by a new run of the
	// same workflow, which knows nothing of a pause the old one was sent.
	t.Run("a pause that reaches a run as it hands over stops the next run", func(t *testing.T) {
		ending := newActivityGate(t, "WorkflowStatus", "completed")
		var next atomic.Pointer[activityGate]
		h := newHarness(t, NewScriptedLLM(
			Turn{Text: "Here is my first answer."},
			Turn{Text: "One more step.", ToolCalls: []message.ToolCall{ToolCall("call-more", tools.ShellToolName, `{"command":"echo more"}`)}},
			Turn{Text: "Here is my second answer."},
		), WithActivityHook(func(ctx context.Context, in *interceptor.ExecuteActivityInput) {
			info := activity.GetInfo(ctx)
			if info.WorkflowType.Name != "DynamicWorkflow" {
				return
			}
			given, _ := json.Marshal(in.Args)
			ending.stop(info.ActivityType.Name, given)
			if g := next.Load(); g != nil {
				g.stop(info.ActivityType.Name, given)
			}
		}))
		created := h.StartChat("builtin://agent", "Answer", map[string]any{"mode": "auto"})
		s := &heldStory{Harness: h, chatID: created.Chat.Id, workflowID: created.WorkflowId}
		testkit.Receive(t, "the run to end", (<-chan struct{})(ending.reached))
		s.lateMessage("One more thing")
		s.deleteProject()
		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status())

		turn := newActivityGate(t, "CallLLM", "")
		next.Store(turn)
		ending.open()
		testkit.Receive(t, "the next run to take a turn", (<-chan struct{})(turn.reached))
		require.Equal(t, db.Active(), s.status(), "the pause went to the run that ended")
		require.Equal(t, []core.ChatHold{{Reason: core.ChatHoldProjectDeleted}}, s.holds())

		require.NoError(t, s.pass(s.Pause))
		require.Equal(t, db.Paused(), s.status())
		turn.open()
		// Its turn asked for a tool. That never runs, nor does another turn.
		s.waitParked()
		require.Equal(t, db.Paused(), s.status())
		require.Len(t, s.LLM.StreamCalls(), 2)

		s.restoreProject()
		require.NoError(t, s.resume())
		s.WaitTemporalWorkflowDone(s.workflowID)
		s.WaitWorkflowStatus(s.workflowID, db.Completed())
		require.Len(t, s.LLM.StreamCalls(), 3)
	})
}
