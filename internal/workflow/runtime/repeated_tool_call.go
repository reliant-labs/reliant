// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// RepeatedToolCallLimit is how many times in a row an unattended agent may
// make the very same tool calls and get the very same results before its step
// is ended with an error. Nothing about the tenth answer differs from the
// first, so the model has no reason to do anything else on the eleventh. Far
// above RepeatedToolErrorLimit, because a call that works may be repeated for
// a reason, a call that keeps failing may not.
const RepeatedToolCallLimit = 10

// repeatedToolCallWait is how long a batch takes before it counts as waiting
// for something (`sleep 30 && gh pr checks`): an agent stuck on one call gets
// its answer at once, an agent polling makes itself wait.
const repeatedToolCallWait = 10 * time.Second

// repeatedToolCallChangeID gates the breaker's count of identical calls
// (workflow.GetVersion), asked only where it would trip: a history recorded
// before it kept looping there.
const repeatedToolCallChangeID = "repeated-tool-call-breaker"

// pollingToolNames read the state of something that moves on without the
// agent, so asking again is how they are used. The tools that only wait
// (types.IsWaitTool) are the rest of the set. Adding or removing a name
// changes where a recorded run trips, so it needs a GetVersion gate.
var pollingToolNames = []string{
	names.ToolShellOutput, names.ToolShellList,
	names.ToolWaitFor, names.ToolListWaits,
	names.ToolGetRun, names.ToolListRuns, names.ToolListInbox, names.ToolListTriggerEvents,
	names.ToolGetChange, names.ToolListChanges, names.ToolChangeResults,
	names.ToolListMachines,
}

func isPollingTool(name string) bool {
	return types.IsWaitTool(name) || slices.Contains(pollingToolNames, strings.TrimSpace(name))
}

// ToolCallStreak is one thread's run of identical tool batches, as a
// continue-as-new carries it.
type ToolCallStreak struct {
	Signature string `json:"signature"`
	Count     int    `json:"count"`
}

// ObserveCalls records a completed step for thread and returns an error once
// the thread has repeated one batch of tool calls, with identical inputs and
// identical results, RepeatedToolCallLimit times in a row.
//
// Counting policy, beside Observe's (which ends identical FAILURES sooner):
//   - A batch with the same calls, inputs and results as the previous one →
//     streak++. Any difference, a changed result included, starts a new one.
//   - A batch that polls or waits, by its tool or by how long it took, clears
//     the streak: an agent that checks, waits and checks again is waiting for
//     something, however often the answer is the same.
//   - Anything that is not a tool batch is neutral, as in Observe.
//
// Fed only recorded results and workflow time, so replay rebuilds it exactly.
// Nil-receiver safe.
func (b *RepeatedToolErrorBreaker) ObserveCalls(thread, activityName string, stepEvent *StepEvent, inputs map[string]string, took time.Duration) error {
	if b == nil || activityName != executeToolsActivityName || stepEvent == nil || stepEvent.Error != nil {
		return nil
	}
	results, ok := stepEvent.Data["tool_results"].([]interface{})
	if !ok || len(results) == 0 {
		return nil
	}
	signature, countable := callSignature(results, inputs)
	if !countable || took >= repeatedToolCallWait {
		delete(b.calls, thread)
		return nil
	}
	count := bump(b.calls, thread, signature)
	if count < RepeatedToolCallLimit {
		return nil
	}
	// A person's message can resume the agent (subagent_resume.go): it starts
	// counting afresh then, not one call from being ended again.
	delete(b.calls, thread)
	return &TerminalError{Message: fmt.Sprintf(
		"the agent made the same tool call %d times in a row with the same input and got the same result every time, so the run was ended instead of repeating it again: %s",
		count, describeCalls(results, inputs))}
}

// callSignature identifies a batch by its calls: each one's tool, input and
// whole result. Not countable: a batch with a polling call, or with a result
// whose input is unknown, which cannot be told from a different call.
func callSignature(results []interface{}, inputs map[string]string) (string, bool) {
	parts := make([]string, 0, len(results))
	for _, item := range results {
		tr, ok := item.(map[string]interface{})
		if !ok {
			return "", false
		}
		id, _ := tr["tool_call_id"].(string)
		input, known := inputs[id]
		name, _ := tr["name"].(string)
		if !known || isPollingTool(name) {
			return "", false
		}
		content, _ := tr["content"].(string)
		parts = append(parts, fmt.Sprintf("%s\x00%s\x00%v\x00%v\x00%s", name, input, tr["is_error"] == true, tr["attachment_ids"], content))
	}
	sort.Strings(parts)
	return inputDigest(strings.Join(parts, "\x01")), true
}

func describeCalls(results []interface{}, inputs map[string]string) string {
	var out []string
	for _, item := range results {
		tr, _ := item.(map[string]interface{})
		name, _ := tr["name"].(string)
		id, _ := tr["tool_call_id"].(string)
		input := []rune(inputs[id])
		if len(input) > 300 {
			input = append(input[:300:300], '…')
		}
		out = append(out, fmt.Sprintf("%s %s", name, string(input)))
	}
	return strings.Join(out, "; ")
}

// callsHandoff is every thread's streak worth carrying to a successor: a
// single batch repeats nothing yet. Nil-receiver safe.
func (b *RepeatedToolErrorBreaker) callsHandoff() map[string]ToolCallStreak {
	if b == nil {
		return nil
	}
	var out map[string]ToolCallStreak
	for thread, streak := range b.calls {
		if streak.count < 2 {
			continue
		}
		if out == nil {
			out = map[string]ToolCallStreak{}
		}
		out[thread] = ToolCallStreak{Signature: streak.signature, Count: streak.count}
	}
	return out
}

// seedCalls restores the streaks a predecessor carried.
func (b *RepeatedToolErrorBreaker) seedCalls(streaks map[string]ToolCallStreak) {
	for thread, streak := range streaks {
		b.calls[thread] = &toolErrorStreak{signature: streak.Signature, count: streak.Count}
	}
}
