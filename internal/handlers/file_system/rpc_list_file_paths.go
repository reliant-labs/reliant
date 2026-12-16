// Copyright (c) 2025 Reliant Labs
package file_system

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemonerr"
	"github.com/reliant-labs/reliant/internal/errreason"
)

// listFilesCommand is the daemon command ListFilePaths sends (daemonruntime's
// cmd_fs_list_files.go).
const listFilesCommand = "fs.list_files"

// ListFilePaths lists the workspace's files as one flat list of
// workspace-relative paths, optionally only the best matches of a query: the
// quick file open's candidates (filetree.WalkFiles says what is listed).
//
// Scope and access are GetFileTree's: the same machine and root
// (resolveScope), the same callers. The daemon command is new, so a daemon
// that predates it answers with the registry's "update it" refusal, reported
// as FailedPrecondition with errreason.FileListUnsupported; the web then
// falls back to GetFileTree.
func (s *Service) ListFilePaths(
	ctx context.Context,
	req *connect.Request[pb.ListFilePathsRequest],
) (*connect.Response[pb.ListFilePathsResponse], error) {
	userID, err := s.getUserID(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := s.resolveScope(ctx, userID, req.Msg.ProjectId, req.Msg.WorktreeId, req.Msg.ChatId)
	if err != nil {
		return nil, err
	}
	root, err := scope.resolve("")
	if err != nil {
		return nil, err
	}

	cmdReq := map[string]any{
		"path":        root,
		"viewer_root": scope.basePath,
		"query":       req.Msg.GetQuery(),
		"limit":       req.Msg.GetLimit(),
	}
	var resp struct {
		Paths     []string `json:"paths"`
		Truncated bool     `json:"truncated"`
	}
	if err := s.sendCommand(ctx, userID, scope.target, listFilesCommand, cmdReq, &resp, fsScanTimeoutMs); err != nil {
		if daemonerr.IsOutdated(err) {
			return nil, svcerr.WithReason(svcerr.WithCause(svcerr.FailedPrecondition(
				"this machine's Reliant is too old to list the project's files: update it"), err),
				errreason.FileListUnsupported)
		}
		if missing := s.checkoutMissingError(ctx, userID, req.Msg.ProjectId, req.Msg.WorktreeId, scope, root, err); missing != nil {
			return nil, missing
		}
		return nil, err
	}

	paths := resp.Paths
	if paths == nil {
		paths = []string{}
	}
	return connect.NewResponse(&pb.ListFilePathsResponse{
		Paths:     paths,
		Truncated: resp.Truncated,
	}), nil
}
