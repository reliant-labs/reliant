// Copyright (c) 2025 Reliant Labs

package ghdelegated

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// launchedByActivation records that a scheduled activation of userID, whose
// `repository` input is repository, launched run's chat.
func (e *env) launchedByActivation(run, userID, repository string) {
	e.t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	projectID := "proj-" + uuid.NewString()
	require.NoError(e.t, rowreads.Of(e.repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "p", Path: e.t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	trigger := "trg-" + uuid.NewString()
	require.NoError(e.t, triggertest.Create(ctx, e.repo, &core.Trigger{
		ID: trigger, UserID: userID, ProjectID: projectID, Name: "blog-" + trigger, Kind: core.TriggerKindSchedule,
		Enabled: true, Workflow: "gtm-blog-pr-publisher", NoMachine: true, Config: json.RawMessage(`{"cron":["0 10 * * 1-5"]}`),
		Params: map[string]any{"repository": repository}, ActingIdentity: core.ActingIdentityApp,
		CreatedAt: now, UpdatedAt: now,
	}))
	created, err := rowreads.WithRepo(e.repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &trigger, UserID: userID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: run, OccurredAt: now, Outcome: core.TriggerEventLaunched, ChatID: &run,
	})
	require.NoError(e.t, err)
	require.True(e.t, created)
}

// TestRepoContentWriteActionNodeEndToEnd drives github/content.put@1 through
// the real DynamicWorkflow, ActionActivity, credential source and broker, in
// a run an activation launched acting as the App (owner decision c669496f,
// 2026-12-15: server-side GitHub writes, workflows only, on the activation's
// repository, with the App's per-repository installation token). The write to
// the activation's repository is sent with the installation token minted for
// it; a write anywhere else, or in a run that does not act as the App, is
// refused before a token is even minted.
func TestRepoContentWriteActionNodeEndToEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t)

	var mu sync.Mutex
	var gotAuth, gotPath string
	sent := 0
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.EscapedPath()
		sent++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"content": {"path": "content/blog/a.md", "sha": "95b966ae1c166bd92f8ae7d1c313e738c731dfc3"},
		  "commit": {"sha": "6dcb09b5b57875f334f61aebed695e2e4193db5e"}}`))
	}))
	host, err := url.Parse(srv.URL)
	require.NoError(t, err)
	cat := githubCatalogAt(t, srv.URL)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())

	for _, tc := range []struct {
		name   string
		repo   string
		inputs map[string]any
		sent   bool
	}{
		{name: "the activation's repository", repo: "site", inputs: map[string]any{v2.InputKeyActingIdentity: "app", v2.InputKeyAutomation: "blog"}, sent: true},
		{name: "another repository", repo: "other", inputs: map[string]any{v2.InputKeyActingIdentity: "app", v2.InputKeyAutomation: "blog"}},
		{name: "a run that does not act as the App", repo: "site", inputs: map[string]any{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			sent, gotAuth, gotPath = 0, "", ""
			mu.Unlock()
			runID := e.newRun("idp|alice")
			e.launchedByActivation(runID, "idp|alice", "acme/site")
			inst := &fakeInstallations{}
			action := handlers.NewActionActivityWith(cat, httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool), e.botSource(host.Host, inst))

			result := runActionNode(t, runID, action, &reliantv1.ActionArgs{
				Uses: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "github/content.put@1"}},
				With: map[string]*structpb.Value{
					"owner":   structpb.NewStringValue("acme"),
					"repo":    structpb.NewStringValue(tc.repo),
					"branch":  structpb.NewStringValue("gtm/blog-item1"),
					"path":    structpb.NewStringValue("content/blog/a.md"),
					"content": structpb.NewStringValue("---\ntitle: A\n---\n\nHello.\n"),
					"message": structpb.NewStringValue("Add blog post: A"),
				},
			}, tc.inputs)

			mu.Lock()
			defer mu.Unlock()
			if !tc.sent {
				assert.Equal(t, true, result.Outputs["is_error"], "the write is refused")
				assert.Zero(t, sent, "nothing reached GitHub")
				assert.Empty(t, inst.asked, "no token was minted for a refused write")
				return
			}
			assert.Equal(t, false, result.Outputs["is_error"], "outputs: %v", result.Outputs)
			assert.Equal(t, 1, sent)
			assert.Equal(t, "Bearer ghs_bot_token_5d8e", gotAuth, "the App's installation token, never the owner's")
			assert.Equal(t, "/repos/acme/site/contents/content%2Fblog%2Fa.md", gotPath)
			require.Len(t, inst.asked, 1)
			assert.Equal(t, "acme", inst.asked[0].Owner)
			assert.Equal(t, "site", inst.asked[0].Repo, "minted for the one repository written")
			assert.Equal(t, map[string]string{"contents": "write"}, inst.asked[0].Permissions)
			assert.Empty(t, e.cp.asked, "the owner's own token is never fetched")
		})
	}
}

// runActionNode runs a one-node workflow whose node is args, as runID, with
// inputs, through the real DynamicWorkflow and action.
func runActionNode(t *testing.T, runID string, action *handlers.ActionActivity, args *reliantv1.ActionArgs, inputs map[string]any) v2.WorkflowResult {
	t.Helper()
	wf := &reliantv1.Workflow{
		Name:  "gh-write",
		Entry: []string{"put"},
		Nodes: []*reliantv1.Node{{Id: "put", Type: model.NodeTypeAction, Args: &reliantv1.Node_Action{Action: args}}},
		Outputs: map[string]string{
			"is_error": "{{nodes.put.is_error}}",
			"content":  "{{nodes.put.content}}",
		},
	}
	workflowBytes, err := protojson.Marshal(wf)
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: runID})
	env.RegisterActivityWithOptions(func(ctx context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		out, err := action.Execute(ctx, in)
		if err != nil {
			return nil, err
		}
		encoded, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}.Marshal(out)
		if err != nil {
			return nil, err
		}
		var asMap map[string]interface{}
		return asMap, json.Unmarshal(encoded, &asMap)
	}, activity.RegisterOptions{Name: "Action"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.LoadWorkflowInput) (v2.LoadedWorkflow, error) {
		return v2.LoadedWorkflow{WorkflowJSON: workflowBytes}, nil
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (interface{}, error) { return nil, nil },
		activity.RegisterOptions{Name: "WorkflowStatus"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{}, nil
	}, activity.RegisterOptions{Name: "Cleanup"})

	env.ExecuteWorkflow(v2.DynamicWorkflow, v2.WorkflowInput{
		ChatID: runID, WorkflowName: "gh-write", Inputs: inputs,
		ExecContext: &v2.ExecutionContext{ChatID: runID, Thread: runID, ThreadMode: model.ThreadModeNew, WorkflowName: "gh-write"},
	})
	require.NoError(t, env.GetWorkflowError())
	var result v2.WorkflowResult
	require.NoError(t, env.GetWorkflowResult(&result))
	return result
}
