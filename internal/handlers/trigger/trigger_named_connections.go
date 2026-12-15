// Copyright (c) 2025 Reliant Labs

package trigger

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/ghdelegated"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn/namedrefs"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	runtime "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// NamedConnections checks a connection a workflow names for an agent's
// integration tools (the call_llm `connections` argument) before an automation of it is
// enabled. *connections.Resolver satisfies it.
type NamedConnections interface {
	// UsableBy is nil when a run userID owns in orgID ("" for none) could
	// authenticate with ref: the owner's own connection, or one of orgID's
	// that the owner is a live member of; never another org's.
	UsableBy(ctx context.Context, userID, orgID string, ref connections.Ref) error
}

// checkNamedConnections refuses an activation whose workflow names, for an
// agent's integration tools, a connection its runs could not use: missing,
// another user's, another org's (or any org's, for a project in none), or one
// that needs re-auth. The runs belong to userID in the project's org, so that
// is what each connection is held to, by the same rule a call applies
// (connections.Resolver.UsableBy; an org's GitHub App installation must be
// linked to that org).
//
// It checks the names it can resolve now: a literal, or an expression over
// the activation's inputs (its params and the workflow's defaults), on the
// workflow's agent nodes and on the `connections` its workflow nodes pass a
// child (builtin://autopilot-agent's input). A name that depends on an event
// or on a node's output is left to the run, which offers that integration's
// tools only while the named connection is usable and never falls back.
func (s *Service) checkNamedConnections(ctx context.Context, userID, orgID string, wf *pb.Workflow, params map[string]any) error {
	values := runtime.ApplyDefaults(params, wf.GetInputs())
	tainted := taintedInputs(values)
	refs := namedrefs.Collect(wf, values, func(expr string) bool { return referencesTainted(expr, tainted) })
	if len(refs) == 0 {
		return nil
	}
	for _, ref := range refs {
		if err := s.namedConnectionUsable(ctx, userID, orgID, ref); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) namedConnectionUsable(ctx context.Context, userID, orgID string, ref namedrefs.Ref) error {
	where := fmt.Sprintf("node %q names %s connection %q", ref.Node, ref.IntegrationID, ref.ConnectionID)
	if !namedconn.Namable(ref.IntegrationID) {
		return tools.RefuseActivation(where+", but no such integration takes a connection",
			svcerr.InvalidArgument(fmt.Sprintf("%s: no integration %q has agent tools that take a connection (known: %s)",
				where, ref.IntegrationID, strings.Join(namedconn.Integrations(), ", "))))
	}
	if installationID, ok := ghdelegated.ParseOrgAppConnectionID(ref.ConnectionID); ok {
		return s.orgAppNamedUsable(ctx, userID, orgID, installationID, ref.IntegrationID, where)
	}
	if s.deps.NamedConnections == nil {
		// A deployment that wired no checker leaves it to the run, which
		// refuses an unusable named connection call by call.
		return nil
	}
	err := s.deps.NamedConnections.UsableBy(ctx, userID, orgID,
		connections.Ref{ConnectionID: ref.ConnectionID, IntegrationID: ref.IntegrationID})
	if err == nil {
		return nil
	}
	var ce *connections.Error
	if errors.As(err, &ce) {
		switch ce.Code {
		case connections.CodeUnavailable:
			return svcerr.Unavailable(ce.Message)
		case connections.CodeNeedsReauth:
			return tools.RefuseActivation(where+", which needs reconnecting", svcerr.FailedPrecondition(where+": "+ce.Message))
		}
		if ce.Reason != "" {
			return svcerr.WithReason(svcerr.FailedPrecondition(where+": "+ce.Message), ce.Reason)
		}
	}
	// Missing, another user's and another org's all read alike, so an
	// activation cannot probe which connection ids exist.
	scope := "your own or this project's organization's"
	if orgID == "" {
		scope = "your own (this project belongs to no organization, so no organization's connection can be named)"
	}
	return tools.RefuseActivation(where+", which its runs cannot use",
		svcerr.FailedPrecondition(fmt.Sprintf("%s, which this automation's runs cannot use: a named connection must be %s, active, and for %s", where, scope, ref.IntegrationID)))
}

// orgAppNamedUsable holds a named org GitHub App installation to what a call
// will be held to: the runs' org has it linked and not suspended, and the
// owner is a live member of that org.
func (s *Service) orgAppNamedUsable(ctx context.Context, userID, orgID string, installationID int64, integrationID, where string) error {
	if integrationID != ghdelegated.IntegrationID {
		return tools.RefuseActivation(where+", but that is a GitHub App installation",
			svcerr.InvalidArgument(where+": an organization's GitHub App installation authenticates only GitHub"))
	}
	if orgID == "" {
		return tools.RefuseActivation(where+", but this project belongs to no organization",
			svcerr.FailedPrecondition(where+": this project belongs to no organization, so it cannot use an organization's GitHub App"))
	}
	if err := authz.OrgMemberDenial(ctx, userID, orgID); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return svcerr.Unavailable("could not check organization membership; try again")
		}
		return tools.RefuseActivation(where+", but you are not a member of its organization",
			svcerr.PermissionDenied(where+": you are not a member of this project's organization"))
	}
	if s.deps.OrgGitHubApps == nil {
		return tools.RefuseActivation(where+", but this deployment has no organization GitHub Apps",
			svcerr.FailedPrecondition(where+": this deployment has no organization GitHub Apps"))
	}
	insts, err := s.deps.OrgGitHubApps.ListOrgGitHubInstallations(ctx, orgID)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Unavailable("could not read the organization's GitHub App installations; try again"))
	}
	for _, in := range insts {
		if in.InstallationID != installationID {
			continue
		}
		if in.Suspended {
			return tools.RefuseActivation(where+", which is suspended", svcerr.FailedPrecondition(where+": that GitHub App installation is suspended"))
		}
		return nil
	}
	return tools.RefuseActivation(where+", which is not linked to this project's organization",
		svcerr.FailedPrecondition(where+": that GitHub App installation is not linked to this project's organization"))
}
