// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A CHAT STARTED ON A PROJECT GROUP.
//
// StartChatRequest.project_group_id starts a chat on a group's projects. The
// group is resolved here, once, for the caller, and the start continues as a
// start on one project with the others attached (attached_project_ids): the
// same path, the same checks (each attached project the caller's, of the
// chat's org, installed on the chat's machine) and the same errors. So the
// chat's projects are a SNAPSHOT of the group when it started: chat_projects
// rows, which a later edit of the group never touches. The chat records the
// group's id (chats.project_group_id) for display only.
//
// The group never widens access: its members are resolved for the caller
// (internal/projectgroups), and only the ones the caller may work in, their
// own, are kept; a project shared with them is left out, as AttachProjectToChat
// would refuse it.

// startOnGroup is msg with its group resolved: project_id the primary (the
// request's when it is a member, else the group's first) and
// attached_project_ids the other members, in group order.
func (s *Service) startOnGroup(ctx context.Context, userID string, msg *reliantv1.StartChatRequest) (*reliantv1.StartChatRequest, error) {
	switch {
	case len(msg.GetAttachedProjectIds()) > 0:
		return nil, svcerr.InvalidArgument("project_group_id and attached_project_ids are two ways to choose a chat's projects; set one")
	case msg.GetChatId() != "":
		return nil, svcerr.InvalidArgument("project_group_id starts a new chat; chat_id must be empty")
	}
	if s.deps.ProjectGroups == nil || s.deps.GroupMembers == nil {
		return nil, svcerr.Unimplemented("starting a chat on a project group is not available here")
	}
	group, err := s.deps.ProjectGroups.GetProjectGroup(ctx, msg.GetProjectGroupId())
	if err != nil && !errors.Is(err, store.ErrProjectGroupNotFound) {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the project group"))
	}
	if group == nil {
		return nil, svcerr.NotFound("project group")
	}
	resolved, err := s.deps.GroupMembers.Resolve(ctx, userID, []*core.ProjectGroup{group})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve the project group"))
	}
	// The same rule as GetProjectGroup: one the caller cannot see is NOT_FOUND.
	if !authz.CanSeeProjectGroup(ctx, userID, group, len(resolved[group.ID]) > 0) {
		return nil, svcerr.NotFound("project group")
	}
	var members []string
	for _, m := range resolved[group.ID] {
		if !m.Viewer {
			members = append(members, m.Project.ID)
		}
	}
	if len(members) == 0 {
		return nil, svcerr.FailedPrecondition("none of this group's projects is yours to work in; add one of your projects to it, or start the chat on a project")
	}
	if len(members) > core.MaxChatProjects+1 {
		return nil, svcerr.ResourceExhausted("a group chat supports at most 11 projects; choose a smaller group")
	}
	primary := members[0]
	for _, id := range members {
		if id == msg.GetProjectId() {
			primary = id
			break
		}
	}
	if msg.GetWorktreeId() != "" && primary != msg.GetProjectId() {
		return nil, svcerr.InvalidArgument("worktree_id is a workspace of project_id, which is not one of the group's projects")
	}
	attached := make([]string, 0, len(members)-1)
	for _, id := range members {
		if id != primary {
			attached = append(attached, id)
		}
	}
	out := proto.Clone(msg).(*reliantv1.StartChatRequest)
	out.ProjectId = primary
	// The group's start IS attached_project_ids' start: the field is
	// deprecated for clients, and the server reuses its path on purpose.
	out.AttachedProjectIds = attached //nolint:staticcheck // SA1019: deprecated for clients only (see above)
	return out, nil
}
