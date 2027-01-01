// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/reliant-labs/reliant/internal/store"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A parallel loop goes on with the iteration a pause cut off, whatever its
// on_failure: a finished one is not run again, and the cut-off one is no
// failure. Its PUT is safe to repeat, so Resume makes it.
func TestAPausedParallelLoopFinishesOnlyWhatWasCutOff(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for _, onFailure := range []string{"fail_fast", "fail_all", "continue"} {
		t.Run(onFailure, func(t *testing.T) {
			srv := newHoldingServer(t, "/held")
			guard := netguard.New()
			guard.AllowLoopback = true
			r := newMsgRigWithAction(t, `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['done', 'held'] }}"
    on_failure: `+onFailure+`
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args:
            uses: http/request@1
            with: {url: "`+srv.URL+`/{{ iter.item }}", method: "{{ iter.item == 'held' ? 'PUT' : 'POST' }}"}
  - id: report
    type: save_message
    args: {role: assistant, content: "{{ string(nodes.fan._completed) }} completed, {{ string(nodes.fan._failed) }} failed"}
edges:
  - {from: fan, default: report}
`, func(repo *db.TestDB) *handlers.ActionActivity {
				return handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(guard), nil).WithLedger(ledgerOver(repo))
			}, nil)
			run := r.start()
			testkit.Eventually(t, "one iteration done and one held", func() bool {
				return srv.count("/done") == 1 && srv.count("/held") == 1 && r.runningActions() == 1
			}, testkit.Within(40*time.Second))

			r.pauseStep()
			r.signal(wf.SignalResume)
			r.complete(run)

			require.Equal(t, 1, srv.count("/done"), "the finished iteration ran again")
			require.Equal(t, 2, srv.count("/held"))
			r.has("assistant 2 completed, 0 failed")
		})
	}
}

// A pause while a router chooses does not run the finished step before it
// again. At the top level nothing encloses the router: the control.
func TestAPauseWhileARouterChoosesDoesNotRunTheStepBeforeItAgain(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	body := func(url string) string {
		return `entry: [send]
nodes:
  - id: send
    type: action
    args:
      uses: http/request@1
      with: {url: "` + url + `/send", method: POST}
  - id: classify
    type: router
    model: mock-model
    nodes:
      - {id: after, description: go on}
    fallback: after
  - id: after
    type: action
    args:
      uses: http/request@1
      with: {url: "` + url + `/after", method: POST}
edges:
  - {from: send, default: classify}
  - {from: classify, default: after}
`
	}
	indent := func(s string) string {
		return "      " + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n      ") + "\n"
	}
	sub := func(url string) string {
		return "entry: [sub]\nnodes:\n  - id: sub\n    type: workflow\n    thread: {mode: inherit}\n    inline:\n" + indent(body(url))
	}
	inSub := func(url string) string { return "\nname: agent\n" + sub(url) }
	for name, tc := range map[string]struct {
		source func(url string) string
		pauses int
	}{
		"top level":                  {func(url string) string { return "\nname: agent\n" + body(url) }, 1},
		"sub-workflow":               {inSub, 1},
		"sub-workflow, paused twice": {inSub, 2},
		"sub-workflow in a loop": {func(url string) string {
			return "\nname: agent\nentry: [again]\nnodes:\n  - id: again\n    type: loop\n    while: iter.iteration < 1\n    inline:\n" + indent(sub(url))
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newHoldingServer(t, "/none")
			guard := netguard.New()
			guard.AllowLoopback = true
			r := newMsgRigWithAction(t, tc.source(srv.URL), func(repo *db.TestDB) *handlers.ActionActivity {
				return handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(guard), nil).
					WithLedger(ledgerOver(repo))
			}, nil, append(slices.Repeat([]msgTurn{{text: "choosing", hang: true}}, tc.pauses), msgTurn{text: `{"selected_node":"after","reasoning":"go on"}`})...)
			run := r.startUnattended()
			for pause := 1; pause <= tc.pauses; pause++ {
				testkit.Eventually(t, "the router's model call", func() bool { return r.model.started() == pause }, testkit.Within(40*time.Second))
				r.pauseModelCall()
				r.signal(wf.SignalResume)
			}
			r.complete(run)

			require.Equal(t, 1, srv.count("/after"), "the run did not get past the router")
			require.Equal(t, 1, srv.count("/send"), "the step before the router was sent again")
		})
	}
}

// pauseModelCall pauses the run and waits until its model call is cancelled.
func (r *msgRig) pauseModelCall() {
	r.t.Helper()
	r.signal(wf.SignalPause)
	testkit.Eventually(r.t, "the model call's cancel", func() bool {
		d, err := r.client.DescribeWorkflowExecution(context.Background(), r.chat, "")
		require.NoError(r.t, err)
		for _, a := range d.GetPendingActivities() {
			if a.GetActivityType().GetName() == "CallLLM" && a.GetState() != enumspb.PENDING_ACTIVITY_STATE_CANCEL_REQUESTED {
				return false
			}
		}
		return true
	}, testkit.Within(40*time.Second))
}

// An iteration's write paused with its request out, and paused again before the
// dispatch that follows has looked, is sent once. Nobody is asked: the step ends
// with outcome_unknown, which the iteration can branch on and which is no
// failure under any policy.
func TestAWriteInAParallelLoopPausedTwiceIsSentOnce(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for _, onFailure := range []string{"fail_fast", "fail_all", "continue"} {
		t.Run(onFailure, func(t *testing.T) {
			srv := newSlowReceiver(t)
			hold := newHoldAction(2, false)
			r := actionRig(t, `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    items: "{{ ['orders'] }}"
    on_failure: `+onFailure+`
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args:
            uses: http/request@1
            with: {url: "`+srv.URL+`/{{ iter.item }}", method: POST}
        - id: unknown
          type: save_message
          args: {role: assistant, content: "check {{ iter.item }}: {{ nodes.send.content }}"}
      edges:
        - from: send
          cases:
            - {condition: "nodes.send.error_code == 'outcome_unknown'", to: [unknown]}
  - id: report
    type: save_message
    args: {role: assistant, content: "{{ string(nodes.fan._completed) }} completed, {{ string(nodes.fan._failed) }} failed"}
edges:
  - {from: fan, default: report}
`, hold)
			run := r.start()
			sent(t, srv, 1)
			r.pauseStep()
			r.signal(wf.SignalResume)
			testkit.Receive(t, "the second dispatch", hold.held, testkit.Within(40*time.Second))
			r.pauseStep()
			close(hold.release)
			r.signal(wf.SignalResume)
			r.complete(run)

			require.EqualValues(t, 1, srv.got.Load())
			r.has("assistant 1 completed, 0 failed")
			require.Contains(t, strings.Join(r.transcript(), "\n"), "check orders: "+types.WriteCutOffMessage)
			// What the run's page shows of the step.
			rows, err := store.NewStepExecutionExtStore(r.repo.ORM()).ListRunNodeExecutions(context.Background(), r.chat, 100)
			require.NoError(t, err)
			shown := rundiagnostics.Nodes(rows)
			at := slices.IndexFunc(shown, func(n *reliantv1.RunNodeExecution) bool {
				return n.GetNodeId() == "send" && strings.Contains(n.GetError(), types.WriteCutOffMessage)
			})
			require.NotEqual(t, -1, at, "%v", shown)
			require.Equal(t, "failed", shown[at].GetStatus())
		})
	}
}

// failedLoop fails the second iteration's write once the first one's request is
// out, and then holds the first dispatch of the step after the loop.
type failedLoop struct {
	interceptor.WorkerInterceptorBase
	out           func() bool
	held, release chan struct{}
	mu            sync.Mutex
	seen          map[string]int
}

type failedLoopActivity struct {
	interceptor.ActivityInboundInterceptorBase
	root *failedLoop
}

func (f *failedLoop) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	a := &failedLoopActivity{root: f}
	a.Next = next
	return a
}

func (a *failedLoopActivity) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).ActivityType.Name != "Action" {
		return a.Next.ExecuteActivity(ctx, in)
	}
	rtx := in.Args[0].(types.ActivityInput).Runtime
	a.root.mu.Lock()
	a.root.seen[rtx.StepID]++
	n := a.root.seen[rtx.StepID]
	a.root.mu.Unlock()
	switch {
	case rtx.StepID == "send" && rtx.LoopIteration == 1:
		for !a.root.out() {
			time.Sleep(20 * time.Millisecond)
		}
		return nil, temporal.NewNonRetryableApplicationError("refused", "Refused", nil)
	case rtx.StepID == "after" && n == 1:
		close(a.root.held)
		<-a.root.release
		return nil, errors.New("held until after its cancel")
	}
	return a.Next.ExecuteActivity(ctx, in)
}

func (f *failedLoop) dispatches() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.seen)
}

// The write of an iteration whose fail_fast loop has failed meanwhile is not
// sent again after a pause, and the ledger says that its outcome is unknown.
func TestAWriteLeftOverFromAFailedLoopIsSentOnce(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	srv := newHoldingServer(t, "/left")
	f := &failedLoop{out: func() bool { return srv.count("/left") > 0 }, held: make(chan struct{}), release: make(chan struct{}), seen: map[string]int{}}
	r := actionRig(t, `
name: agent
entry: [fan]
nodes:
  - id: fan
    type: loop
    parallel: true
    tolerate_failure: true
    items: "{{ ['left', 'refused'] }}"
    on_failure: fail_fast
    inline:
      entry: [send]
      nodes:
        - id: send
          type: action
          args:
            uses: http/request@1
            with: {url: "`+srv.URL+`/{{ iter.item }}", method: POST}
  - id: after
    type: action
    args:
      uses: http/request@1
      with: {url: "`+srv.URL+`/after", method: PUT}
edges:
  - {from: fan, default: after}
`, f)
	run := r.start()
	testkit.Receive(t, "the step after the loop", f.held, testkit.Within(40*time.Second))
	r.pauseStep()
	close(f.release)
	r.signal(wf.SignalResume)
	r.complete(run)

	require.Equal(t, map[string]int{"send": 2, "after": 2}, f.dispatches(), "the iteration left over was started again")
	require.Equal(t, 1, srv.count("/left"))
	require.Equal(t, 1, srv.count("/after"))
	testkit.Eventually(t, "the write recorded as unknown", func() bool {
		var unknown, others int
		require.NoError(t, r.repo.ORM().QueryRow(context.Background(),
			`SELECT count(*) FILTER (WHERE ambiguous), count(*) FILTER (WHERE NOT ambiguous AND status <> 'failed')
			 FROM integration_writes WHERE node_id = 'send'`).Scan(&unknown, &others))
		return unknown == 1 && others == 0
	}, testkit.Within(40*time.Second))
}
