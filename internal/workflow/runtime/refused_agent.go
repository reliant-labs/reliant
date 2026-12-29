// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
)

// A sub-agent whose last turn the model provider declined has ended, and its
// parent is told so (handlers.FetchThreadResultActivity). It is not one that
// stopped on a failure: those are resumed by whatever resumes the chat, a
// person's next message included, and this one would send the same history to
// be declined again. Only spawn(agent_id=...) runs it again.

// agentEnd is how a sub-agent's last turn ended.
type agentEnd struct {
	// stopReason is its workflow's stop_reason output, empty when the
	// workflow has none.
	stopReason string
	// refused is false in a history that resumed such an agent, up to the
	// first one that ends after the replay.
	refused bool
}

// agentEnded reads how a sub-agent ended off its workflow's outputs.
func (t *ChildWorkflowTracker) agentEnded(ctx workflow.Context, outputs map[string]interface{}) agentEnd {
	var end agentEnd
	end.stopReason, _ = outputs["stop_reason"].(string)
	if end.stopReason == stopreason.Refused && t != nil {
		t.refusedAgents++
		end.refused = t.providerVersion(ctx, "refused-agent-is-not-resumed", t.refusedAgents)
	}
	return end
}
