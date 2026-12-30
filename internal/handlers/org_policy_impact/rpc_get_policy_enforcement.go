package org_policy_impact

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// sectionPoints is where each policy section reliant applies is applied, in
// the document's order. PointProviders applies three of them (orgpolicy
// providers.go).
var sectionPoints = []struct {
	section string
	point   orgpolicy.Point
}{
	{"models", orgpolicy.PointProviders},
	{"providers", orgpolicy.PointProviders},
	{"automations", orgpolicy.PointProviders},
	{"integrations", orgpolicy.PointIntegrations},
	{"mcp", orgpolicy.PointMCP},
	{"approvals", orgpolicy.PointApprovals},
	{"machines", orgpolicy.PointMachines},
}

// GetPolicyEnforcement answers from this process's platform switches. Every
// server role reads the same org_policy_enforcement config, so the API
// server's are the worker's, where most of the points are.
func (s *Service) GetPolicyEnforcement(
	ctx context.Context,
	_ *connect.Request[pb.GetPolicyEnforcementRequest],
) (*connect.Response[pb.GetPolicyEnforcementResponse], error) {
	if userID, ok := auth.GetUserIDFromContext(ctx); !ok || userID == "" {
		return nil, svcerr.Wrap(svcerr.Unauthenticated("user ID not found in context"))
	}
	out := &pb.GetPolicyEnforcementResponse{}
	for _, sp := range sectionPoints {
		out.Sections = append(out.Sections, &pb.PolicySectionEnforcement{
			Section: sp.section, Level: levelPB(orgpolicy.EnforcementOf(sp.point)),
		})
	}
	return connect.NewResponse(out), nil
}

func levelPB(e orgpolicy.Enforcement) pb.PolicyEnforcementLevel {
	switch e {
	case orgpolicy.EnforcementEnforce:
		return pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_ENFORCE
	case orgpolicy.EnforcementOff:
		return pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_OFF
	}
	return pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_AUDIT
}
