// Copyright (c) 2026 Reliant Labs
package activities

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard"
	wf "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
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
	for name, source := range map[string]func(url string) string{
		"top level":    func(url string) string { return "\nname: agent\n" + body(url) },
		"sub-workflow": func(url string) string { return "\nname: agent\n" + sub(url) },
		"sub-workflow in a loop": func(url string) string {
			return "\nname: agent\nentry: [again]\nnodes:\n  - id: again\n    type: loop\n    while: iter.iteration < 1\n    inline:\n" + indent(sub(url))
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := newHoldingServer(t, "/none")
			guard := netguard.New()
			guard.AllowLoopback = true
			r := newMsgRigWithAction(t, source(srv.URL), func(repo *db.TestDB) *handlers.ActionActivity {
				return handlers.NewActionActivityWith(catalog.MustBuiltin(), httpaction.NewRunner(guard), nil).
					WithLedger(ledgerOver(repo))
			}, nil, msgTurn{text: "choosing", hang: true}, msgTurn{text: `{"selected_node":"after","reasoning":"go on"}`})
			run := r.startUnattended()
			testkit.Eventually(t, "the router's model call", func() bool { return r.model.started() == 1 }, testkit.Within(40*time.Second))
			require.Equal(t, 1, srv.count("/send"))

			r.signal(wf.SignalPause)
			testkit.Eventually(t, "the model call's cancel", func() bool {
				d, err := r.client.DescribeWorkflowExecution(context.Background(), r.chat, "")
				require.NoError(t, err)
				for _, a := range d.GetPendingActivities() {
					if a.GetActivityType().GetName() == "CallLLM" && a.GetState() != enumspb.PENDING_ACTIVITY_STATE_CANCEL_REQUESTED {
						return false
					}
				}
				return true
			}, testkit.Within(40*time.Second))
			r.signal(wf.SignalResume)
			r.complete(run)

			require.Equal(t, 1, srv.count("/after"), "the run did not get past the router")
			require.Equal(t, 1, srv.count("/send"), "the step before the router was sent again")
		})
	}
}
