// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/proto"
	structpb "google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// linearStep is an action step that creates an issue at a Linear of the test's
// own, which counts the creates.
func linearStep(t *testing.T) (*ActionActivity, *reliantv1.Node, *atomic.Int32) {
	t.Helper()
	var mu sync.Mutex
	issues := map[string]map[string]any{}
	creates := &atomic.Int32{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		mu.Lock()
		defer mu.Unlock()
		var body map[string]any
		if strings.Contains(req.Query, "issueCreate(") {
			creates.Add(1)
			input, _ := req.Variables["i"].(map[string]any)
			id, _ := input["id"].(string)
			issues[id] = map[string]any{"id": id, "identifier": "ENG-7", "url": "https://linear.app/example/issue/ENG-7"}
			body = map[string]any{"data": map[string]any{"issueCreate": map[string]any{"success": true, "issue": issues[id]}}}
		} else if issue, ok := issues[req.Variables["id"].(string)]; ok {
			body = map[string]any{"data": map[string]any{"issue": issue}}
		} else {
			body = map[string]any{"data": nil, "errors": []any{map[string]any{"message": "Entity not found: Issue"}}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	var linear *reliantv1.IntegrationManifest
	for _, m := range catalog.MustBuiltin().Manifests() {
		if m.GetId() == "linear" {
			linear = proto.Clone(m).(*reliantv1.IntegrationManifest)
		}
	}
	require.NotNil(t, linear)
	linear.Connection.BaseUrl = srv.URL
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	a := over(NewActionActivityWith(catalog.New([]*reliantv1.IntegrationManifest{linear}),
		httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool), staticCred{id: "conn_l", secret: "k-secret-9"}), newMemoryLedger())
	node := &reliantv1.Node{Id: "file", Type: "action", Args: &reliantv1.Node_Action{Action: &reliantv1.ActionArgs{
		Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "linear/issue.create@1"}},
		With: map[string]*structpb.Value{"team_id": structpb.NewStringValue("9cfb482a-81e3-4154-b5b9-2c805e70a02d"), "title": structpb.NewStringValue("Checkout times out")},
	}}}
	return a, node, creates
}

// A Linear issue's id comes from the step's write, which stays when the step is
// started again: it asks for the issue it asked for before, and finds it.
func TestActionNodeMakesOneLinearIssueAcrossDispatches(t *testing.T) {
	t.Parallel()
	a, node, creates := linearStep(t)
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivity(a.Execute)
	var ids []string
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		for dispatch := int32(1); dispatch <= 3; dispatch++ {
			input := types.ActivityInput{Runtime: types.RuntimeContext{WorkflowID: "run-1", StepID: "file", WriteID: "write-1", WriteDispatch: dispatch, WriteStartedAt: workflow.Now(ctx)}, Node: node}
			var out reliantv1.ActionOutput
			if err := workflow.ExecuteActivity(ctx, a.Execute, input).Get(ctx, &out); err != nil {
				return err
			}
			assert.False(t, out.GetIsError(), out.GetContent())
			ids = append(ids, out.GetData().GetFields()["id"].GetStringValue())
		}
		return nil
	})
	require.NoError(t, env.GetWorkflowError())

	require.Len(t, ids, 3)
	assert.NotEmpty(t, ids[0])
	assert.Equal(t, ids[0], ids[1])
	assert.Equal(t, ids[0], ids[2])
	assert.EqualValues(t, 1, creates.Load())
}

// A rollback: the new worker's create uses the same issue UUID an old
// worker derives from the scheduled execution, even when its result was lost.
func TestOldWorkerFindsTheLinearIssueOfAWorkerThatNamesWrites(t *testing.T) {
	t.Parallel()
	a, node, creates := linearStep(t)
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
		if activity.GetInfo(ctx).Attempt > 1 {
			in.Runtime.WriteID, in.Runtime.WriteDispatch = "", 0
			return a.Execute(ctx, in)
		}
		out, err := a.Execute(ctx, in)
		require.NoError(t, err)
		require.False(t, out.GetIsError(), out.GetContent())
		return nil, errors.New("the worker died")
	}, activity.RegisterOptions{Name: "Action"})
	var out reliantv1.ActionOutput
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
		input := types.ActivityInput{Runtime: types.RuntimeContext{WorkflowID: "run-1", StepID: "file", WriteID: "write-1", WriteDispatch: 1}, Node: node}
		return workflow.ExecuteActivity(ctx, "Action", input).Get(ctx, &out)
	})
	require.NoError(t, env.GetWorkflowError())
	assert.False(t, out.GetIsError(), out.GetContent())
	assert.EqualValues(t, 1, creates.Load())
}

// A rolling deploy: a worker that does not name writes made the issue and died.
// The attempt that follows here finds it.
func TestActionNodeFindsTheLinearIssueOfAWorkerThatDoesNotNameWrites(t *testing.T) {
	t.Parallel()
	a, node, creates := linearStep(t)
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (*reliantv1.ActionOutput, error) {
		if activity.GetInfo(ctx).Attempt > 1 {
			return a.Execute(ctx, in)
		}
		in.Runtime.WriteID, in.Runtime.WriteDispatch = "", 0
		_, _ = a.Execute(ctx, in)
		return nil, errors.New("the worker died")
	}, activity.RegisterOptions{Name: "Action"})
	var out reliantv1.ActionOutput
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute,
			RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: types.StepActivityMaxAttempts}})
		input := types.ActivityInput{Runtime: types.RuntimeContext{WorkflowID: "run-1", StepID: "file", WriteID: "write-1", WriteDispatch: 1}, Node: node}
		return workflow.ExecuteActivity(ctx, "Action", input).Get(ctx, &out)
	})
	require.NoError(t, env.GetWorkflowError())

	assert.False(t, out.GetIsError(), out.GetContent())
	assert.EqualValues(t, 1, creates.Load())
}
