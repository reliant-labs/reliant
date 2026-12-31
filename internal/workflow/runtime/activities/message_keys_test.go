// Copyright (c) 2025 Reliant Labs
package activities

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/stopnudge"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// The builtin agent's turn, reduced to the parts that decide another turn.
const messageKeyLoop = `
name: agent
entry: [agent_loop]
nodes:
  - id: agent_loop
    type: loop
    while: (outputs.continuation != '' || outputs.pending_inbox == true) && iter.iteration < 6
    inline:
      outputs:
        continuation: "{{has(nodes.call_llm) && has(nodes.call_llm.continuation) ? nodes.call_llm.continuation : ''}}"
        pending_inbox: "{{has(nodes.call_llm) && has(nodes.call_llm.pending_inbox) ? nodes.call_llm.pending_inbox : false}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
          save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
          args:
            model: mock-model
            continuation: "{{has(outputs.continuation) ? outputs.continuation : ''}}"
`

type msgTurn struct {
	text      string
	call      bool
	callID    string        // the call's id, "call-1" when empty
	hang      bool          // stream the text and the call, then never finish
	taken     chan struct{} // closed once a hanging turn's events were all processed
	truncated bool          // finish on the output cap
	release   chan struct{} // finish only once closed
}

type msgModel struct {
	*scriptedModel
	mu    sync.Mutex
	turns []msgTurn
	reads []string
	next  int
}

func (m *msgModel) take(msgs []message.Message) msgTurn {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reads = append(m.reads, readLine(msgs))
	i := m.next
	m.next++
	if i < len(m.turns) {
		return m.turns[i]
	}
	return msgTurn{text: "unscripted"}
}

// readLine is a history on one line, with the tool calls it makes and answers.
func readLine(msgs []message.Message) string {
	var h []string
	for _, x := range msgs {
		line := fmt.Sprintf("%s:%q", x.Role, clip(x.Content().Text))
		for _, c := range x.ToolCalls() {
			line += " calls " + c.ID
		}
		for _, res := range x.ToolResults() {
			line += " answers " + res.ToolCallID
		}
		h = append(h, line)
	}
	return strings.Join(h, " | ")
}
func (m *msgModel) readHistory() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.reads...)
}

func (m *msgModel) started() int { m.mu.Lock(); defer m.mu.Unlock(); return m.next }
func (m *msgModel) StreamResponse(ctx context.Context, _ []string, msgs []message.Message, _ []tools.Tool) <-chan llm.DriverEvent {
	turn := m.take(msgs)
	ch := make(chan llm.DriverEvent)
	go func() {
		defer close(ch)
		ch <- llm.DriverEvent{Type: llm.EventContentDelta, Content: turn.text}
		if turn.call {
			tc := message.ToolCall{ID: cmp.Or(turn.callID, "call-1"), Name: "load_tool", Input: "{}", Type: "function", Finished: true}
			ch <- llm.DriverEvent{Type: llm.EventToolUseStart, ToolCall: &tc}
			ch <- llm.DriverEvent{Type: llm.EventToolUseStop, ToolCall: &tc}
			ch <- llm.DriverEvent{Type: llm.EventComplete, Response: &llm.DriverResponse{Content: turn.text, ToolCalls: []message.ToolCall{tc}, FinishReason: message.FinishReasonToolUse, Usage: llm.TokenUsage{TokenCount: 1}}}
			if !turn.hang {
				return
			}
		}
		if turn.hang {
			if turn.taken != nil {
				// An event nothing reads: whoever takes it has processed the
				// ones before it.
				ch <- llm.DriverEvent{Type: llm.EventToolUseDelta}
				close(turn.taken)
			}
			<-ctx.Done()
			return
		}
		if turn.release != nil {
			select {
			case <-turn.release:
			case <-ctx.Done():
				return
			}
		}
		fin := message.FinishReasonEndTurn
		if turn.truncated {
			fin = message.FinishReasonMaxTokens
		}
		ch <- llm.DriverEvent{Type: llm.EventComplete, Response: &llm.DriverResponse{Content: turn.text, FinishReason: fin, Usage: llm.TokenUsage{TokenCount: 1}}}
	}()
	return ch
}

func clip(s string) string {
	if len(s) > 46 {
		return s[:46] + "…"
	}
	return s
}

type hubPublisher struct{ hub *stopnudge.Hub }

func (p hubPublisher) Publish(_ string, data []byte) error { p.hub.HandleMessage(data); return nil }

type msgRig struct {
	t      *testing.T
	repo   *db.TestDB
	chat   string
	user   string
	client client.Client
	model  *msgModel
	thr    *threads.Service

	interceptors []interceptor.WorkerInterceptor
	worker       worker.Worker        // the one newMsgRigFrom started
	newWorker    func() worker.Worker // another on the same queue, not started
	// saving, when set, replaces the write of a node's message.
	saving func(ctx context.Context, attempt int32, write func(context.Context) (*reliantv1.SaveMessageOutput, error)) (*reliantv1.SaveMessageOutput, error)
	// turnCtx is the context of the newest model call's activity.
	turnCtx atomic.Value
}

// WriteMessage writes a node's message as production does.
func (r *msgRig) WriteMessage(ctx context.Context, rtx types.RuntimeContext, args *reliantv1.SaveMessageNodeArgs, identity types.MessageIdentity) (*reliantv1.SaveMessageOutput, error) {
	write := func(ctx context.Context) (*reliantv1.SaveMessageOutput, error) {
		return handlers.NewSaveMessageActivity(handlers.SaveMessageDeps{Store: rowreads.WithRepo(r.repo), Threads: r.thr}).WriteMessage(ctx, rtx, args, identity)
	}
	if r.saving == nil {
		return write(ctx)
	}
	return r.saving(ctx, identity.Attempt, write)
}

// untilStopped waits for the stop to reach the activity whose reply is being saved.
func (r *msgRig) untilStopped() { <-r.turnCtx.Load().(context.Context).Done() }

// lostReport loses the answer of CallLLM's attempt 1, as a worker that dies
// after the save does. With cancelAt it cancels the attempt first, when the
// script says so.
type lostReport struct {
	interceptor.WorkerInterceptorBase
	cancelAt chan struct{}
	// between runs after attempt 1 has saved and before attempt 2 starts.
	between func()
	mu      sync.Mutex
	id      string
}

func (l *lostReport) first(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.id == "" {
		l.id = id
	}
	return l.id == id
}

type lostReportActivity struct {
	interceptor.ActivityInboundInterceptorBase
	root *lostReport
}

func (l *lostReport) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	a := &lostReportActivity{root: l}
	a.Next = next
	return a
}
func (a *lostReportActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	info := activity.GetInfo(ctx)
	if info.ActivityType.Name != "CallLLM" || info.Attempt != 1 || !a.root.first(info.ActivityID) {
		return a.Next.ExecuteActivity(ctx, in)
	}
	cut, cancel := context.WithCancel(ctx)
	defer cancel()
	if a.root.cancelAt != nil {
		go func() { <-a.root.cancelAt; cancel() }()
	}
	_, err := a.Next.ExecuteActivity(cut, in)
	if a.root.between != nil {
		a.root.between()
	}
	return nil, fmt.Errorf("the worker died before it reported (inner err %v)", err)
}

func newMsgRig(t *testing.T, turns ...msgTurn) *msgRig { return newMsgRigWith(t, nil, turns...) }
func newMsgRigWith(t *testing.T, ic []interceptor.WorkerInterceptor, turns ...msgTurn) *msgRig {
	return newMsgRigFrom(t, messageKeyLoop, ic, turns...)
}

func newMsgRigFrom(t *testing.T, source string, ic []interceptor.WorkerInterceptor, turns ...msgTurn) *msgRig {
	return newMsgRigWithAction(t, source, nil, ic, turns...)
}

// newMsgRigWithAction is newMsgRigFrom with its action nodes run by action,
// when it is set.
func newMsgRigWithAction(t *testing.T, source string, action func(*db.TestDB) *handlers.ActionActivity, ic []interceptor.WorkerInterceptor, turns ...msgTurn) *msgRig {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	r := &msgRig{t: t, repo: repo, chat: seedGrantsChat(t, repo), interceptors: ic, model: &msgModel{scriptedModel: &scriptedModel{}, turns: turns}}
	require.NoError(t, repo.ORM().QueryRow(context.Background(), `SELECT user_id FROM chats WHERE id = $1`, r.chat).Scan(&r.user))
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(context.Background(), &db.Workflow{ID: r.chat, ChatID: r.chat, WorkflowName: "agent", Status: db.Active(), Thread: r.chat}))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	srv, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{LogLevel: "never", ClientOptions: &client.Options{DataConverter: rtemporal.NewFlexibleDataConverter()}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Stop() })
	// As in production: a stop request nudges the workflow's activities.
	hub := stopnudge.NewHub()
	r.client = stopnudge.Wrap(srv.Client(), hubPublisher{hub}, wf.SignalPause, v2.InterruptThreadSignalName)
	r.thr = threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
		Chats: chataccess.NewFromORM(repo.ORM()), Signaler: r.client, ToolCanceler: nil})

	def, err := wfyaml.ParseWorkflow([]byte(source))
	require.NoError(t, err)
	raw, err := protojson.Marshal(def)
	require.NoError(t, err)
	reg := v2.NewActivityRegistry(v2.ActivityRegistryDeps{Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
	reg.SetStopNudges(hub)
	RegisterAll(reg, &Activities{
		Repo: repo.ORM(), CatalogPins: catalogpintest.New(t, repo),
		Threads: r.thr, ToolsFactory: tools.NewToolsFactory(&tools.ToolsOptions{Repo: repo.ORM()}),
		ToolExecutor: newGrantsExecutor(repo), ConfigProvider: emptyConfigProvider{},
		DriverResolver: func(ctx context.Context, _ string, _ models.Preferences, _ ...llm.DriverOption) (llm.Driver, error) {
			r.turnCtx.Store(ctx)
			return r.model, nil
		},
	})
	if action != nil {
		v2.RegisterActivity(reg, action(repo))
	}
	reg.SetMessageWriter(r)
	r.newWorker = func() worker.Worker { return newMsgWorker(t, r, srv.Client(), reg, raw) }
	r.worker = r.newWorker()
	require.NoError(t, r.worker.Start())
	t.Cleanup(r.worker.Stop)
	return r
}

func newMsgWorker(t *testing.T, r *msgRig, c client.Client, reg *v2.ActivityRegistry, raw []byte) worker.Worker {
	w := worker.New(c, "message-keys", temporaltest.WorkerOptions(worker.Options{Interceptors: r.interceptors, WorkerStopTimeout: 10 * time.Second}))
	w.RegisterWorkflowWithOptions(func(ctx workflow.Context, chatID string) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		return workflow.ExecuteActivity(ctx, "UsageLimitWait", handlers.UsageLimitWaitInput{
			ChatID: chatID, Thread: chatID, WorkflowID: chatID, Notice: "switch_provider", Provider: "a", Model: "b",
		}).Get(ctx, nil)
	}, workflow.RegisterOptions{Name: "ProviderNotice"})
	w.RegisterWorkflowWithOptions(v2.DynamicWorkflow, workflow.RegisterOptions{Name: "DynamicWorkflow"})
	stub := map[string]interface{}{
		"ActivityLoadWorkflow": func(context.Context, types.LoadWorkflowInput) (v2.LoadedWorkflow, error) {
			return v2.LoadedWorkflow{WorkflowJSON: raw}, nil
		},
		"WorkflowStatus": func(context.Context, map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{"success": true}, nil
		},
		"EmitThreadEvent": func(context.Context, map[string]interface{}) (interface{}, error) { return nil, nil },
	}
	for _, name := range reg.List() {
		if stub[name] != nil {
			continue
		}
		fn, err := reg.Get(name)
		require.NoError(t, err)
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	for name, fn := range stub {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	return w
}

func (r *msgRig) start() client.WorkflowRun {
	run, err := r.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{ID: r.chat, TaskQueue: "message-keys", WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING}, "DynamicWorkflow", grantsWorkflowInput(r.chat, nil))
	require.NoError(r.t, err)
	return run
}

func (r *msgRig) turnStarted(n int) {
	require.Eventually(r.t, func() bool { return r.model.started() >= n }, 40*time.Second, 50*time.Millisecond, "turn %d never started; reads %v", n, r.model.readHistory())
	time.Sleep(700 * time.Millisecond) // let the activity take the delta in
}

func (r *msgRig) complete(run client.WorkflowRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	require.NoError(r.t, run.Get(ctx, nil))
}

func (r *msgRig) say(text string) {
	_, err := messagewrite.Over(r.repo).SaveMessageToThread(context.Background(), r.chat, r.chat, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), text, &r.chat, nil, nil)
	require.NoError(r.t, err)
}

// interrupt is what the product does: queue the person's message, then
// InterruptThread.
func (r *msgRig) interrupt(text string) {
	ctx := context.Background()
	require.NoError(r.t, store.EnqueueAgentMessage(ctx, r.repo.ORM(), &core.AgentMessage{ID: uuid.NewString(), ChatID: r.chat, FromThreadID: r.chat, ToThreadID: r.chat, Kind: core.AgentMessageKindHumanMessage, Body: text, Status: core.AgentMessageStatusQueued, CreatedAt: time.Now().UTC()}))
	_, err := r.thr.InterruptThread(ctx, threads.InterruptThreadOpts{UserID: r.user, ChatID: r.chat, ThreadID: r.chat})
	require.NoError(r.t, err)
}

func (r *msgRig) signal(name string) {
	require.NoError(r.t, r.client.SignalWorkflow(context.Background(), r.chat, "", name, nil))
}

type msgRow struct{ id, role, style, key, text string }

func (r *msgRig) rows() []msgRow {
	rows, err := r.repo.ORM().Query(context.Background(), `SELECT m.id, m.role::text, coalesce(m.display_style::text,''), coalesce(m.activity_id,''), coalesce(string_agg(b.content, ' ' ORDER BY b.position),'') FROM messages m LEFT JOIN message_content_blocks b ON b.message_id = m.id WHERE m.chat_id = $1 GROUP BY m.id ORDER BY m.seq`, r.chat)
	require.NoError(r.t, err)
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var x msgRow
		require.NoError(r.t, rows.Scan(&x.id, &x.role, &x.style, &x.key, &x.text))
		out = append(out, x)
	}
	return out
}

func (r *msgRig) waitText(text string) {
	require.Eventually(r.t, func() bool {
		for _, x := range r.rows() {
			if x.text == text {
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "never stored %q: %v", text, r.rows())
}

// transcript is the chat's messages in order, as "role text".
func (r *msgRig) transcript() []string {
	names := map[string]string{"1": "user", "2": "assistant", "3": "system", "4": "tool"}
	var out []string
	for _, x := range r.rows() {
		text := x.text
		switch {
		case strings.HasPrefix(text, "Your previous turn was cut off"):
			text = "(continue)"
		case strings.HasPrefix(text, "Your previous response hit the output token limit"):
			text = "(nudge)"
		case x.role == "4":
			text = "(result)"
		}
		out = append(out, strings.TrimSpace(names[x.role]+" "+text))
	}
	return out
}

// has checks that the transcript holds want in this order, with any other
// messages (an interrupt's delivery adds some) between them.
func (r *msgRig) has(want ...string) {
	r.t.Helper()
	got := r.transcript()
	at := 0
	for _, line := range got {
		if at < len(want) && line == want[at] {
			at++
		}
	}
	require.Equal(r.t, len(want), at, "want in order %q, got %q", want, got)
}

// A chat's second run reaches the same place in the workflow as its first. What
// the second one saves on the way must not touch the first one's messages.
func TestCallLLMMessagesOfTwoRunsStayApart(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")

	t.Run("interrupt", func(t *testing.T) {
		first, second := make(chan struct{}), make(chan struct{})
		r := newMsgRig(t, msgTurn{text: "partial 1", hang: true}, msgTurn{text: "answer 1", release: first},
			msgTurn{text: "partial 2", hang: true}, msgTurn{text: "answer 2", release: second})
		for i, release := range []chan struct{}{first, second} {
			run := r.start()
			r.turnStarted(2*i + 1)
			r.interrupt(fmt.Sprintf("do this %d", i+1))
			r.waitText(fmt.Sprintf("partial %d", i+1))
			close(release)
			r.complete(run)
			if i == 0 {
				r.say("second request")
			}
		}
		r.has("assistant partial 1", "assistant answer 1", "user second request", "assistant partial 2", "assistant answer 2")
	})

	t.Run("two interrupts in one run", func(t *testing.T) {
		release := make(chan struct{})
		r := newMsgRig(t, msgTurn{text: "partial 1", hang: true}, msgTurn{text: "partial 2", hang: true}, msgTurn{text: "answer", release: release})
		run := r.start()
		for i := 1; i <= 2; i++ {
			r.turnStarted(i)
			r.interrupt(fmt.Sprintf("do this %d", i))
			r.waitText(fmt.Sprintf("partial %d", i))
		}
		close(release)
		r.complete(run)
		r.has("assistant partial 1", "assistant partial 2", "assistant answer")
	})

	t.Run("pause", func(t *testing.T) {
		r := newMsgRig(t, msgTurn{text: "partial 1", hang: true}, msgTurn{text: "answer 1"}, msgTurn{text: "partial 2", hang: true}, msgTurn{text: "answer 2"})
		for i := 0; i < 2; i++ {
			run := r.start()
			r.turnStarted(2*i + 1)
			r.signal(wf.SignalPause)
			r.waitText(fmt.Sprintf("partial %d", i+1))
			r.signal(wf.SignalResume)
			r.complete(run)
			if i == 0 {
				r.say("second request")
			}
		}
		require.Equal(t, []string{"user search the repo", "assistant partial 1", "user (continue)", "assistant answer 1",
			"user second request", "assistant partial 2", "user (continue)", "assistant answer 2"}, r.transcript())
	})

	t.Run("nudge", func(t *testing.T) {
		r := newMsgRig(t, msgTurn{text: "half 1", truncated: true}, msgTurn{text: "rest 1"}, msgTurn{text: "half 2", truncated: true}, msgTurn{text: "rest 2"})
		r.complete(r.start())
		r.say("second request")
		r.complete(r.start())
		require.Equal(t, []string{"user search the repo", "assistant half 1", "user (nudge)", "assistant rest 1",
			"user second request", "assistant half 2", "user (nudge)", "assistant rest 2"}, r.transcript())
	})
}

// A pause during a nudged turn goes on with the partial. A second nudge would
// count towards the cap on them.
func TestCallLLMPauseDuringANudgedTurn(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	r := newMsgRig(t, msgTurn{text: "half", truncated: true}, msgTurn{text: "partial", hang: true}, msgTurn{text: "rest"})
	run := r.start()
	r.turnStarted(2)
	r.signal(wf.SignalPause)
	r.waitText("partial")
	r.signal(wf.SignalResume)
	r.complete(run)
	require.Equal(t, []string{"user search the repo", "assistant half", "user (nudge)", "assistant partial", "user (continue)", "assistant rest"}, r.transcript())
}

// Attempt 1 was cut off, saved its partial, and its report was lost. Attempt 2
// takes the turn again: the model reads what attempt 1 read, and the complete
// reply is stored once, in the partial's place.
func TestCallLLMRetryReplacesItsOwnPartial(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for _, call := range []bool{false, true} {
		t.Run(fmt.Sprintf("tool call in the partial=%v", call), func(t *testing.T) {
			lost := &lostReport{cancelAt: make(chan struct{})}
			r := newMsgRigWith(t, []interceptor.WorkerInterceptor{lost},
				msgTurn{text: "half", call: call, hang: true, taken: lost.cancelAt}, msgTurn{text: "the whole reply"})
			r.complete(r.start())
			require.Equal(t, []string{"user search the repo", "assistant the whole reply"}, r.transcript())
			require.Len(t, r.model.readHistory(), 2)
			require.Equal(t, r.model.readHistory()[0], r.model.readHistory()[1])
		})
	}
}

// A pause that lands while a finished reply is being saved does not lose it, and
// the resumed run goes on after it.
func TestCallLLMReplyFinishedAsThePauseLands(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	r := newMsgRig(t, msgTurn{text: "the whole reply"}, msgTurn{text: "the rest"})
	paused := make(chan struct{})
	r.saving = func(ctx context.Context, _ int32, write func(context.Context) (*reliantv1.SaveMessageOutput, error)) (*reliantv1.SaveMessageOutput, error) {
		if r.model.started() == 1 {
			r.signal(wf.SignalPause)
			r.untilStopped()
			close(paused)
		}
		return write(ctx)
	}
	run := r.start()
	testkit.Receive(t, "the pause to reach the save", paused)
	r.waitText("the whole reply")
	r.signal(wf.SignalResume)
	r.complete(run)
	require.Equal(t, []string{"user search the repo", "assistant the whole reply", "user (continue)", "assistant the rest"}, r.transcript())
	require.Zero(t, r.errorEvents(), "a pause is not an error")
}

// errorEvents counts the errors the chat shows.
func (r *msgRig) errorEvents() (n int) {
	require.NoError(r.t, r.repo.ORM().QueryRow(context.Background(), `SELECT count(*) FROM chat_updates WHERE chat_id = $1 AND update_type = $2`, r.chat, int32(db.UpdateTypeError)).Scan(&n))
	return n
}

// A worker that stops while a finished reply is being saved finishes the save.
// If it cannot, the step does not count as done: another worker takes the turn
// again, and what of the first save still arrives late changes nothing.
func TestCallLLMReplyFinishedAsTheWorkerStops(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server and stops a worker")
	for _, tc := range []struct {
		name   string
		stuck  bool
		answer string
	}{
		{"the save finishes", false, "attempt 1"},
		{"the save does not finish", true, "attempt 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMsgRigFrom(t, answeredTurn, nil, msgTurn{text: "attempt 1"}, msgTurn{text: "attempt 2"})
			second := r.newWorker()
			saved, late := make(chan struct{}), make(chan error, 1)
			r.saving = func(ctx context.Context, attempt int32, write func(context.Context) (*reliantv1.SaveMessageOutput, error)) (*reliantv1.SaveMessageOutput, error) {
				if attempt > 1 {
					defer close(saved)
					return write(ctx)
				}
				go r.worker.Stop()
				r.untilStopped()
				if !tc.stuck {
					return write(ctx)
				}
				<-ctx.Done()
				go func() {
					<-saved
					_, err := write(context.WithoutCancel(ctx))
					late <- err
				}()
				return nil, ctx.Err()
			}
			run := r.start()
			testkit.Eventually(t, "the first worker has the reply", func() bool { return r.model.started() == 1 })
			require.NoError(t, second.Start())
			t.Cleanup(second.Stop)
			assert.Equal(t, tc.answer, r.answer(run), "what the run goes on with")
			if tc.stuck {
				require.NoError(t, testkit.Receive(t, "the late save", late))
			}
			assert.Equal(t, []string{"user search the repo", "assistant " + tc.answer}, r.transcript(), "is what is stored, once")
			assert.Zero(t, r.errorEvents())
		})
	}
}

// answeredTurn is an agent's turn whose reply the run hands on: to its tools,
// and to whatever reads the run's output.
const answeredTurn = `
name: agent
entry: [agent_loop]
outputs:
  answer: "{{nodes.agent_loop.answer}}"
nodes:
  - id: agent_loop
    type: loop
    while: outputs.tool_calls != null && size(outputs.tool_calls) > 0
    inline:
      outputs:
        tool_calls: "{{nodes.call_llm.tool_calls}}"
        answer: "{{nodes.call_llm.response_text}}"
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
          save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}", tool_calls: "{{output.tool_calls}}"}
          args: {model: mock-model, tools_config: {preloaded_tools: ["view"], loadable_tools: ["*"], permission: mutating}}
        - id: execute_tools
          type: execute_tools
          save_message: {role: tool, content: "", tool_results: "{{output.tool_results}}"}
          args: {tool_calls: "{{nodes.call_llm.tool_calls}}"}
      edges:
        - from: call_llm
          cases:
            - to: execute_tools
              condition: nodes.call_llm.tool_calls != null && size(nodes.call_llm.tool_calls) > 0
`

// answer waits for run to end and is its answer output.
func (r *msgRig) answer(run client.WorkflowRun) string {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var result v2.WorkflowResult
	require.NoError(r.t, run.Get(ctx, &result))
	text, _ := result.Outputs["answer"].(string)
	return text
}

// Attempt 1 finished and saved its reply, and its report was lost. Attempt 2
// takes the turn again from what attempt 1 read, not from attempt 1's reply,
// and what it answers is both what is stored and what the run goes on with.
func TestCallLLMRetryAfterAFinishedReply(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")

	t.Run("text", func(t *testing.T) {
		r := newMsgRigFrom(t, answeredTurn, []interceptor.WorkerInterceptor{&lostReport{}}, msgTurn{text: "attempt 1"}, msgTurn{text: "attempt 2"})
		answer := r.answer(r.start())
		assert.Equal(t, []string{"user search the repo", "assistant attempt 2"}, r.transcript())
		assert.Equal(t, "attempt 2", answer)
		require.Len(t, r.model.readHistory(), 2)
		assert.Equal(t, r.model.readHistory()[0], r.model.readHistory()[1])
	})

	t.Run("tool call", func(t *testing.T) {
		r := newMsgRigFrom(t, answeredTurn, []interceptor.WorkerInterceptor{&lostReport{}},
			msgTurn{text: "attempt 1", call: true, callID: "first"}, msgTurn{text: "attempt 2", call: true, callID: "second"}, msgTurn{text: "done"})
		answer := r.answer(r.start())
		assert.Equal(t, []string{"user search the repo", "assistant attempt 2", "tool (result)", "assistant done"}, r.transcript())
		assert.Equal(t, "done", answer)
		require.Len(t, r.model.readHistory(), 3)
		assert.Equal(t, r.model.readHistory()[0], r.model.readHistory()[1])
		assert.Equal(t, `user:"search the repo" | assistant:"attempt 2" calls second | tool:"" answers second`, r.model.readHistory()[2])
	})

	// Attempt 1's reply has to stay: someone forked the chat at it while it was
	// the last message. Branching also gives an unanswered call a result, which
	// attempt 2 then reads. Its own reply follows, and the run goes on with it.
	// A call still unanswered at the end of the run gets its result there.
	for name, c := range map[string]struct {
		fork   bool
		result bool
		reads  string
		want   []string
	}{
		"forked at the reply": {fork: true, reads: `user:"search the repo"`, want: []string{"assistant attempt 1", "assistant attempt 2"}},
		"branched, which answered its call": {result: true, want: []string{"assistant attempt 1", "tool (result)", "assistant attempt 2"},
			reads: `user:"search the repo" | assistant:"attempt 1" calls first | tool:"" answers first`},
	} {
		t.Run(name, func(t *testing.T) {
			lost := &lostReport{}
			r := newMsgRigFrom(t, answeredTurn, []interceptor.WorkerInterceptor{lost},
				msgTurn{text: "attempt 1", call: true, callID: "first"}, msgTurn{text: "attempt 2", call: true, callID: "second"}, msgTurn{text: "done"})
			lost.between = func() {
				if c.fork {
					rows := r.rows()
					_, err := rowreads.Of(r.repo).CreateThread(context.Background(), &db.Thread{ID: "fork-" + r.chat, ChatID: r.chat,
						ParentThreadID: &r.chat, ForkAtMessageID: &rows[len(rows)-1].id})
					assert.NoError(t, err)
				}
				if c.result {
					_, err := r.thr.SaveMessage(context.Background(), threads.SaveMessageOpts{ChatID: r.chat, Thread: r.chat,
						Role:        int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
						ToolResults: []threads.ToolResult{{ToolCallID: "first", Name: "load_tool", Content: handlers.InterruptedToolResultContent, IsError: true}}})
					assert.NoError(t, err)
				}
			}
			assert.Equal(t, "done", r.answer(r.start()))
			want := append(append([]string{"user search the repo"}, c.want...), "tool (result)", "assistant done")
			if !c.result {
				want = append(want, "tool (result)")
			}
			assert.Equal(t, want, r.transcript())
			require.Len(t, r.model.readHistory(), 3)
			assert.Equal(t, c.reads, r.model.readHistory()[1])
			const both = `user:"search the repo" | assistant:"attempt 1" calls first | tool:"" answers first | assistant:"attempt 2" calls second | tool:"" answers second`
			assert.Equal(t, both, r.model.readHistory()[2])
			history, err := handlers.LoadMessagesForLLM(context.Background(), rowreads.WithRepo(r.repo), store.NewToolCallResultExtStore(r.repo.ORM()), r.chat, r.chat, nil)
			require.NoError(t, err)
			assert.Equal(t, both+` | assistant:"done"`, readLine(history), "what the chat's next run reads")
		})
	}

	// A sub-agent's reply is keyed on its own workflow id, not on that of the
	// Temporal run it lives in.
	t.Run("sub-agent", func(t *testing.T) {
		r := newMsgRigFrom(t, oneSubagent, []interceptor.WorkerInterceptor{&lostReport{}}, msgTurn{text: "attempt 1"}, msgTurn{text: "attempt 2"})
		assert.Equal(t, "attempt 2", r.answer(r.start()))
		assert.Equal(t, []string{"user search the repo", "user the task", "assistant attempt 2"}, r.transcript())
	})
}

const oneSubagent = `
name: agent
entry: [sub]
outputs:
  answer: "{{nodes.sub.answer}}"
nodes:
  - id: sub
    type: workflow
    thread: {mode: new, inject: {role: user, content: "the task"}}
    inline:
      entry: [call_llm]
      outputs: {answer: "{{nodes.call_llm.response_text}}"}
      nodes:
        - id: call_llm
          type: call_llm
          save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
          args: {model: mock-model}
`

// If the partial's tool call has a result by the time attempt 2 saves, the
// partial stays and the complete reply follows that result. What the model
// reads next holds the call once, with its one real result.
func TestCallLLMRetryKeepsAnAnsweredPartial(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	lost := &lostReport{cancelAt: make(chan struct{})}
	r := newMsgRigWith(t, []interceptor.WorkerInterceptor{lost}, msgTurn{text: "half", call: true, hang: true, taken: lost.cancelAt}, msgTurn{text: "the whole reply"})
	lost.between = func() {
		_, err := r.thr.SaveMessage(context.Background(), threads.SaveMessageOpts{ChatID: r.chat, Thread: r.chat,
			Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL), ToolResults: []threads.ToolResult{{ToolCallID: "call-1", Name: "load_tool", Content: "the real result"}}})
		assert.NoError(t, err)
	}
	r.complete(r.start())
	require.Equal(t, []string{"user search the repo", "assistant half", "tool (result)", "assistant the whole reply"}, r.transcript())

	history, err := handlers.LoadMessagesForLLM(context.Background(), rowreads.WithRepo(r.repo), store.NewToolCallResultExtStore(r.repo.ORM()), r.chat, r.chat, nil)
	require.NoError(t, err)
	require.Len(t, history, 4)
	require.Len(t, history[1].ToolCalls(), 1)
	require.Len(t, history[2].ToolResults(), 1)
	require.Equal(t, "the real result", history[2].ToolResults()[0].Content)
	require.Empty(t, history[3].ToolCalls())
}

// A run killed while a pause held it is reset and replayed. The replay knows
// the partial the pause cut off, though the run id is new, and goes on after it.
func TestCallLLMContinuesItsPartialAfterAReset(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	ctx := context.Background()
	r := newMsgRig(t, msgTurn{text: "partial", hang: true}, msgTurn{text: "rest"})
	run := r.start()
	r.turnStarted(1)
	r.signal(wf.SignalPause)
	r.waitText("partial")
	require.NoError(t, r.client.TerminateWorkflow(ctx, r.chat, run.GetRunID(), "killed by the test"))
	reset, err := wf.ResetInterruptedWorkflow(ctx, r.client, "default", r.chat, run.GetRunID(), enumspb.WORKFLOW_EXECUTION_STATUS_TERMINATED)
	require.NoError(t, err)
	require.NoError(t, r.client.SignalWorkflow(ctx, r.chat, reset.NewRunID, wf.SignalResume, nil))
	r.complete(r.client.GetWorkflow(ctx, r.chat, reset.NewRunID))
	require.Equal(t, []string{"user search the repo", "assistant partial", "user (continue)", "assistant rest"}, r.transcript())
}

// A partial saved by a worker of the previous release, under the position key,
// stays beside the ones saved now.
func TestCallLLMKeepsAPartialUnderTheOldKey(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	r := newMsgRig(t, msgTurn{text: "partial", hang: true}, msgTurn{text: "rest"})
	oldKey := fmt.Sprintf("call_llm|%d:%s|8:call_llm|10:agent_loop|6:iter:0", len(r.chat), r.chat)
	_, err := r.thr.SaveMessage(context.Background(), threads.SaveMessageOpts{ChatID: r.chat, Thread: r.chat, WorkflowID: &r.chat,
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "old partial", ActivityID: &oldKey})
	require.NoError(t, err)
	r.say("second request")
	run := r.start()
	r.turnStarted(1)
	r.signal(wf.SignalPause)
	r.waitText("partial")
	r.signal(wf.SignalResume)
	r.complete(run)
	require.Equal(t, []string{"user search the repo", "assistant old partial", "user second request",
		"assistant partial", "user (continue)", "assistant rest"}, r.transcript())
}

// Two runs of a chat reach the same activity id, and each announces its own
// switch of provider.
func TestProviderNoticesOfTwoRunsStayApart(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	r := newMsgRig(t)
	for range 2 {
		run, err := r.client.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{ID: "notice-" + r.chat, TaskQueue: "message-keys"}, "ProviderNotice", r.chat)
		require.NoError(t, err)
		r.complete(run)
	}
	require.Len(t, r.transcript(), 3, "the user's message and two notices")
}

const twoSubagents = `
name: agent
entry: [left, right]
nodes:
  - id: left
    type: workflow
    thread: {mode: new, inject: {role: user, content: "the task"}}
    inline: &body
      entry: [call_llm]
      nodes:
        - id: call_llm
          type: call_llm
          save_message: {role: "{{output.message.role}}", content: "{{output.message.text}}"}
          args: {model: mock-model}
  - id: right
    type: workflow
    thread: {mode: new, inject: {role: user, content: "the task"}}
    inline: *body
`

// Sub-agents run inside their parent's Temporal execution, where activity ids
// are unique, so two of them never reach one key though a chat's keys share one
// unique index.
func TestCallLLMMessagesOfSubagentsStayApart(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	r := newMsgRigFrom(t, twoSubagents, nil, msgTurn{text: "partial", hang: true}, msgTurn{text: "partial", hang: true}, msgTurn{text: "rest"}, msgTurn{text: "rest"})
	run := r.start()
	r.turnStarted(2)
	r.signal(wf.SignalPause)
	require.Eventually(t, func() bool {
		n := 0
		for _, line := range r.transcript() {
			if line == "assistant partial" {
				n++
			}
		}
		return n == 2
	}, 30*time.Second, 50*time.Millisecond)
	r.signal(wf.SignalResume)
	r.complete(run)

	byThread := map[string][]string{}
	rows, err := r.repo.ORM().Query(context.Background(), `SELECT m.thread_id, b.content FROM messages m JOIN message_content_blocks b ON b.message_id = m.id WHERE m.chat_id = $1 AND m.thread_id <> $1 ORDER BY m.seq`, r.chat)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var thread, text string
		require.NoError(t, rows.Scan(&thread, &text))
		byThread[thread] = append(byThread[thread], text)
	}
	require.Len(t, byThread, 2)
	for thread, texts := range byThread {
		require.Len(t, texts, 4, "%s: %q", thread, texts)
		require.Equal(t, []string{"the task", "partial"}, texts[:2])
		require.Equal(t, "rest", texts[3])
	}
}
