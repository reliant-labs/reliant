// Copyright (c) 2025 Reliant Labs
//
//go:build replayfixtures

package replaytest

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// rootLoadOutageWorkflowName is the user-draft workflow of the
// root_load_outage scenario.
const rootLoadOutageWorkflowName = "replay-root-load-outage"

const rootLoadOutageWorkflowYAML = `name: replay-root-load-outage
apiVersion: "0.0.5"
description: |
  One call_llm node. The replay fixtures' outage injector fails the local
  attempts of its root load as a database that did not answer would.

entry: [work]

inputs:
  model:
    type: model
    default:
      tags: [flagship]

nodes:
  - id: work
    type: call_llm
    args:
      model: "{{inputs.model}}"
`

// rootLoadOutageInjector fails the local root load of the scenario's run with
// the error the activity wrapper gives for a database that did not answer.
type rootLoadOutageInjector struct {
	interceptor.WorkerInterceptorBase
}

func (*rootLoadOutageInjector) InterceptActivity(_ context.Context, next interceptor.ActivityInboundInterceptor) interceptor.ActivityInboundInterceptor {
	return &outageInjectorInbound{ActivityInboundInterceptorBase: interceptor.ActivityInboundInterceptorBase{Next: next}}
}

type outageInjectorInbound struct {
	interceptor.ActivityInboundInterceptorBase
}

func (i *outageInjectorInbound) ExecuteActivity(ctx context.Context, in *interceptor.ExecuteActivityInput) (interface{}, error) {
	if activity.GetInfo(ctx).IsLocalActivity && len(in.Args) > 0 && loadsWorkflow(in.Args[0], rootLoadOutageWorkflowName) {
		return nil, temporal.NewApplicationError("database unavailable", v2.DatabaseUnavailableErrType)
	}
	return i.Next.ExecuteActivity(ctx, in)
}

func loadsWorkflow(arg interface{}, name string) bool {
	switch input := arg.(type) {
	case types.LoadWorkflowInput:
		return input.WorkflowName == name
	case *types.LoadWorkflowInput:
		return input != nil && input.WorkflowName == name
	}
	return false
}

// TestGenerateFixture_RootLoadOutage pins a run whose database did not answer
// its local root load: the run records root-load-waits-for-database and loads
// again as a regular activity.
func TestGenerateFixture_RootLoadOutage(t *testing.T) {
	h := newHarness(t, NewScriptedLLM(Turn{Text: "All done."}))
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, h.Stack.Repo).CreateWorkflowDraft(h.Ctx, &db.WorkflowDraft{
		ID:         uuid.New().String(),
		UserID:     h.UserID,
		Name:       rootLoadOutageWorkflowName,
		Slug:       rootLoadOutageWorkflowName,
		Definition: rootLoadOutageWorkflowYAML,
		Status:     db.WorkflowDraftStatusComplete,
		CreatedAt:  now,
		UpdatedAt:  now,
	}), "create the scenario's workflow draft")

	workflowID := h.StartChat(rootLoadOutageWorkflowName, "Please do the work", nil).WorkflowId

	h.WaitTemporalWorkflowDone(workflowID)
	h.WaitWorkflowStatus(workflowID, db.Completed())
	h.ExportHistory(workflowID, "root_load_outage")
}
