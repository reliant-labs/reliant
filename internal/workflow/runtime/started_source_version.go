// Copyright (c) 2025 Reliant Labs
package runtime

import "go.temporal.io/sdk/workflow"

// Old runs continued after a retryable started-status failure, and attention
// runs retained their failure/finally handlers. Preserve both command sequences
// when replaying a history recorded before source failures became terminal.
const startedSourceFailureChangeID = "started-source-failure-handling"

func startedSourceFailureHandling(ctx workflow.Context) bool {
	return workflow.GetVersion(ctx, startedSourceFailureChangeID, workflow.DefaultVersion, 1) != workflow.DefaultVersion
}
