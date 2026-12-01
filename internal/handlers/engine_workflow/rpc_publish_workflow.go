package engine_workflow

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// PublishWorkflow publishes a bundle as the next version of its root workflow
// in the caller's org (workflowcatalog.Service.Publish).
func (s *Service) PublishWorkflow(
	ctx context.Context,
	req *connect.Request[pb.PublishWorkflowRequest],
) (*connect.Response[pb.PublishWorkflowResponse], error) {
	userID, orgID, err := s.admit(ctx, req.Msg)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	res, err := s.deps.Catalog.Publish(ctx, userID, workflowcatalog.PublishRequest{
		OrgID:          orgID,
		Name:           req.Msg.GetName(),
		Bundle:         bundleIn(req.Msg.GetBundle()),
		IdempotencyKey: req.Msg.GetIdempotencyKey(),
		Version:        int(req.Msg.GetVersion()),
		Promote:        req.Msg.GetPromote(),
		Description:    req.Msg.GetDescription(),
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.PublishWorkflowResponse{
		Version: versionOut(res.Version, res.Labels),
		Created: res.Created,
	}), nil
}
