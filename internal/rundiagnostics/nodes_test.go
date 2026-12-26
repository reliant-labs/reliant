package rundiagnostics

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/ptr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/stretchr/testify/require"
)

func TestNodesVerdictsTimingAndCommandTails(t *testing.T) {
	end := time.Date(2026, 10, 26, 12, 0, 1, 0, time.UTC)
	raw, _ := json.Marshal(map[string]any{"stdout": strings.Repeat("earlier\n", 80) + "last line\n", "stderr": "token=topsecret\nerror"})
	nodes := Nodes([]*core.StepExecution{
		{ID: "failed", WorkflowID: "wf", StepID: "build", ActivityName: "ExecuteRunStep", CreatedAt: end,
			ExitCode: ptr.Of(int64(2)), Success: ptr.Of(false), DurationMs: ptr.Of(int64(1000)), OutputJSON: ptr.Of(string(raw))},
		{ID: "skip", StepID: "review", ActivityName: "SkippedStep"},
		{ID: "ok", StepID: "compute", Success: ptr.Of(true)},
		{ID: "error", StepID: "fetch", ErrorMessage: ptr.Of("Bearer abcdefghijklmnop")},
	})
	require.Len(t, nodes, 4)
	require.Equal(t, "failed", nodes[0].Status)
	require.Equal(t, int32(2), *nodes[0].ExitCode)
	require.Equal(t, "2026-10-26T12:00:00Z", nodes[0].StartedAt)
	require.Contains(t, nodes[0].StdoutTail, "last line")
	require.Len(t, strings.Split(nodes[0].StdoutTail, "\n"), 51) // 50 lines plus the omission marker
	require.Contains(t, nodes[0].StderrTail, "[REDACTED:")
	require.Contains(t, nodes[0].Error, "command exited with code 2")
	require.Equal(t, "skipped", nodes[1].Status)
	require.Equal(t, "completed", nodes[2].Status)
	require.Equal(t, "Bearer [REDACTED]", nodes[3].Error)
	require.Nil(t, nodes[2].ExitCode)
}

func TestBoundsRedactBeforeCutAndBudget(t *testing.T) {
	secret := "ghp_" + strings.Repeat("a", 10000)
	require.NotContains(t, bounded("before "+secret+" after", 80, 50), strings.Repeat("a", 10))
	rows := make([]*core.StepExecution, RecordLimit)
	for i := range rows {
		rows[i] = &core.StepExecution{ErrorMessage: ptr.Of(strings.Repeat("x", 4000))}
	}
	n := Nodes(rows)
	total := 0
	for _, node := range n {
		total += len(node.Error)
	}
	require.Less(t, total, TextBudget+RecordLimit*60)
	require.LessOrEqual(t, len(bounded(strings.Repeat("x", 65537), TailBytes, 50)), TailBytes+50)
	require.Contains(t, bounded(strings.Repeat("earlier\n", 15000)+"final error", TailBytes, 50), "omitted")
	require.Contains(t, Failure([]*core.StepExecution{{StepID: "test", ErrorMessage: ptr.Of("bad")}}), "Node test failed: bad")
}

// A save_message node is shown like any node; once it is marked as the node
// that declared the run's outcome: failure, its error carries the redacted
// text it wrote, and a completed save_message does not echo its text.
func TestSaveMessageNodeErrorCarriesItsRedactedText(t *testing.T) {
	failed := &core.StepExecution{ID: "stopped", StepID: "stopped", ActivityName: "SaveMessage",
		Success:      ptr.Of(false),
		ErrorMessage: ptr.Of("declared the run's outcome: failure"),
		OutputJSON:   ptr.Of(`{"message":"Review did not finish: Bearer abcdefghijklmnop"}`)}
	done := &core.StepExecution{ID: "done", StepID: "done", ActivityName: "SaveMessage",
		Success: ptr.Of(true), OutputJSON: ptr.Of(`{"message":"all good"}`)}
	nodes := Nodes([]*core.StepExecution{failed, done})
	require.Equal(t, "failed", nodes[0].Status)
	require.Contains(t, nodes[0].Error, "declared the run's outcome: failure: ")
	require.NotContains(t, nodes[0].Error, "abcdefghijklmnop")
	require.Contains(t, nodes[0].Error, "Review did not finish")
	require.Equal(t, "completed", nodes[1].Status)
	require.Empty(t, nodes[1].Error)
	require.Contains(t, Failure([]*core.StepExecution{failed, done}), "Node stopped failed: declared the run's outcome: failure: ")
}

// An action or invoke_tool attempt that reported is_error is listed failed,
// with what it reported as its error, redacted: its activity succeeded, so
// nothing else on the row says it failed.
func TestReportedErrorIsShownAndRedacted(t *testing.T) {
	row := func(id, activity, output string) *core.StepExecution {
		return &core.StepExecution{ID: id, StepID: id, ActivityName: activity, Success: ptr.Of(true), OutputJSON: ptr.Of(output)}
	}
	declared := row("declared", "Action", `{"is_error":true,"content":"channel_not_found"}`)
	declared.Success, declared.ErrorMessage = ptr.Of(false), ptr.Of("declared the run's outcome: failure")
	nodes := Nodes([]*core.StepExecution{
		row("post", "Action", `{"is_error":true,"content":"HTTP 503: Bearer abcdefghijklmnop"}`),
		row("call", "InvokeTool", `{"is_error":true,"content":null}`),
		declared,
		row("ok", "Action", `{"content":"an answer"}`),
	})
	require.Equal(t, "failed", nodes[0].Status)
	require.Equal(t, "HTTP 503: Bearer [REDACTED]", nodes[0].Error)
	require.Equal(t, "failed", nodes[1].Status)
	require.Equal(t, "the node reported is_error", nodes[1].Error)
	require.Equal(t, "declared the run's outcome: failure: channel_not_found", nodes[2].Error)
	for _, n := range nodes[3:] {
		require.Equal(t, "completed", n.Status, n.NodeId)
		require.Empty(t, n.Error, n.NodeId)
	}
}

// A reported is_error was handled by the graph, so a run that failed at another
// node is not blamed on it, whether it came before or after, and however much
// text such attempts carry.
func TestFailurePassesOverHandledReportedErrors(t *testing.T) {
	handled := func(id string) *core.StepExecution {
		return &core.StepExecution{ID: id, StepID: id, ActivityName: "Action", Success: ptr.Of(true),
			OutputJSON: ptr.Of(`{"is_error":true,"content":"` + strings.Repeat("x", 4000) + `"}`)}
	}
	failed := &core.StepExecution{ID: "b", StepID: "b", ActivityName: "Action", Success: ptr.Of(false), ErrorMessage: ptr.Of("boom")}
	rows := []*core.StepExecution{handled("later"), failed, handled("earlier")}
	require.Equal(t, "Node b failed: boom", Failure(rows))
	require.Len(t, rows, 3, "the caller's rows are left alone")

	var many []*core.StepExecution
	for range 40 {
		many = append(many, handled("later"))
	}
	require.Equal(t, "Node b failed: boom", Failure(append(many, failed)))

	require.Empty(t, Failure([]*core.StepExecution{handled("a")}))
	require.Nil(t, Cause([]*core.StepExecution{handled("a")}))
}

// A retry that recovered leaves its failed attempts recorded, so only a node
// instance's last attempt can be why a run failed. Rows are newest first.
func TestCausePassesOverSupersededAttempts(t *testing.T) {
	attempt := func(node, errText string) *core.StepExecution {
		row := &core.StepExecution{ID: node + errText, WorkflowID: "wf", StepID: node, NodePath: ptr.Of(node),
			ActivityName: "Action", RunID: ptr.Of("run-1"), Success: ptr.Of(errText == "")}
		if errText != "" {
			row.ErrorMessage = ptr.Of(errText)
		}
		return row
	}
	reported := func(node string) *core.StepExecution {
		row := attempt(node, "")
		row.OutputJSON = ptr.Of(`{"is_error":true,"content":"HTTP 503"}`)
		return row
	}
	iteration := func(i int64, row *core.StepExecution) *core.StepExecution {
		row.LoopNodeID, row.LoopIteration = ptr.Of("loop"), ptr.Of(i)
		return row
	}
	with := func(row *core.StepExecution, change func(*core.StepExecution)) *core.StepExecution {
		change(row)
		return row
	}
	const read = "integration read failed with HTTP 503; trying once more"

	for name, tc := range map[string]struct {
		rows []*core.StepExecution
		want string
	}{
		"a recovered read is not why a later timeout happened": {
			rows: []*core.StepExecution{attempt("read", ""), attempt("read", read)},
		},
		"a real failure after a recovered read is named": {
			rows: []*core.StepExecution{attempt("b", "boom"), attempt("read", ""), attempt("read", read)},
			want: "Node b failed: boom",
		},
		"a read that recovers after the failure does not take its place": {
			rows: []*core.StepExecution{attempt("read", ""), attempt("read", read), attempt("b", "boom")},
			want: "Node b failed: boom",
		},
		"nor is a recovered rate limit": {
			rows: []*core.StepExecution{attempt("post", ""), attempt("post", "rate limited"), attempt("post", "rate limited")},
		},
		"both attempts failed names the second": {
			rows: []*core.StepExecution{attempt("read", "second"), attempt("read", "first")},
			want: "Node read failed: second",
		},
		"a second attempt that answered the graph is_error was handled": {
			rows: []*core.StepExecution{reported("read"), attempt("read", read)},
		},
		"a sibling iteration does not excuse a failure": {
			rows: []*core.StepExecution{iteration(2, attempt("loop.read", "")), iteration(2, attempt("loop.read", read)),
				iteration(1, attempt("loop.read", "boom"))},
			want: "Node loop.read failed: boom",
		},
		"nor does another run of the chat": {
			rows: []*core.StepExecution{
				with(attempt("read", ""), func(r *core.StepExecution) { r.RunID = ptr.Of("run-2") }),
				attempt("read", "boom"),
			},
			want: "Node read failed: boom",
		},
		"nor another workflow of the run": {
			rows: []*core.StepExecution{
				with(attempt("read", ""), func(r *core.StepExecution) { r.WorkflowID = "sub-agent" }),
				attempt("read", "boom"),
			},
			want: "Node read failed: boom",
		},
		"nor a later skip": {
			rows: []*core.StepExecution{
				with(attempt("read", ""), func(r *core.StepExecution) { r.ActivityName = "SkippedStep" }),
				attempt("read", "boom"),
			},
			want: "Node read failed: boom",
		},
		"a step with no node path is told apart by its step id": {
			rows: []*core.StepExecution{
				with(attempt("a", ""), func(r *core.StepExecution) { r.NodePath = nil }),
				with(attempt("b", "boom"), func(r *core.StepExecution) { r.NodePath = nil }),
				with(attempt("a", read), func(r *core.StepExecution) { r.NodePath = nil }),
			},
			want: "Node b failed: boom",
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, tc.want, Failure(tc.rows))
		})
	}

	nodes := Nodes([]*core.StepExecution{attempt("read", ""), attempt("read", read)})
	require.Len(t, nodes, 2, "every attempt is still listed")
	require.Equal(t, "failed", nodes[1].Status)
}
