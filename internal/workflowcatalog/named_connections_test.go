// Copyright (c) 2025 Reliant Labs

package workflowcatalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// orgConns is the publish-time rule over a fixed table of "org|connection"
// that are that org's active connections.
type orgConns map[string]bool

func (o orgConns) OrgConnectionUsable(_ context.Context, _, orgID string, ref connections.Ref) error {
	if o[orgID+"|"+ref.ConnectionID] {
		return nil
	}
	return &connections.Error{Code: connections.CodeFailedPrecondition, Message: "no such connection"}
}

type apps map[string][]gitcredentialclient.OrgInstallation

func (a apps) ListOrgGitHubInstallations(_ context.Context, orgID string) ([]gitcredentialclient.OrgInstallation, error) {
	return a[orgID], nil
}

type memberOf map[string]bool // "user@org"

func (m memberOf) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[userID+"@"+orgID], true, nil
}

// reviewBundle is a published workflow whose agent names github connection
// conn (a literal, or the default of an input).
func reviewBundle(conn string) workflowcatalog.Bundle {
	return workflowcatalog.Bundle{Workflows: []workflowcatalog.File{{Path: "review.yaml", Content: []byte(`name: review
inputs:
  github_connection: {type: string, default: "` + conn + `"}
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [fast]}
      tools_config: {preloaded_tools: [github__pr_get]}
      connections:
        github: "{{ inputs.github_connection }}"
`)}}}
}

func newNamedFixture(t *testing.T) workflowcatalog.Service {
	t.Helper()
	env := storetest.New(t)
	svc, err := workflowcatalog.New(workflowcatalog.Deps{
		Workflows:      store.NewPublishedWorkflowExtStore(env.ORM),
		Versions:       store.NewPublishedWorkflowVersionExtStore(env.ORM),
		Labels:         store.NewPublishedWorkflowLabelExtStore(env.ORM),
		Tx:             env.ORM,
		Orgs:           orgOf{userA: orgA, userB: orgB},
		OrgConnections: orgConns{orgA + "|conn_org_a": true, orgB + "|conn_org_b": true},
		OrgGitHubApps:  apps{orgA: {{InstallationID: 4242}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// Publishing checks the connections a bundle names for its agents: its own
// org's are published; another org's, or a missing one, are refused with the
// reason, before anything is stored.
func TestPublishChecksNamedConnections(t *testing.T) {
	svc := newNamedFixture(t)
	ctx := authz.WithMembership(context.Background(), memberOf{userA + "@" + orgA: true})

	if _, err := svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Bundle: reviewBundle("conn_org_a")}); err != nil {
		t.Fatalf("its own org's connection: %v", err)
	}

	for name, conn := range map[string]string{
		"another org's connection":              "conn_org_b",
		"a missing connection":                  "conn_nope",
		"an installation not linked to the org": "controlplane:github-app:9999",
	} {
		_, err := svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Bundle: reviewBundle(conn), Name: "review"})
		if err == nil {
			t.Fatalf("%s: published", name)
		}
		if !svcerr.IsInvalidArgument(err) || !strings.Contains(err.Error(), `names github connection "`+conn+`"`) {
			t.Fatalf("%s: got %v", name, err)
		}
	}

	if _, err := svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Bundle: reviewBundle("controlplane:github-app:4242")}); err != nil {
		t.Fatalf("the org's linked installation: %v", err)
	}

	// A name supplied only at run start is left to the run.
	if _, err := svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Bundle: reviewBundle("")}); err != nil {
		t.Fatalf("no default: %v", err)
	}

	// Validate reports the same refusal as a problem.
	v, err := svc.Validate(ctx, userA, "", "", reviewBundle("conn_org_b"))
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Problems) != 1 || !strings.Contains(v.Problems[0], "conn_org_b") {
		t.Fatalf("problems: %v", v.Problems)
	}
}
