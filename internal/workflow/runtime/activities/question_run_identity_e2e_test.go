// Copyright (c) 2025 Reliant Labs
package activities

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// The builtin agent's shape with ask on: a turn, then the question, again
// while the answer has feedback.
const turnThenAskYAML = `
name: agent
entry: [agent_loop]
nodes:
  - id: agent_loop
    type: loop
    while: outputs.has_feedback == true && iter.iteration < 4
    inline:
      outputs:
        has_feedback: "{{has(nodes.ask) && has(nodes.ask.has_feedback) ? nodes.ask.has_feedback : false}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
          save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
          args: {model: mock-model}
        - id: ask
          type: ask_question
          args: {metadata: '{"type":"ask_user","questions":[{"question":"What next?"}]}'}
      edges:
        - {from: call_llm, default: [ask]}
`

// A question that is itself a top-level node, then a turn.
const askNodeYAML = `
name: agent
entry: [ask]
nodes:
  - id: ask
    type: ask_question
    args: {metadata: '{"type":"ask_user","questions":[{"question":"Go ahead?"}]}'}
  - id: call_llm
    type: call_llm
    save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
    args: {model: mock-model}
edges:
  - {from: ask, default: [call_llm]}
`

// Two items side by side in the chat's own thread, each asking the same
// question in the first iteration of a loop of its own: rows that differ in
// nothing but their id.
const parallelAskYAML = `
name: agent
entry: [items]
nodes:
  - id: items
    type: loop
    items: "{{ ['a', 'b'] }}"
    parallel: true
    thread: {mode: inherit}
    inline:
      entry: [rounds]
      nodes:
        - id: rounds
          type: loop
          while: "false"
          inline:
            entry: [ask]
            nodes:
              - id: ask
                type: ask_question
                args: {metadata: '{"type":"ask_user","questions":[{"question":"Go ahead?"}]}'}
`

// An approval, then a turn.
const approvalNodeYAML = `
name: agent
entry: [approve]
nodes:
  - id: approve
    type: approval
    args: {title: "Deploy?"}
  - id: call_llm
    type: call_llm
    save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
    args: {model: mock-model}
edges:
  - {from: approve, default: [call_llm]}
`

// An async question whose answer starts the run that acts on it, and no key.
const asyncContinueYAML = `
name: agent
entry: [offer]
nodes:
  - id: offer
    type: ask_question
    args: {async: true, on_answer: continue, metadata: '{"type":"ask_user","questions":[{"question":"Start a fix?","options":[{"label":"Continue"}]}]}'}
  - id: act
    type: call_llm
    save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
    args: {model: mock-model}
edges:
  - from: offer
    cases:
      - {to: act, condition: "nodes.offer.status == 'answered'"}
`

const (
	answerContinue = `{"answers":[{"question":"","selected":["Continue"],"freetext":""}]}`
	answerFeedback = `{"answers":[{"question":"","selected":[],"freetext":"use plan B"}]}`
)

// askRig runs one chat's workflow with the production activities on a real
// Temporal server and database. The model is scripted; the definition and the
// run-status write are stubbed (newGrantsWorker says why).
type askRig struct {
	t      *testing.T
	repo   *db.TestDB
	chat   string
	client client.Client
	reg    *v2.ActivityRegistry
	raw    []byte
	model  *scriptedModel
	stop   func()
}

type createQuestion = func(context.Context, handlers.QuestionCreateInput) (handlers.QuestionCreateOutput, error)

func newAskRig(t *testing.T, c client.Client, yaml string) *askRig {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	r := &askRig{t: t, repo: repo, chat: seedGrantsChat(t, repo), client: c, model: &scriptedModel{}}
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(context.Background(), &db.Workflow{ID: r.chat, ChatID: r.chat, WorkflowName: "agent", Status: db.Active(), Thread: r.chat}))
	def, err := wfyaml.ParseWorkflow([]byte(yaml))
	require.NoError(t, err)
	r.raw, err = protojson.Marshal(def)
	require.NoError(t, err)
	r.reg = v2.NewActivityRegistry(v2.ActivityRegistryDeps{Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
	RegisterAll(r.reg, &Activities{
		Repo: repo.ORM(), CatalogPins: catalogpintest.New(t, repo),
		// Nothing here interrupts a thread: no signaler, no canceler.
		Threads: threads.New(threads.Deps{
			Repo: rowreads.WithRepo(repo), Chats: chataccess.NewFromORM(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()),
			Senders: store.NewThreadExtStore(repo.ORM()), Signaler: nil, ToolCanceler: nil,
		}),
		ToolsFactory:   tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}),
		ToolExecutor:   newGrantsExecutor(repo),
		ConfigProvider: emptyConfigProvider{},
		DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
			return r.model, nil
		},
	})
	r.work(nil)
	t.Cleanup(func() { r.stop() })
	return r
}

// work starts a worker. create, when set, replaces its QuestionCreate and is
// handed the real one.
func (r *askRig) work(create func(real createQuestion) createQuestion) {
	r.t.Helper()
	w := worker.New(r.client, r.chat, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(v2.DynamicWorkflow, workflow.RegisterOptions{Name: "DynamicWorkflow"})
	fns := map[string]interface{}{}
	for _, name := range r.reg.List() {
		fn, err := r.reg.Get(name)
		require.NoError(r.t, err)
		fns[name] = fn
	}
	fns["ActivityLoadWorkflow"] = func(context.Context, types.LoadWorkflowInput) (v2.LoadedWorkflow, error) {
		return v2.LoadedWorkflow{WorkflowJSON: r.raw}, nil
	}
	fns["WorkflowStatus"] = func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}
	fns["EmitThreadEvent"] = func(context.Context, map[string]interface{}) (interface{}, error) { return nil, nil }
	if create != nil {
		fns["QuestionCreate"] = create(fns["QuestionCreate"].(createQuestion))
	}
	for name, fn := range fns {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	require.NoError(r.t, w.Start())
	r.stop = w.Stop
}

func (r *askRig) start(resume *v2.ResumeInput) string {
	r.t.Helper()
	run, err := r.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID: r.chat, TaskQueue: r.chat, WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING,
	}, "DynamicWorkflow", grantsWorkflowInput(r.chat, resume))
	require.NoError(r.t, err)
	return run.GetRunID()
}

// waiting is the one unanswered question or approval of the chat, once the run
// waits on it: its timer is in the history.
func (r *askRig) waiting(table, run string) string {
	r.t.Helper()
	var id string
	testkit.Eventually(r.t, "the run waits on one unanswered row of "+table, func() bool {
		var n int
		require.NoError(r.t, r.repo.ORM().QueryRow(context.Background(),
			`SELECT count(*), coalesce(min(id), '') FROM `+table+` WHERE chat_id = $1 AND status = 1`, r.chat).Scan(&n, &id))
		return n == 1 && r.events(run)[enumspb.EVENT_TYPE_TIMER_STARTED] > r.events(run)[enumspb.EVENT_TYPE_TIMER_CANCELED]
	})
	return id
}

func (r *askRig) events(run string) map[enumspb.EventType]int {
	r.t.Helper()
	n := map[enumspb.EventType]int{}
	for it := r.client.GetWorkflowHistory(context.Background(), r.chat, run, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT); it.HasNext(); {
		e, err := it.Next()
		require.NoError(r.t, err)
		n[e.GetEventType()]++
	}
	return n
}

func (r *askRig) asked() (n int) {
	r.t.Helper()
	require.NoError(r.t, r.repo.ORM().QueryRow(context.Background(), `SELECT count(*) FROM questions WHERE chat_id = $1`, r.chat).Scan(&n))
	return n
}

// open is the chat's unanswered questions.
func (r *askRig) open() (ids []string) {
	r.t.Helper()
	pending, err := store.NewQuestionExtStore(r.repo.ORM()).ListPendingQuestionsByChat(context.Background(), r.chat)
	require.NoError(r.t, err)
	for _, q := range pending {
		ids = append(ids, q.ID)
	}
	return ids
}

// record stores the answer, as ResolveQuestion does, and deliver signals it.
func (r *askRig) record(id, answer string) {
	r.t.Helper()
	require.NoError(r.t, questions.NewFromRepo(r.repo).ResolveQuestion(context.Background(), id, &answer))
}

func (r *askRig) deliver(id, answer string) {
	r.t.Helper()
	require.NoError(r.t, r.client.SignalWorkflow(context.Background(), r.chat, "", "signal.question."+id, map[string]interface{}{"status": "resolved", "response_data": answer}))
}

func (r *askRig) answer(id, answer string) { r.record(id, answer); r.deliver(id, answer) }

func (r *askRig) completes(run string) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	require.NoError(r.t, r.client.GetWorkflow(ctx, r.chat, run).Get(ctx, nil))
}

func (r *askRig) kill(run string) {
	r.t.Helper()
	require.NoError(r.t, r.client.TerminateWorkflow(context.Background(), r.chat, run, "killed by the test"))
}

// resetToAsk resets run to the task that asked, so QuestionCreate runs again in
// a run with a new id, which it returns.
func (r *askRig) resetToAsk(run string) (string, error) {
	r.t.Helper()
	var askedBy int64
	for it := r.client.GetWorkflowHistory(context.Background(), r.chat, run, false, enumspb.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT); it.HasNext(); {
		e, err := it.Next()
		require.NoError(r.t, err)
		if a := e.GetActivityTaskScheduledEventAttributes(); a.GetActivityType().GetName() == "QuestionCreate" {
			askedBy = a.GetWorkflowTaskCompletedEventId()
		}
	}
	require.NotZero(r.t, askedBy)
	reset, err := r.client.ResetWorkflowExecution(context.Background(), &workflowservice.ResetWorkflowExecutionRequest{
		Namespace: "default", WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: r.chat, RunId: run},
		WorkflowTaskFinishEventId: askedBy, RequestId: uuid.NewString(), Reason: "test",
	})
	return reset.GetRunId(), err
}

func (r *askRig) checkpoint() *v2.ResumeInput {
	return v2.ResumeInputFromDurableState(context.Background(), struct {
		*db.TestDB
		store.ToolCallExtStore
		store.ToolCallResultExtStore
		catalogpin.Service
		rowreads.Workflows
	}{r.repo, store.NewToolCallExtStore(r.repo.ORM()), store.NewToolCallResultExtStore(r.repo.ORM()), catalogpintest.New(r.t, r.repo), rowreads.WorkflowsOf(r.repo)}, r.chat, r.chat)
}

func askServer(t *testing.T) client.Client {
	t.Helper()
	testkit.Slow(t, "boots a Temporal dev server")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	srv, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{LogLevel: "never", ClientOptions: &client.Options{DataConverter: rtemporal.NewFlexibleDataConverter()}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Stop() })
	return srv.Client()
}

var askShapes = map[string]string{"a turn, then the question": turnThenAskYAML, "the question is the node": askNodeYAML}

// Every run of a chat has the chat's workflow id. Its question steps ask for
// themselves: an earlier run's answer is not theirs.
func TestAskQuestion_EachRunOfAChatAsks(t *testing.T) {
	c := askServer(t)
	for name, yaml := range askShapes {
		t.Run("a second message/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			run1 := r.start(nil)
			first := r.waiting("questions", run1)
			r.answer(first, answerContinue)
			r.completes(run1)

			run2 := r.start(nil)
			second := r.waiting("questions", run2)
			assert.NotEqual(t, first, second)
			r.answer(second, answerContinue)
			r.completes(run2)
			assert.Equal(t, 2, r.asked())
		})
		t.Run("a dead run restarted from its checkpoint/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			run1 := r.start(nil)
			first := r.waiting("questions", run1)
			r.kill(run1)
			r.record(first, answerFeedback)

			run2 := r.start(r.checkpoint())
			second := r.waiting("questions", run2)
			assert.NotEqual(t, first, second)
			r.answer(second, answerContinue)
			r.completes(run2)
			assert.Equal(t, 2, r.asked(), "it asks once more, not once per iteration it repeats")
		})
	}
	t.Run("a dead run's open question is replaced by the next run's", func(t *testing.T) {
		r := newAskRig(t, c, askNodeYAML)
		run1 := r.start(nil)
		first := r.waiting("questions", run1)
		r.kill(run1)

		run2 := r.start(r.checkpoint())
		second := r.waiting("questions", run2) // the only open one
		assert.NotEqual(t, first, second)
		assert.Zero(t, r.events(run2)[enumspb.EVENT_TYPE_WORKFLOW_EXECUTION_SIGNALED], "closing it tells the run nothing")
		r.kill(run2)
		r.record(second, answerContinue)
		reset, err := r.resetToAsk(run2)
		require.NoError(t, err)
		r.completes(reset)
		assert.Equal(t, 2, r.asked(), "the second run asks nothing again")
	})
	t.Run("parallel items of one run each keep their question", func(t *testing.T) {
		r := newAskRig(t, c, parallelAskYAML)
		run := r.start(nil)
		var open []string
		testkit.Eventually(t, "both items wait", func() bool {
			open = r.open()
			return len(open) == 2 && r.events(run)[enumspb.EVENT_TYPE_TIMER_STARTED] == 2
		})
		for _, id := range open {
			r.answer(id, answerContinue)
		}
		r.completes(run)
		assert.Equal(t, 2, r.asked())
	})
	t.Run("a loop asks in every iteration", func(t *testing.T) {
		r := newAskRig(t, c, turnThenAskYAML)
		run := r.start(nil)
		first := r.waiting("questions", run)
		r.answer(first, answerFeedback)
		second := r.waiting("questions", run)
		assert.NotEqual(t, first, second)
		r.answer(second, answerContinue)
		r.completes(run)
		assert.Equal(t, 2, r.asked())
	})
	t.Run("an approval asks in every run", func(t *testing.T) {
		r := newAskRig(t, c, approvalNodeYAML)
		approve := func(id string) {
			require.NoError(t, store.UpdateApprovalStatus(context.Background(), r.repo.ORM(), id, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), nil, nil, nil, ptrTo(time.Now().UTC())))
			require.NoError(t, r.client.SignalWorkflow(context.Background(), r.chat, "", "signal.approval."+id, map[string]interface{}{"status": "approved"}))
		}
		run1 := r.start(nil)
		first := r.waiting("approvals", run1)
		approve(first)
		r.completes(run1)
		run2 := r.start(nil)
		second := r.waiting("approvals", run2)
		assert.NotEqual(t, first, second)
		approve(second)
		r.completes(run2)
	})
}

// A run that is reset and replayed is the same run: the answer it was given
// while it was dead still reaches it, and it asks nothing twice.
func TestAskQuestion_AResumedRunKeepsItsAnswer(t *testing.T) {
	c := askServer(t)
	for name, yaml := range askShapes {
		t.Run("waiting/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			run := r.start(nil)
			id := r.waiting("questions", run)
			r.kill(run)
			r.record(id, answerContinue)
			reset, err := wf.ResetInterruptedWorkflow(context.Background(), c, "default", r.chat, run, enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED)
			require.NoError(t, err)
			r.deliver(id, answerContinue)
			r.completes(reset.NewRunID)
			assert.Equal(t, 1, r.asked())
		})
		// Reset to the task that asked: QuestionCreate runs again in a run
		// with a new id, and finds the question the run asked before.
		t.Run("before it asked/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			run := r.start(nil)
			id := r.waiting("questions", run)
			r.kill(run)
			r.record(id, answerContinue)
			reset, err := r.resetToAsk(run)
			require.NoError(t, err)
			r.completes(reset)
			assert.Equal(t, 1, r.asked())
		})
	}
}

// A release does not lose a question that is waiting: a worker of the previous
// one wrote it under a random id, and this one's finishes the run.
func TestAskQuestion_AQuestionThePreviousReleaseAsked(t *testing.T) {
	c := askServer(t)
	// The previous release's QuestionCreate, for a step nobody asked before.
	previous := func(r *askRig) createQuestion {
		return func(ctx context.Context, in handlers.QuestionCreateInput) (handlers.QuestionCreateOutput, error) {
			q := &db.Question{
				ID: uuid.NewString(), ChatID: in.ChatID, WorkflowID: in.WorkflowID, TemporalWorkflowID: in.TemporalWorkflowID, ThreadID: in.ThreadID,
				StepID: in.StepID, LoopIteration: &in.LoopIteration, Status: db.QuestionStatusPending, Metadata: in.Metadata, CreatedAt: time.Now().UTC(),
			}
			if in.LoopNodeID != "" {
				q.LoopNodeID = &in.LoopNodeID
			}
			return handlers.QuestionCreateOutput{QuestionID: q.ID}, questions.NewFromRepo(r.repo).CreateQuestion(ctx, q)
		}
	}
	for name, yaml := range askShapes {
		t.Run("waiting/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			r.stop()
			r.work(func(createQuestion) createQuestion { return previous(r) })
			run := r.start(nil)
			id := r.waiting("questions", run)
			r.stop()
			r.work(nil)
			r.answer(id, answerContinue)
			r.completes(run)
			assert.Equal(t, 1, r.asked())
		})
		t.Run("its result lost/"+name, func(t *testing.T) {
			r := newAskRig(t, c, yaml)
			r.stop()
			var once sync.Once
			r.work(func(real createQuestion) createQuestion {
				return func(ctx context.Context, in handlers.QuestionCreateInput) (out handlers.QuestionCreateOutput, err error) {
					first := false
					once.Do(func() { first = true })
					if !first {
						return real(ctx, in)
					}
					if _, err := previous(r)(ctx, in); err != nil {
						return out, err
					}
					return out, fmt.Errorf("the worker went away")
				}
			})
			run := r.start(nil)
			r.answer(r.waiting("questions", run), answerContinue)
			r.completes(run)
			assert.Equal(t, 2, r.asked(), "the retry replaced the open question")
		})
	}
}

// The answer to an async question with on_answer: continue starts a run of the
// same workflow in the same chat. That run reads the answer and acts on it; it
// does not post the question again, which would start a run per answer without
// end.
func TestAskQuestion_TheRunAnAsyncAnswerStartsActsOnIt(t *testing.T) {
	c := askServer(t)
	r := newAskRig(t, c, asyncContinueYAML)
	r.completes(r.start(nil))
	var id string
	require.NoError(t, r.repo.ORM().QueryRow(context.Background(), `SELECT id FROM questions WHERE chat_id = $1 AND status = 1`, r.chat).Scan(&id))
	require.Empty(t, r.model.offered, "nothing to act on yet")
	r.record(id, answerContinue)

	r.completes(r.start(nil))
	assert.Equal(t, 1, r.asked(), "it asks nothing again")
	assert.Len(t, r.model.offered, 1, "it acts on the answer")
}
