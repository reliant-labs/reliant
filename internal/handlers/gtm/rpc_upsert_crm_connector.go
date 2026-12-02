// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// UpsertCrmConnector creates or replaces a CRM connector. A person's act.
func (s *Service) UpsertCrmConnector(ctx context.Context, req *connect.Request[pb.UpsertCrmConnectorRequest]) (*connect.Response[pb.UpsertCrmConnectorResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	c, err := s.deps.Service.UpsertCrmConnector(ctx, a, gtmsvc.UpsertCrmConnectorInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Name: m.GetName(),
		Kind: enumIn[gtmsvc.CRMConnectorKind](m.GetKind()), ServerOrIntegration: m.GetServerOrIntegration(),
		CRMSystem: m.GetCrmSystem(), MappingJSON: m.GetMappingJson(), InstructionsMD: m.GetInstructionsMd(), Enabled: m.GetEnabled(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpsertCrmConnectorResponse{Connector: crmConnectorOut(c)}), nil
}
