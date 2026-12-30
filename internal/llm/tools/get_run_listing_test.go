package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
)

// attemptRows is n attempts, newest first: step-0 is the newest. Those in
// failed failed with error text.
func attemptRows(n int, text string, failed ...int) []*db.StepExecution {
	rows := make([]*db.StepExecution, n)
	for i := range rows {
		rows[i] = &db.StepExecution{ID: fmt.Sprint(i), WorkflowID: "root", StepID: fmt.Sprintf("step-%d", i), ActivityName: "CallLLM", Success: ptr.Of(true)}
	}
	for _, i := range failed {
		rows[i].Success, rows[i].ErrorMessage = ptr.Of(false), ptr.Of(text)
	}
	return rows
}

func getRunListing(rows []*db.StepExecution, attempts, skip int, truncated bool) string {
	var b strings.Builder
	listRunNodes(rundiagnostics.Nodes(rows), attempts, skip, false).write(&b, truncated, false)
	return b.String()
}

// listed is the attempts a listing shows, in order.
func listed(text string) []string {
	var out []string
	for line := range strings.SplitSeq(text, "\n") {
		if name, ok := strings.CutPrefix(line, "- "); ok {
			out = append(out, name[:strings.Index(name, " (")])
		}
	}
	return out
}

func completedSteps(from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("step-%d [completed]", i))
	}
	return out
}

// An agent that asks whether a run still goes on reads the newest attempts and
// every failure, not hundreds of lines; the rest is counted and can be paged.
func TestGetRunListsTheNewestAndTheFailedAttempts(t *testing.T) {
	text := getRunListing(attemptRows(200, "boom", 4, 50, 120), 0, 0, true)
	want := completedSteps(0, 10)
	want[4] = "step-4 [failed]"
	require.Equal(t, append(want, "step-50 [failed]", "step-120 [failed]"), listed(text))
	require.Contains(t, text, "Older attempts that failed:\n- step-50 [failed] (workflow root, attempt 0)\n  Error: boom\n")
	require.Contains(t, text, "Left out: 188 older attempts. skip: 10 lists the next ones.\n")
	require.Contains(t, text, "only the newest 200 can be read")

	short := getRunListing(attemptRows(3, "", 1), 0, 0, false)
	require.Len(t, listed(short), 3)
	require.NotContains(t, short, "Left out")
	require.NotContains(t, short, "Older")
}

func TestGetRunBoundsTheOlderFailures(t *testing.T) {
	var failed []int
	for i := 20; i < 50; i++ {
		failed = append(failed, i)
	}
	text := getRunListing(attemptRows(60, "boom", failed...), 0, 0, false)
	require.Len(t, listed(text), 10+getRunMaxFailed)
	require.Contains(t, text, "Left out: 40 older attempts, 20 of them failed. skip: 10 lists the next ones.\n")
}

// Paging with the skip each answer names shows every attempt once, in order.
func TestGetRunPagesThroughEveryAttempt(t *testing.T) {
	rows := attemptRows(47, "")
	var got []string
	skip := 0
	for range 10 {
		text := getRunListing(rows, 20, skip, false)
		got = append(got, listed(text)...)
		_, rest, more := strings.Cut(text, ". skip: ")
		if !more {
			break
		}
		_, err := fmt.Sscanf(rest, "%d", &skip)
		require.NoError(t, err)
	}
	require.Equal(t, completedSteps(0, 47), got)

	require.Contains(t, getRunListing(rows, 0, 500, false), "None: only 47 attempts can be read, and skip passes them all.")
	require.Len(t, listed(getRunListing(rows, 1000, 0, false)), 47)
	require.Len(t, listed(getRunListing(rows, 0, -5, false)), 10)
}

// A long error or output is cut in the list, saying how to read it whole, and
// attempts: 1 with that skip does show it whole.
func TestGetRunCutsLongTextAndShowsItWholeOnRequest(t *testing.T) {
	rows := attemptRows(5, "")
	var lines []string
	for i := range 40 {
		lines = append(lines, fmt.Sprintf("line %02d %s", i, strings.Repeat("x", 90)))
	}
	output, err := json.Marshal(map[string]string{"stdout": strings.Join(lines, "\n")})
	require.NoError(t, err)
	rows[3].ActivityName, rows[3].ExitCode, rows[3].OutputJSON = "ExecuteRunStep", ptr.Of(int64(2)), ptr.Of(string(output))

	text := getRunListing(rows, 0, 0, false)
	require.Contains(t, text, "line 39")
	require.NotContains(t, text, "line 00")
	require.Contains(t, text, "  Cut. attempts: 1, skip: 3 shows it whole.\n")

	whole := getRunListing(rows, 1, 3, false)
	require.Equal(t, []string{"step-3 [failed]"}, listed(whole))
	require.Contains(t, whole, "line 00")
	require.Contains(t, whole, "line 39")
	require.NotContains(t, whole, "Cut.")
}

// Commands that print a lot do not crowd the other attempts out of the list.
func TestGetRunListsSeveralAttemptsWithLongOutput(t *testing.T) {
	rows := attemptRows(200, "")
	for i, row := range rows {
		row.ActivityName, row.ExitCode = "ExecuteRunStep", ptr.Of(int64(i%2))
		row.OutputJSON = ptr.Of(`{"stdout":"` + strings.Repeat("o", 3000) + `","stderr":"` + strings.Repeat("e", 3000) + `"}`)
	}
	page, failed, ok := strings.Cut(getRunListing(rows, 0, 0, false), "Older attempts that failed:\n")
	require.True(t, ok)
	require.GreaterOrEqual(t, len(listed(page)), 6)
	require.GreaterOrEqual(t, len(listed(failed)), 3)

	for _, row := range rows {
		row.ExitCode = ptr.Of(int64(0))
	}
	require.Len(t, listed(getRunListing(rows, 0, 0, false)), getRunDefaultAttempts)
}

// A released attempt whose retry is on another page is not waiting for one.
func TestGetRunRetryExpectedLooksAtEveryAttempt(t *testing.T) {
	rows := attemptRows(3, "RunStepReleased, retryable: true", 2)
	rows[0].StepID = "step-2"
	var b strings.Builder
	listRunNodes(rundiagnostics.Nodes(rows), 1, 2, true).write(&b, false, false)
	require.Contains(t, b.String(), "- step-2 [failed]")
	require.NotContains(t, b.String(), "[retry expected]")
}

// The whole answer stays under the tool output ceiling, so its end is never
// cut off, even with a long failure, a long message and long outputs. The
// workflow step's data still holds every attempt.
func TestGetRunAnswerFitsTheOutputCeiling(t *testing.T) {
	rows := attemptRows(201, "")
	for i, row := range rows {
		row.StepID = fmt.Sprintf("review.each.fix.attempt.step-%d", i)
		row.ActivityName, row.ExitCode = "ExecuteRunStep", ptr.Of(int64(i%2))
		row.OutputJSON = ptr.Of(`{"stdout":"` + strings.Repeat("o", 3000) + `","stderr":"` + strings.Repeat("e", 3000) + `"}`)
	}
	tool := getRunWithNodes(db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonFailed},
		db.Workflow{FailureDetail: ptr.Of(strings.Repeat("f", 4096))},
		func(context.Context) ([]*db.StepExecution, error) { return rows, nil })
	tool.repo.(*MockgetRunStore).ListContentBlocksFunc = func(context.Context, string) ([]*db.MessageContentBlock, error) {
		return []*db.MessageContentBlock{{BlockType: pb.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT, Content: ptr.Of(strings.Repeat("\U0001F600", 5000))}}, nil
	}
	resp, err := tool.Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target"})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.LessOrEqual(t, len(resp.Content), MaxOutputSize)
	require.Contains(t, resp.Content, "only the newest 200 can be read")

	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	require.Len(t, detail.Nodes, rundiagnostics.RecordLimit)
	require.True(t, detail.NodesTruncated)
}

// One attempt asked for whole, at the longest every text can be, also fits:
// the last message makes room, and what is still too long says it was cut.
func TestGetRunOneWholeAttemptFitsTheOutputCeiling(t *testing.T) {
	rows := attemptRows(1, strings.Repeat("r", 4000), 0)
	rows[0].ActivityName, rows[0].ExitCode = "ExecuteRunStep", ptr.Of(int64(1))
	rows[0].OutputJSON = ptr.Of(`{"stdout":"` + strings.Repeat("o", 8100) + `","stderr":"` + strings.Repeat("e", 8100) + `"}`)
	tool := getRunWithNodes(db.WorkflowStatus{State: db.WorkflowStateStopped, StopReason: db.StopReasonFailed},
		db.Workflow{FailureDetail: ptr.Of(strings.Repeat("f", 4096))},
		func(context.Context) ([]*db.StepExecution, error) { return rows, nil })

	resp, err := tool.Execute(callerRC("caller", "tc"), GetRunParams{RunID: "target", Attempts: 1})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.LessOrEqual(t, len(resp.Content), MaxOutputSize)
	require.Contains(t, resp.Content, strings.Repeat("r", 4000))
	require.Contains(t, resp.Content, strings.Repeat("e", 8100))
	require.Contains(t, resp.Content, "  Cut: only the end of its output fits in one answer.\n")
	require.Contains(t, resp.Content, "Last assistant message: left out")
	require.NotContains(t, resp.Content, "the last thing said")

	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	require.Equal(t, "the last thing said", detail.LastMessage)
}
