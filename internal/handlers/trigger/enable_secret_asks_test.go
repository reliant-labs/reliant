// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/secretrequests"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const askingWorkflowYAML = `name: asking
triggers:
  - name: hook
    webhook: {}
    prompt: "Sync it."
secrets:
  ATTIO_KEY:
    environment: reliant/prod
    request: {kind: provide, hosts: [api.attio.com]}
  CP_READ:
    environment: reliant/prod
    mint: {access_token: {scopes: [obs:read]}, hosts: [api.reliantlabs.io]}
  PLAIN:
    environment: reliant/prod
entry: [a]
nodes:
  - id: a
    type: action
    uses: http/request@1
    with:
      url: https://api.attio.com/v2/x
      headers:
        Authorization: "Bearer {{ secrets.ATTIO_KEY }}"
        X-Read: "{{ secrets.CP_READ }}"
        X-Plain: "{{ secrets.PLAIN }}"
`

type fakeSecretAsks struct {
	got []secretrequests.DeclaredInput
}

func (f *fakeSecretAsks) FileDeclared(_ context.Context, in secretrequests.DeclaredInput) ([]secretrequests.DeclaredResult, error) {
	f.got = append(f.got, in)
	out := make([]secretrequests.DeclaredResult, 0, len(in.Asks))
	for _, a := range in.Asks {
		r := secretrequests.DeclaredResult{Ask: a}
		switch a.Name {
		case "ATTIO_KEY":
			r.Filed = &secretrequests.Filed{RequestID: "cr-1", Created: true, Status: "pending"}
		default:
			r.Filed = &secretrequests.Filed{Satisfied: true}
		}
		out = append(out, r)
	}
	return out, nil
}

// Enabling files what the workflow asks for, as the person enabling it,
// for their saved workflow; a secret it declares without mint: or request:
// asks for nothing.
func TestEnableFilesTheWorkflowsSecretAsks(t *testing.T) {
	t.Parallel()
	env, _ := setupInboundTriggerTest(t)
	env.saveWorkflow(t, "asking", askingWorkflowYAML)
	wf, err := wfyaml.ParseWorkflow([]byte(askingWorkflowYAML))
	require.NoError(t, err)

	asks := &fakeSecretAsks{}
	env.svc.deps.SecretAsks = asks
	got := env.svc.fileEnabledSecretAsks(env.ctx, env.userID, env.projectID, "acme",
		launch.AutomationScope(env.userID, env.projectID, env.daemonID), "asking", wf)
	require.Len(t, asks.got, 1)
	in := asks.got[0]
	assert.Equal(t, env.userID, in.UserID)
	assert.Equal(t, "acme", in.OrgID)
	assert.Equal(t, "asking", in.WorkflowSlug)
	assert.Empty(t, in.ChatID, "enabled from its page: no chat")
	require.Len(t, in.Asks, 2)

	require.Len(t, got, 2)
	assert.Equal(t, "ATTIO_KEY", got[0].SecretName)
	assert.Equal(t, "pending", got[0].Status)
	assert.Equal(t, "cr-1", got[0].RequestId)
	assert.Equal(t, "provide", got[0].Kind)
	assert.Equal(t, "CP_READ", got[1].SecretName)
	assert.Equal(t, "satisfied", got[1].Status)
}

// The enable stands whatever filing does: with no organization (or no
// control plane) each ask is reported as not filed.
func TestEnableReportsAsksItCouldNotFile(t *testing.T) {
	t.Parallel()
	env, _ := setupInboundTriggerTest(t)
	env.saveWorkflow(t, "asking", askingWorkflowYAML)
	env.svc.deps.SecretAsks = &fakeSecretAsks{}

	resp := env.enable(t, env.enableRequest(func(r *reliantv1.EnableWorkflowRequest) { r.Workflow = "asking" }))
	require.True(t, resp.Enabled, "%v", resp.Results)
	require.Len(t, resp.SecretRequests, 2)
	for _, r := range resp.SecretRequests {
		assert.Equal(t, "failed", r.Status)
		assert.Contains(t, r.Message, "no organization")
	}

	wf, err := wfyaml.ParseWorkflow([]byte(askingWorkflowYAML))
	require.NoError(t, err)
	env.svc.deps.SecretAsks = nil
	got := env.svc.fileEnabledSecretAsks(env.ctx, env.userID, env.projectID, "acme", launch.AutomationScope(env.userID, env.projectID, env.daemonID), "asking", wf)
	require.Len(t, got, 2)
	assert.Contains(t, got[0].Message, "hosted control plane")
	assert.Equal(t, "the control plane could not take it right now; enabling again retries", secretAskErrorText(errors.New("boom")))
}
