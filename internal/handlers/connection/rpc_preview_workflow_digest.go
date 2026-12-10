package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// PreviewWorkflowDigest shows an administrator the workflow they are about to
// grant: its digest (or why it has none), its definitions and the steps that
// name the connection. Only for a workflow the caller can already read.
func (s *Service) PreviewWorkflowDigest(ctx context.Context, req *connect.Request[reliantv1.PreviewWorkflowDigestRequest]) (*connect.Response[reliantv1.PreviewWorkflowDigestResponse], error) {
	a, err := s.grantCallerFor(ctx, req.Msg.OwnerOrgId, req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	p, err := workflowPrincipalFromProto(req.Msg.GetWorkflow())
	if err != nil {
		return nil, err
	}
	_, pv, err := s.deps.Grants.PreviewWorkflow(ctx, a, req.Msg.GetConnectionId(), p)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
	}
	resp := &reliantv1.PreviewWorkflowDigestResponse{
		DefinitionDigest: pv.Closure.Digest, DigestUnavailableReason: pv.Closure.Reason, DisplayName: pv.Closure.Name,
	}
	for i, d := range pv.Closure.Defs {
		if i == 0 {
			resp.Yaml = d.YAML
		}
		resp.Definitions = append(resp.Definitions, &reliantv1.WorkflowDefinition{
			WorkflowRef: d.Ref, Source: string(d.Source), Path: d.Path, Yaml: d.YAML,
		})
	}
	for _, r := range pv.References {
		resp.References = append(resp.References, &reliantv1.WorkflowConnectionReference{
			WorkflowRef: r.WorkflowRef, NodeId: r.NodeID, NodeKind: r.NodeKind, UrlHosts: r.URLHosts, Line: int32(r.Line),
		})
	}
	return connect.NewResponse(resp), nil
}
