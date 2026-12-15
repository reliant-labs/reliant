package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	defaultPageSize = 50
	maxPageSize     = 200
)

// ListRuns lists the runs the caller started through Engine in the org it
// acts in (engine_runs), newest first, keyset-paged.
func (s *Service) ListRuns(
	ctx context.Context,
	req *connect.Request[pb.ListRunsRequest],
) (*connect.Response[pb.ListRunsResponse], error) {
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
	f := store.EngineRunFilters{
		UserID:    userID,
		OrgID:     orgID,
		EndUser:   req.Msg.EndUser,
		Workflows: req.Msg.GetWorkflow(),
		Metadata:  req.Msg.GetMetadata(),
		Limit:     limit,
	}
	// An end-user session token lists only its own end user's runs: the
	// list is pinned to the principal it is bound to, whatever end_user the
	// request names.
	if bound, ok := auth.EndUserID(ctx); ok {
		f.EndUserID = &bound
	}
	for _, st := range req.Msg.GetStatus() {
		ss, ok := protoStatusToStore[st]
		if !ok {
			return nil, svcerr.InvalidArgument("status must be a defined RunStatus other than UNSPECIFIED")
		}
		f.Statuses = append(f.Statuses, ss)
	}
	if tok := req.Msg.GetPageToken(); tok != "" {
		cursor, ok := decodePageToken(tok)
		if !ok {
			return nil, svcerr.InvalidArgument("invalid page_token")
		}
		f.After = cursor
	}

	rows, more, err := s.deps.Records.ListEngineRuns(ctx, f)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list runs"))
	}
	resp := &pb.ListRunsResponse{Runs: make([]*pb.Run, 0, len(rows))}
	for _, r := range rows {
		resp.Runs = append(resp.Runs, runFromView(r))
	}
	if more && len(rows) > 0 {
		last := rows[len(rows)-1]
		resp.NextPageToken = encodePageToken(store.EngineRunCursor{CreatedAt: last.CreatedAt, RunID: last.RunID})
	}
	return connect.NewResponse(resp), nil
}
