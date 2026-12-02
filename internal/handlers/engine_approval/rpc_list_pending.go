package engine_approval

import (
	"context"
	"encoding/json"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// ListPending lists the approvals and questions the caller's Engine runs in
// the org it acts in are waiting on, oldest first, keyset-paged. An end-user
// session token's list is pinned to the end user it is bound to.
func (s *Service) ListPending(
	ctx context.Context,
	req *connect.Request[pb.ListPendingRequest],
) (*connect.Response[pb.ListPendingResponse], error) {
	userID, orgID, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}
	limit := int(req.Msg.GetPageSize())
	switch {
	case limit <= 0:
		limit = defaultPageSize
	case limit > maxPageSize:
		limit = maxPageSize
	}
	f := store.EnginePendingFilters{
		UserID:  userID,
		OrgID:   orgID,
		EndUser: req.Msg.EndUser,
		RunID:   req.Msg.RunId,
		Limit:   limit,
	}
	// An end-user session token lists only its own end user's items,
	// whatever end_user the request names.
	if bound, ok := auth.EndUserID(ctx); ok {
		f.EndUserID = &bound
	}
	if tok := req.Msg.GetPageToken(); tok != "" {
		cursor, ok := decodePageToken(tok)
		if !ok {
			return nil, svcerr.InvalidArgument("invalid page_token")
		}
		f.After = cursor
	}
	items, more, err := s.deps.Pending.ListEnginePending(ctx, f)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list pending approvals and questions"))
	}
	resp := &pb.ListPendingResponse{Items: make([]*pb.PendingItem, 0, len(items))}
	for _, it := range items {
		resp.Items = append(resp.Items, pendingToProto(it))
	}
	if more && len(items) > 0 {
		last := items[len(items)-1]
		resp.NextPageToken = encodePageToken(store.EnginePendingCursor{CreatedAt: last.CreatedAt, ID: last.ID})
	}
	return connect.NewResponse(resp), nil
}

func pendingToProto(it store.EnginePendingItem) *pb.PendingItem {
	if it.Kind == store.EnginePendingQuestion {
		q := &pb.PendingQuestion{
			QuestionId: it.ID,
			RunId:      it.RunID,
			EndUser:    it.EndUser,
			NodeId:     it.StepID,
			Async:      it.Async,
			CreateTime: timestamppb.New(it.CreatedAt),
		}
		if it.QuestionMetadata != nil {
			var m map[string]any
			if json.Unmarshal([]byte(*it.QuestionMetadata), &m) == nil {
				if st, err := structpb.NewStruct(m); err == nil {
					q.Details = st
				}
			}
		}
		return &pb.PendingItem{Item: &pb.PendingItem_Question{Question: q}}
	}
	a := &pb.PendingApproval{
		ApprovalId: it.ID,
		RunId:      it.RunID,
		EndUser:    it.EndUser,
		Title:      it.Title,
		Kind:       approvalKind(it.ApprovalType),
		Decider:    pb.Decider_DECIDER_END_USER,
		BatchId:    it.BatchID,
		CreateTime: timestamppb.New(it.CreatedAt),
	}
	if it.ApprovalDecider == db.ApprovalDeciderOrgMember {
		a.Decider = pb.Decider_DECIDER_ORG_MEMBER
	}
	return &pb.PendingItem{Item: &pb.PendingItem_Approval{Approval: a}}
}

func approvalKind(t int32) pb.ApprovalKind {
	switch reliantv1.ApprovalType(t) {
	case reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP:
		return pb.ApprovalKind_APPROVAL_KIND_WORKFLOW_STEP
	case reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL:
		return pb.ApprovalKind_APPROVAL_KIND_TOOL_CALL
	}
	return pb.ApprovalKind_APPROVAL_KIND_UNSPECIFIED
}
