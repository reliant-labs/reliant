// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// groupStartEnv is newStartDaemonEnv with the project group deps wired, three
// more of test-user's projects installed on one machine beside the primary,
// and a private group of all four.
type groupStartEnv struct {
	*startDaemonEnv
	machine string
	// a, b and c are the group's other members, in group order after the
	// env's primary project (e.projectID): the group is [b, e.projectID, a, c].
	a, b, c string
	group   *core.ProjectGroup
}

func newGroupStartEnv(t *testing.T) *groupStartEnv {
	t.Helper()
	e := newStartDaemonEnv(t)
	o := e.repo.ORM()
	e.svc.deps.ProjectGroups = store.NewProjectGroupExtStore(o)
	e.svc.deps.GroupMembers = projectgroups.Resolver{ByID: store.NewProjectExtStore(o), Tagged: store.NewShareEventExtStore(o)}
	g := &groupStartEnv{startDaemonEnv: e, machine: e.daemon(t, "test-user")}
	require.NoError(t, rowreads.Of(e.repo).UpsertProjectDaemon(e.ctx, e.projectID, g.machine, "/work/primary", nil))
	install := func() string {
		id, _ := newInvariantTestProject(t, e.ctx, e.repo, true)
		require.NoError(t, rowreads.Of(e.repo).UpsertProjectDaemon(e.ctx, id, g.machine, "/work/"+id, nil))
		return id
	}
	g.a, g.b, g.c = install(), install(), install()
	g.group = &core.ProjectGroup{
		ID: uuid.NewString(), CreatedBy: "test-user", Name: "Platform",
		Visibility: core.ProjectGroupPrivate, Membership: core.ProjectGroupExplicit,
		MemberIDs: []string{g.b, e.projectID, g.a, g.c},
	}
	require.NoError(t, store.InsertProjectGroup(e.ctx, o, g.group))
	return g
}

func (g *groupStartEnv) startOnGroup(t *testing.T, mutate func(*reliantv1.StartChatRequest)) (*connect.Response[reliantv1.StartChatResponse], error) {
	t.Helper()
	return g.start(t, func(r *reliantv1.StartChatRequest) {
		r.DaemonId = ptr.Of(g.machine)
		r.ProjectGroupId = ptr.Of(g.group.ID)
		if mutate != nil {
			mutate(r)
		}
	})
}

// attachedIDs is the chat's attached projects, oldest first.
func (g *groupStartEnv) attachedIDs(t *testing.T, chatID string) []string {
	t.Helper()
	rows, err := store.ListChatProjectsForChat(g.ctx, g.repo.ORM(), chatID)
	require.NoError(t, err)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.ProjectID)
	}
	return out
}

func TestStartChatOnGroupPicksThePrimary(t *testing.T) {
	g := newGroupStartEnv(t)

	t.Run("the request's project when it is a member", func(t *testing.T) {
		resp, err := g.startOnGroup(t, func(r *reliantv1.StartChatRequest) { r.ProjectId = g.a })
		require.NoError(t, err)
		chat := resp.Msg.GetChat()
		assert.Equal(t, g.a, chat.GetProjectId())
		assert.Equal(t, g.group.ID, chat.GetProjectGroupId())
		assert.ElementsMatch(t, []string{g.b, g.projectID, g.c}, g.attachedIDs(t, chat.GetId()))
	})

	t.Run("else the group's first", func(t *testing.T) {
		outside, _ := newInvariantTestProject(t, g.ctx, g.repo, true)
		resp, err := g.startOnGroup(t, func(r *reliantv1.StartChatRequest) { r.ProjectId = outside })
		require.NoError(t, err)
		assert.Equal(t, g.b, resp.Msg.GetChat().GetProjectId(), "a project_id outside the group does not join it")
		assert.ElementsMatch(t, []string{g.projectID, g.a, g.c}, g.attachedIDs(t, resp.Msg.GetChat().GetId()))

		resp, err = g.startOnGroup(t, func(r *reliantv1.StartChatRequest) { r.ProjectId = "" })
		require.NoError(t, err)
		assert.Equal(t, g.b, resp.Msg.GetChat().GetProjectId())
	})
}

// The chat's projects are the group's when it started: a later edit of the
// group never changes them.
func TestStartChatOnGroupSnapshotsTheMembers(t *testing.T) {
	g := newGroupStartEnv(t)
	resp, err := g.startOnGroup(t, nil)
	require.NoError(t, err)
	chatID := resp.Msg.GetChat().GetId()
	require.Equal(t, g.projectID, resp.Msg.GetChat().GetProjectId())
	before := g.attachedIDs(t, chatID)
	assert.ElementsMatch(t, []string{g.b, g.a, g.c}, before)

	added, _ := newInvariantTestProject(t, g.ctx, g.repo, true)
	g.group.MemberIDs = []string{g.projectID, added}
	require.NoError(t, store.ReplaceProjectGroup(g.ctx, g.repo.ORM(), g.group))
	assert.Equal(t, before, g.attachedIDs(t, chatID), "editing the group does not touch the chat")

	require.NoError(t, store.RemoveProjectGroup(g.ctx, g.repo.ORM(), g.group.ID))
	assert.Equal(t, before, g.attachedIDs(t, chatID), "nor does deleting it")
	chat, err := store.GetChat(g.ctx, g.repo.ORM(), chatID)
	require.NoError(t, err)
	require.NotNil(t, chat.ProjectGroupID)
	assert.Equal(t, g.group.ID, *chat.ProjectGroupID, "the chat still names the group it was started on")
}

func TestStartChatOnGroupCapacity(t *testing.T) {
	g := newGroupStartEnv(t)
	for len(g.group.MemberIDs) < core.MaxChatProjects+2 {
		id, _ := newInvariantTestProject(t, g.ctx, g.repo, true)
		g.group.MemberIDs = append(g.group.MemberIDs, id)
	}
	require.NoError(t, store.ReplaceProjectGroup(g.ctx, g.repo.ORM(), g.group))
	_, err := g.startOnGroup(t, nil)
	require.Error(t, err)
	assert.Equal(t, connect.CodeResourceExhausted, svcerr.Code(err))
	assert.Contains(t, err.Error(), "at most 11 projects")
	assert.Empty(t, g.temporal.inputs, "an oversized group launches nothing")
}

func TestStartChatOnGroupRefusals(t *testing.T) {
	g := newGroupStartEnv(t)
	for name, tc := range map[string]struct {
		mutate func(*reliantv1.StartChatRequest)
		want   connect.Code
	}{
		"with attached_project_ids": {func(r *reliantv1.StartChatRequest) { r.AttachedProjectIds = []string{g.a} }, connect.CodeInvalidArgument},
		"on an existing chat":       {func(r *reliantv1.StartChatRequest) { r.ChatId = ptr.Of(uuid.NewString()) }, connect.CodeInvalidArgument},
		"a group that is not there": {func(r *reliantv1.StartChatRequest) { r.ProjectGroupId = ptr.Of(uuid.NewString()) }, connect.CodeNotFound},
		"a worktree of a non-member": {func(r *reliantv1.StartChatRequest) {
			r.ProjectId = "not-a-member"
			r.WorktreeId = ptr.Of(uuid.NewString())
		}, connect.CodeInvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := g.startOnGroup(t, tc.mutate)
			require.Error(t, err)
			assert.Equal(t, tc.want, svcerr.Code(err))
		})
	}
	assert.Empty(t, g.temporal.inputs, "a refused start launches nothing")

	t.Run("another user's private group reads as not found", func(t *testing.T) {
		other := &core.ProjectGroup{
			ID: uuid.NewString(), CreatedBy: "someone-else", Name: "Theirs",
			Visibility: core.ProjectGroupPrivate, Membership: core.ProjectGroupExplicit,
			MemberIDs: []string{g.projectID},
		}
		require.NoError(t, store.InsertProjectGroup(g.ctx, g.repo.ORM(), other))
		_, err := g.startOnGroup(t, func(r *reliantv1.StartChatRequest) { r.ProjectGroupId = ptr.Of(other.ID) })
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	})
}

// A group's project shared with the caller is one they may read, never one
// they may work in: a start on a group of only such projects is refused, and
// another org's member does not see the group at all.
func TestStartChatOnGroupNeverWorksInASharedProject(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	o := repo.ORM()
	svc := &Service{deps: Deps{
		Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo),
		ProjectGroups: store.NewProjectGroupExtStore(o),
		GroupMembers:  projectgroups.Resolver{ByID: store.NewProjectExtStore(o), Tagged: store.NewShareEventExtStore(o)},
	}}
	org := viewertest.OrgID
	group := &core.ProjectGroup{
		ID: uuid.NewString(), OrgID: &org, CreatedBy: f.AdminID, Name: "Shared",
		Visibility: core.ProjectGroupOrg, Membership: core.ProjectGroupExplicit,
		MemberIDs: []string{f.ProjectID},
	}
	require.NoError(t, store.InsertProjectGroup(context.Background(), o, group))
	start := func(ctx context.Context) error {
		_, err := svc.StartChat(ctx, connect.NewRequest(&reliantv1.StartChatRequest{
			ProjectGroupId: ptr.Of(group.ID),
			Messages:       []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: "hi"}},
		}))
		return err
	}
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(start(f.Viewer)))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(start(f.Outsider)))
}
