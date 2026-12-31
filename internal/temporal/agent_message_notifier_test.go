// Copyright (c) 2026 Reliant Labs
package temporal

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/threadwake"
)

// An agent's message to another of its chat wakes the thread it is for, and is
// no person's input: it neither ends a wait on the user nor makes the run the
// owner's.
func TestAgentMessageWakesAsNoPersonsInput(t *testing.T) {
	c := &stopperTemporalClient{}
	NewAgentMessageNotifier(c, func(context.Context, string) (string, bool) { return "wf", true }).
		NotifyAgentMessageQueued(context.Background(), "chat", "agent")
	require.Equal(t, []recordedStopSignal{{workflowID: "wf", name: threadwake.SignalName,
		arg: threadwake.Signal{Thread: "agent", Reason: threadwake.ReasonMailbox, KeepsRunIdentity: true, FromOwnAgent: true}}}, c.signals)
}
