// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"fmt"
	"strings"

	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// A compaction a person asked for (core.CompactWorkflowName) is a run beside
// the chat's own. It never pauses: a pause waits for a message to resume it,
// and the chat's messages go to the chat's own run. So whatever stops it ends
// it, a provider's usage limit included, and the chat says why and that the
// conversation is as it was. The person can ask again.

// compactionEndsChangeID gates all of this: a compaction recorded before it
// replays as it ran, pausing on a failure.
const compactionEndsChangeID = "compaction-ends-instead-of-pausing"

// compactionErrorType is the error_type of a compaction that changed nothing.
const compactionErrorType = "compaction_failed"

// compactionNodeID is the one node of the compact workflow, named after its type.
const compactionNodeID = model.NodeTypeCompact

const compactionUnchanged = "Nothing was changed: the conversation still has its full context."

// endsOnStepFailure reports whether a step that exhausted its retries ends
// this run at once, before it waits out a usage limit or pauses.
func endsOnStepFailure(ctx workflow.Context, workflowName string) bool {
	return workflowName == core.CompactWorkflowName &&
		workflow.GetVersion(ctx, compactionEndsChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}

// leavesChatAsItWas reports whether this run's end cleans nothing up. The
// cleanup closes every pending card of the chat and every open tool call of the
// thread, for the run that asked for them; a compaction asks for none, and what
// it finds is the chat's own run's, whose card can still be answered.
func leavesChatAsItWas(ctx workflow.Context, workflowName string) bool {
	return endsOnStepFailure(ctx, workflowName)
}

// reportCompactionEnd tells the chat why its compaction changed nothing: it
// failed with retErr, or its node declined and said so in its output. A
// compaction that did its work, one that was stopped, and any other workflow
// report nothing.
func reportCompactionEnd(ctx workflow.Context, input WorkflowInput, workflowID, thread string, retErr error, nodeOutputs map[string]interface{}) {
	if input.WorkflowName != core.CompactWorkflowName || ctx.Err() != nil || isContinueAsNew(retErr) {
		return
	}
	reason := ""
	if retErr != nil {
		reason = compactionFailureReason(retErr)
	} else if out, ok := nodeOutputs[compactionNodeID].(map[string]interface{}); ok {
		reason, _ = out["skipped_reason"].(string)
	}
	if reason == "" || !endsOnStepFailure(ctx, input.WorkflowName) {
		return
	}
	message := fmt.Sprintf("The conversation could not be compacted: %s. %s", strings.TrimRight(strings.TrimSpace(reason), "."), compactionUnchanged)
	notifyWorkflowError(ctx, input.ChatID, workflowID, input.WorkflowName, thread, compactionErrorType, message)
}

// compactionFailureReason is err in the words the chat shows for a failed
// model call, or what it says itself.
func compactionFailureReason(err error) string {
	if summary := extractLLMErrorSummary(err.Error()); summary != "" {
		return summary
	}
	return cleanTemporalError(err.Error())
}
