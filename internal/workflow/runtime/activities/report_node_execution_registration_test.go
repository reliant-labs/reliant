// Copyright (c) 2026 Reliant Labs
package activities

import (
	"testing"

	"github.com/stretchr/testify/require"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// The workflow dispatches the Engine node execution report by name, and the
// handler registers under its own; a mismatch would leave every report of
// every Engine run failing to start, and no node execution charged.
func TestReportNodeExecutionNameMatchesTheWorkflow(t *testing.T) {
	require.Equal(t, v2.ReportNodeExecutionActivityName, handlers.NewReportNodeExecutionActivity(nil).Name())
	require.Equal(t, v2.ReportNodeExecutionActivityName, handlers.ReportNodeExecutionActivityName)
}
