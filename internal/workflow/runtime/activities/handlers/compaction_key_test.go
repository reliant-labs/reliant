// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"
)

// A chat's own thread keeps one workflow id over all its runs, so the run id
// is what tells their activities apart.
func TestCompactionKey_OnePerRunAndSharedByRetries(t *testing.T) {
	t.Parallel()
	info := activity.Info{ActivityID: "1314", Attempt: 1, WorkflowExecution: workflow.Execution{ID: "chat", RunID: "run-1"}}
	retry, nextRun := info, info
	retry.Attempt = 2
	nextRun.WorkflowExecution.RunID = "run-2"
	assert.Equal(t, compactionKey(info), compactionKey(retry))
	assert.NotEqual(t, compactionKey(info), compactionKey(nextRun))
}
