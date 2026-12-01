package worktree

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

// ListWorktrees lists worktrees for a project. It is a read
// (NO_SIDE_EFFECTS): the project's main worktree is created with the project
// (store.EnsureMainWorktree), not here.
func (s *Service) ListWorktrees(
	ctx context.Context,
	req *connect.Request[reliantv1.ListWorktreesRequest],
) (*connect.Response[reliantv1.ListWorktreesResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.ProjectId == "" {
		return nil, svcerr.InvalidArgument("project_id is required")
	}

	// Check project permission
	if err := s.projectBelongsToUser(ctx, req.Msg.ProjectId, userID); err != nil {
		return nil, err
	}

	projectID := req.Msg.ProjectId
	pageSize := defaultListWorktreesPageSize
	if req.Msg.Limit > 0 {
		pageSize = int(req.Msg.Limit)
	}
	offset, err := decodeWorktreePageToken(req.Msg.GetPageToken())
	if err != nil {
		return nil, svcerr.InvalidArgument("invalid page_token")
	}
	filters := db.WorktreeFilters{
		ProjectID: &projectID,
		MainOnly:  req.Msg.GetMainOnly(),
		// One extra row tells us whether another page follows.
		Limit:  pageSize + 1,
		Offset: offset,
	}

	if req.Msg.ChatId != nil && *req.Msg.ChatId != "" {
		filters.ChatID = req.Msg.ChatId
	}

	worktrees, err := s.deps.Repo.ListWorktrees(ctx, filters)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list worktrees"))
	}

	nextPageToken := ""
	if len(worktrees) > pageSize {
		worktrees = worktrees[:pageSize]
		nextPageToken = encodeWorktreePageToken(offset + pageSize)
	}

	protoWorktrees := make([]*reliantv1.Worktree, len(worktrees))
	for i, w := range worktrees {
		protoWorktrees[i] = worktreeToProto(w)
	}

	return connect.NewResponse(&reliantv1.ListWorktreesResponse{
		Worktrees:     protoWorktrees,
		Total:         int32(len(protoWorktrees)),
		NextPageToken: nextPageToken,
	}), nil
}
