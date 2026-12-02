// Copyright (c) 2025 Reliant Labs

package trigger

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// fakeNamedConnections is the rule a run's call applies, over a fixed table:
// a connection usable by (user, org).
type fakeNamedConnections struct {
	usable map[string]bool // "user|org|connection"
	asked  []string
}

func (f *fakeNamedConnections) UsableBy(_ context.Context, userID, orgID string, ref connections.Ref) error {
	key := userID + "|" + orgID + "|" + ref.ConnectionID
	f.asked = append(f.asked, key)
	if f.usable[key] {
		return nil
	}
	return &connections.Error{Code: connections.CodeFailedPrecondition, Message: "no such connection"}
}

type fakeOrgApps map[string][]gitcredentialclient.OrgInstallation

func (f fakeOrgApps) ListOrgGitHubInstallations(_ context.Context, orgID string) ([]gitcredentialclient.OrgInstallation, error) {
	return f[orgID], nil
}

type orgMembers map[string]bool // "user@org"

func (m orgMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[userID+"@"+orgID], true, nil
}

const namedWorkflow = `
name: pr-review
inputs:
  github_connection: {type: string, default: ""}
  repo: {type: string, default: "acme/api"}
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [fast]}
      tools_config: {preloaded_tools: [github__pr_get]}
      connections:
        github: "{{ inputs.github_connection }}"
  - id: review
    type: workflow
    ref: builtin://autopilot-agent
    args:
      connections: {github: conn_literal}
  - id: from_output
    type: call_llm
    args:
      model: {tags: [fast]}
      connections:
        github: "{{ nodes.agent.response_text }}"
`

func TestNamedConnectionRefs_ResolvesWhatItCanNow(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(namedWorkflow))
	require.NoError(t, err)

	refs := namedConnectionRefs(wf, map[string]any{"github_connection": "conn_org_a"})
	assert.Equal(t, []namedConnectionRef{
		{node: "agent", integrationID: "github", connectionID: "conn_org_a"},
		{node: "review", integrationID: "github", connectionID: "conn_literal"},
	}, refs, "a name read from a node's output is left to the run")

	refs = namedConnectionRefs(wf, map[string]any{"github_connection": ""})
	assert.Equal(t, []namedConnectionRef{{node: "review", integrationID: "github", connectionID: "conn_literal"}}, refs,
		"a name that resolves to empty names nothing")
}

func TestCheckNamedConnections(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(namedWorkflow))
	require.NoError(t, err)
	ctx := authz.WithMembership(context.Background(), orgMembers{"svc@org-a": true})
	named := &fakeNamedConnections{usable: map[string]bool{
		"svc|org-a|conn_org_a":   true,
		"svc|org-a|conn_literal": true,
	}}
	s := &Service{deps: Deps{NamedConnections: named, OrgGitHubApps: fakeOrgApps{"org-a": {{InstallationID: 4242}}}}}

	t.Run("connections of the runs' org are accepted", func(t *testing.T) {
		require.NoError(t, s.checkNamedConnections(ctx, "svc", "org-a", wf, map[string]any{"github_connection": "conn_org_a"}))
	})
	t.Run("another org's connection is refused", func(t *testing.T) {
		err := s.checkNamedConnections(ctx, "svc", "org-a", wf, map[string]any{"github_connection": "conn_org_b"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), `node "agent" names github connection "conn_org_b"`)
	})
	t.Run("the org is the project's: the same connection from another org's project is refused", func(t *testing.T) {
		err := s.checkNamedConnections(ctx, "svc", "org-b", wf, map[string]any{"github_connection": "conn_org_a"})
		require.Error(t, err)
	})
	t.Run("a project in no org can name no org connection", func(t *testing.T) {
		err := s.checkNamedConnections(ctx, "svc", "", wf, map[string]any{"github_connection": "conn_org_a"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "belongs to no organization")
	})
	t.Run("the org's linked GitHub App installation, for a member", func(t *testing.T) {
		require.NoError(t, s.checkNamedConnections(ctx, "svc", "org-a", wf, map[string]any{"github_connection": "controlplane:github-app:4242"}))
		err := s.checkNamedConnections(ctx, "svc", "org-a", wf, map[string]any{"github_connection": "controlplane:github-app:9999"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not linked")
		stranger := authz.WithMembership(context.Background(), orgMembers{})
		require.Error(t, s.checkNamedConnections(stranger, "svc", "org-a", wf, map[string]any{"github_connection": "controlplane:github-app:4242"}))
	})
}
