package project

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ListProjectDaemons returns every project_daemons row across all the
// caller's projects. The picker uses this to tell users *which* daemon hosts
// a project instead of just "another one", and a group chat's start to know
// which members it must clone onto the chat's machine first.
//
// EVERY project, in every org: the list is read in one snapshot, so activity
// changes cannot move projects past an offset. It once read the 100 most recently
// active projects, so a project of a user with more was missing from the answer, and
// read as one with no checkout recorded anywhere. A group chat then skipped
// cloning it, and the start failed with "<project> isn't set up on <machine>
// yet" (2026-12-14, "landing" on ovh-build-1).
func (s *Service) ListProjectDaemons(
	ctx context.Context,
	_ *connect.Request[reliantv1.ListProjectDaemonsRequest],
) (*connect.Response[reliantv1.ListProjectDaemonsResponse], error) {
	userID := auth.MustGetUserID(ctx)

	projects, err := s.deps.Repo.ListProjects(ctx, db.ProjectFilters{UserID: userID, All: true})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list project_daemons"))
	}
	// Checkouts of a project the caller may no longer read (an org they
	// left, a credential's other org) are not listed.
	projects = authz.Visible(ctx, userID, projects, authz.CanReadProject)

	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	// Their checkouts in one read: the list is polled while a clone lands.
	rows, err := s.deps.Repo.ListProjectDaemonsForProjects(ctx, ids)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list project_daemons"))
	}
	out := make([]*reliantv1.ProjectDaemon, 0, len(rows))
	names := s.newMachineNames()
	for _, pd := range rows {
		out = append(out, names.proto(ctx, pd))
	}
	// The nested repositories being set up with each checkout, in one read.
	// Best-effort: without them a client still has each checkout's state.
	nested, err := s.deps.Installs.ListProjectDaemonReposForProjects(ctx, ids)
	if err != nil {
		logging.WarnContext(ctx, "ListProjectDaemons: could not read the nested repositories being set up", "error", err)
	}
	attachNestedRepos(out, nested)

	return connect.NewResponse(&reliantv1.ListProjectDaemonsResponse{
		ProjectDaemons: out,
	}), nil
}
