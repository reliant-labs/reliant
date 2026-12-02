package worktree

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
)

// ListWorktrees lists worktrees for a project. Creation-time initialization is
// stage one; retain compatibility repair for legacy writers and failed inserts
// until bounded catch-up reconciliation has shipped.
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

	// An empty filtered page is not evidence that the project has no worktrees.
	// Repair only an unfiltered first page, checking archived rows as well.
	if len(worktrees) == 0 && offset == 0 && filters.ChatID == nil && !filters.MainOnly {
		existing, err := s.deps.Repo.ListWorktrees(ctx, db.WorktreeFilters{
			ProjectID: &projectID, IncludeArchived: true, Limit: 1,
		})
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to check project worktrees"))
		}
		if len(existing) == 0 {
			project, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID)
			if err != nil {
				return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get project"))
			}
			branch := "main"
			if project.DefaultBranch != nil && *project.DefaultBranch != "" {
				branch = *project.DefaultBranch
			}
			now := time.Now().UTC()
			createErr := s.deps.Repo.CreateWorktree(ctx, &db.Worktree{
				ID: uuid.New().String(), Name: branch, Path: project.Path,
				Branch: branch, BaseBranch: branch, ProjectID: project.ID,
				Status: int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), IsMain: true,
				CreatedAt: now, UpdatedAt: now, LastActive: now,
			})
			// Always re-list with the request's filters, including after a concurrent insert.
			worktrees, err = s.deps.Repo.ListWorktrees(ctx, filters)
			if err != nil {
				return nil, svcerr.WrapOr(err, svcerr.Internal("failed to ensure main worktree"))
			}
			if createErr != nil && len(worktrees) == 0 {
				return nil, svcerr.WrapOr(createErr, svcerr.Internal("failed to ensure main worktree"))
			}
		}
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
