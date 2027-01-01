package sharing

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// savedWorkflowSharingEnded is the refusal of sharing a saved workflow: a
// workflow is shared by committing it to a repository.
const savedWorkflowSharingEnded = "saved workflows are no longer shared; export it and commit the file to .reliant/workflows/ to share it"

// SetWorkflowDraftSharing makes a saved workflow private again. Sharing one
// with its org (ORG) is refused, whoever asks and before the workflow is read;
// one that is still shared is made private by SetChatVisibility's rules.
func (s *Service) SetWorkflowDraftSharing(
	ctx context.Context,
	req *connect.Request[pb.SetWorkflowDraftSharingRequest],
) (*connect.Response[pb.SetWorkflowDraftSharingResponse], error) {
	userID := auth.MustGetUserID(ctx)
	to, err := visibilityFrom(req.Msg.GetVisibility())
	if err != nil {
		return nil, err
	}
	if to == core.VisibilityOrg {
		return nil, svcerr.FailedPrecondition(savedWorkflowSharingEnded)
	}
	ctx = authz.WithViewerReads(ctx)
	workflow, err := s.deps.WorkflowDrafts.GetWorkflowDraft(ctx, req.Msg.GetWorkflowId())
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, svcerr.NotFound("saved workflow")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get saved workflow"))
	}
	change, err := authz.WorkflowShareChange(ctx, userID, workflow, to)
	if err != nil {
		return nil, shareRefusal(ctx, "saved workflow", err)
	}
	changed := false
	if authz.WorkflowVisibility(workflow) != to {
		// ReadCommitted, as SetChatVisibility: the UPDATE's row lock and its
		// re-checked predicate serialize a concurrent share and unshare.
		if changed, err = s.applyShareChange(ctx, change); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to change who can read the saved workflow"))
		}
	}
	resp := &pb.SetWorkflowDraftSharingResponse{Changed: changed}
	// The saved workflow as the caller now reads it; one decision shapes it
	// (authz.ReadWorkflowAccess).
	if after, err := s.deps.WorkflowDrafts.GetWorkflowDraft(ctx, workflow.ID); err == nil {
		if access, denied := authz.ReadWorkflowAccess(ctx, userID, after); denied == nil {
			resp.Workflow = sharedWorkflowDraft(after, access.Viewer())
		}
	}
	return connect.NewResponse(resp), nil
}
