// Copyright (c) 2025 Reliant Labs

package workflowcatalog

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/ghdelegated"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn/namedrefs"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// checkNamedConnections finds the connections a bundle names for its agents'
// integration tools (a call_llm node's `connections`, or the `connections` a
// workflow node passes builtin://autopilot-agent) that it can resolve now,
// literals and expressions over each workflow's input defaults, and holds
// each to what a run of the version will be held to. A run of a published
// version belongs to the app's service account in org, which has no
// connection of its own, so each must be one of org's connections (or org's
// linked GitHub App installation) that userID, the publisher, may use as a
// live member. A name supplied only when a run starts (an input with no
// default) is checked by that run, which offers the tools only while it is
// usable and never falls back.
//
// The refusals are returned as problems (the version is not published);
// an outage is an error.
func (s *service) checkNamedConnections(ctx context.Context, userID, org string, p *Prepared) ([]string, error) {
	var problems []string
	for _, w := range p.Workflows {
		wf, err := wfyaml.ParseWorkflow([]byte(w.YAMLContent))
		if err != nil {
			continue // Prepare refused it already
		}
		for _, ref := range namedrefs.Collect(wf, runtime.ApplyDefaults(nil, wf.GetInputs()), nil) {
			problem, err := s.namedConnectionProblem(ctx, userID, org, ref)
			if err != nil {
				return nil, err
			}
			if problem != "" {
				problems = append(problems, fmt.Sprintf("%s: node %q names %s connection %q, %s",
					w.RelativePath, ref.Node, ref.IntegrationID, ref.ConnectionID, problem))
			}
		}
	}
	return problems, nil
}

func (s *service) namedConnectionProblem(ctx context.Context, userID, org string, ref namedrefs.Ref) (string, error) {
	if !namedconn.Namable(ref.IntegrationID) {
		return "but no such integration takes a connection", nil
	}
	if installationID, ok := ghdelegated.ParseOrgAppConnectionID(ref.ConnectionID); ok {
		return s.orgAppProblem(ctx, userID, org, installationID, ref.IntegrationID)
	}
	if s.deps.OrgConnections == nil {
		// A deployment that wired no checker leaves it to the run.
		return "", nil
	}
	err := s.deps.OrgConnections.OrgConnectionUsable(ctx, userID, org,
		connections.Ref{ConnectionID: ref.ConnectionID, IntegrationID: ref.IntegrationID})
	if err == nil {
		return "", nil
	}
	var ce *connections.Error
	if errors.As(err, &ce) {
		switch ce.Code {
		case connections.CodeUnavailable:
			return "", svcerr.Unavailable(ce.Message)
		case connections.CodeNeedsReauth:
			return "which needs reconnecting", nil
		}
		if ce.Reason != "" {
			return "but " + ce.Message, nil
		}
	}
	// Missing, a person's own and another org's all read alike.
	return "which this organization's runs cannot use: a published workflow may name only an active connection of its own organization", nil
}

// orgAppProblem holds a named org GitHub App installation to what a call
// will be held to: linked to org and not suspended, the publisher a member.
func (s *service) orgAppProblem(ctx context.Context, userID, org string, installationID int64, integrationID string) (string, error) {
	if integrationID != ghdelegated.IntegrationID {
		return "but a GitHub App installation authenticates only GitHub", nil
	}
	if err := authz.OrgMemberDenial(ctx, userID, org); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return "", svcerr.Unavailable("could not check organization membership; try again")
		}
		return "but you are not a member of this organization", nil
	}
	if s.deps.OrgGitHubApps == nil {
		return "but this deployment has no organization GitHub Apps", nil
	}
	insts, err := s.deps.OrgGitHubApps.ListOrgGitHubInstallations(ctx, org)
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Unavailable("could not read the organization's GitHub App installations; try again"))
	}
	for _, in := range insts {
		if in.InstallationID == installationID {
			if in.Suspended {
				return "which is suspended", nil
			}
			return "", nil
		}
	}
	return "which is not linked to this organization", nil
}
