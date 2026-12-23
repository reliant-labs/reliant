package project_group

import (
	"context"
	"database/sql"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// visibility reads a project's stored visibility: "org", or "" while private.
func (e *groupEnv) visibility(t *testing.T, projectID string) string {
	t.Helper()
	var v sql.NullString
	require.NoError(t, e.f.Repo.ORM().Bun().NewRaw(`SELECT visibility FROM projects WHERE id = ?`, projectID).
		Scan(context.Background(), &v))
	return v.String
}

func (e *groupEnv) shareEvents(t *testing.T, projectID string) []*core.ShareEvent {
	t.Helper()
	events, err := store.ListShareEvents(context.Background(), e.f.Repo.ORM(), core.ShareKindProject, projectID)
	require.NoError(t, err)
	return events
}

func (e *groupEnv) update(ctx context.Context, req *pb.UpdateProjectGroupRequest) (*pb.UpdateProjectGroupResponse, error) {
	resp, err := e.svc.UpdateProjectGroup(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// The owner's case: an org group whose projects are all private looks empty
// to a teammate (and says it lists projects they cannot read); its editor,
// who owns them, shares them through the group in one call, recorded as
// SetProjectVisibility records a share, and the teammate then sees them.
func TestProjectGroupSharesItsOwnersProjects(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	b := e.project(t, f.AdminID, "b")
	c := e.project(t, f.AdminID, "c")

	g, err := e.create(f.Admin, explicit("Reliant Labs", orgWide, a, b, c))
	require.NoError(t, err)
	assert.False(t, g.GetShareAddedProjects(), "off unless asked for")
	assert.False(t, g.GetHasUnreadableMembers(), "its editor reads every member")

	before := e.list(t, f.Viewer)[g.GetId()]
	require.NotNil(t, before)
	assert.Empty(t, before.GetMemberProjectIds())
	assert.True(t, before.GetHasUnreadableMembers(), "a teammate is told the group lists projects not shared with them")

	// The already-shared group: share two of the three, unticked c stays private.
	resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{a, b}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{a, b}, resp.GetSharedProjectIds())
	assert.Equal(t, "org", e.visibility(t, a))
	assert.Equal(t, "org", e.visibility(t, b))
	assert.Empty(t, e.visibility(t, c))

	for _, id := range []string{a, b} {
		events := e.shareEvents(t, id)
		require.Len(t, events, 1)
		assert.Equal(t, core.ShareActionShare, events[0].Action)
		assert.Equal(t, f.AdminID, events[0].ActorUserID)
		assert.Equal(t, f.AdminID, events[0].OwnerUserID)
		assert.Equal(t, viewertest.OrgID, events[0].OrgID)
	}
	assert.Empty(t, e.shareEvents(t, c))
	// The org's feed tells every teammate's open app, as a share by
	// SetProjectVisibility does (the org_feed_projects trigger).
	updates, err := store.OrgUpdatesSince(context.Background(), f.Repo.ORM(), viewertest.OrgID, 0, 100)
	require.NoError(t, err)
	fed := map[string]bool{}
	for _, u := range updates {
		fed[u.ResourceID] = true
	}
	assert.True(t, fed[a] && fed[b], "each share reaches the org feed")
	assert.False(t, fed[c])

	after := e.list(t, f.Viewer)[g.GetId()]
	require.NotNil(t, after)
	assert.Equal(t, []string{a, b}, after.GetMemberProjectIds(), "the teammate's list shows the shared members, in group order")
	assert.True(t, after.GetHasUnreadableMembers(), "c is still private")
	got, err := e.get(f.Viewer, g.GetId())
	require.NoError(t, err)
	require.Len(t, got.Members, 2)
	assert.True(t, got.Members[0].GetViewerAccess())

	// Asking again changes nothing and records nothing.
	again, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{a}})
	require.NoError(t, err)
	assert.Empty(t, again.GetSharedProjectIds())
	assert.Len(t, e.shareEvents(t, a), 1)
}

// A new org group shares the projects asked for in the transaction that
// creates it; a private group shares nothing.
func TestProjectGroupCreateShares(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	b := e.project(t, f.AdminID, "b")

	req := explicit("Team", orgWide, a, b)
	req.ShareProjectIds = []string{a}
	resp, err := e.svc.CreateProjectGroup(f.Admin, connect.NewRequest(req))
	require.NoError(t, err)
	assert.Equal(t, []string{a}, resp.Msg.GetSharedProjectIds())
	assert.Equal(t, "org", e.visibility(t, a))
	assert.Empty(t, e.visibility(t, b))

	mine := explicit("Mine", private, b)
	mine.ShareProjectIds = []string{b}
	_, err = e.create(f.Admin, mine)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a private group shares nothing")
	assert.Empty(t, e.visibility(t, b))

	notMember := explicit("Other", orgWide, a)
	notMember.ShareProjectIds = []string{b}
	_, err = e.create(f.Admin, notMember)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "only a member is shared")
	assert.Empty(t, e.visibility(t, b))
	_, found := e.list(t, f.Admin)[resp.Msg.GetGroup().GetId()]
	assert.True(t, found)
}

// Only a project's owner shares it: a project the editor cannot read is
// NOT_FOUND and the whole edit is refused; another person's project the
// group lists is never shared, however it was added.
func TestProjectGroupNeverSharesAnotherPersonsProject(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	ownerPrivate := e.project(t, f.OwnerID, "owner-private")
	adminOwn := e.project(t, f.AdminID, "admin-own")
	added := e.project(t, f.AdminID, "admin-added")

	org := viewertest.OrgID
	stored := &core.ProjectGroup{
		ID: uuid.NewString(), OrgID: &org, CreatedBy: f.AdminID, Name: "Org",
		Visibility: core.ProjectGroupOrg, Membership: core.ProjectGroupExplicit,
		MemberIDs: []string{ownerPrivate, adminOwn}, ShareAddedProjects: true,
	}
	require.NoError(t, store.InsertProjectGroup(context.Background(), f.Repo.ORM(), stored))

	// The admin cannot read the owner's private project: asking to share it is
	// NOT_FOUND, and the members change in the same request is rolled back.
	_, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{
		GroupId:         stored.ID,
		Members:         &pb.ProjectGroupMembers{ProjectIds: []string{adminOwn, added}},
		ShareProjectIds: []string{ownerPrivate},
	})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.Empty(t, e.visibility(t, ownerPrivate))
	assert.Empty(t, e.visibility(t, added), "nothing of a refused edit lands")
	row, err := store.GetProjectGroup(context.Background(), f.Repo.ORM(), stored.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{ownerPrivate, adminOwn}, row.MemberIDs)

	// The editor's view says the group lists a project only its owner can share.
	got, err := e.get(f.Admin, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{adminOwn}, got.Group.GetMemberProjectIds())
	assert.True(t, got.Group.GetHasUnreadableMembers())

	// With share_added_projects on, the admin's own added project is shared,
	// the owner's project the group keeps is not.
	resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{
		GroupId: stored.ID, Members: &pb.ProjectGroupMembers{ProjectIds: []string{adminOwn, added}},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{added}, resp.GetSharedProjectIds())
	assert.Equal(t, "org", e.visibility(t, added))
	assert.Empty(t, e.visibility(t, ownerPrivate))
	assert.Empty(t, e.visibility(t, adminOwn), "a member already in the group is not 'added'")
	assert.Empty(t, e.shareEvents(t, ownerPrivate))

	// The owner, made an admin, adding the admin's project to their own org
	// group with the flag on, shares nothing of the admin's.
	ownerAdmin := f.ContextWith(f.OwnerID, groupAdmin{f.Membership})
	other := e.project(t, f.AdminID, "admin-other")
	theirs, err := e.create(ownerAdmin, explicit("Owner's", orgWide, ownerPrivate))
	require.NoError(t, err)
	_, err = e.update(ownerAdmin, &pb.UpdateProjectGroupRequest{GroupId: theirs.GetId(), ShareAddedProjects: ptr.Of(true)})
	require.NoError(t, err)
	_, err = e.update(ownerAdmin, &pb.UpdateProjectGroupRequest{
		GroupId: theirs.GetId(), Members: &pb.ProjectGroupMembers{ProjectIds: []string{ownerPrivate, other}},
	})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "the admin's private project is not the owner's to list")
	assert.Empty(t, e.visibility(t, other))
}

// Sharing is a person's act: an agent's CLI login (a machine credential) is
// refused, and nothing is shared.
func TestProjectGroupShareRefusesAMachineCredential(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	g, err := e.create(f.Admin, explicit("Team", orgWide, a))
	require.NoError(t, err)

	agent := f.ContextAs(f.AdminID, auth.CredentialAccessToken)
	_, err = e.update(agent, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{a}})
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	assert.Empty(t, e.visibility(t, a))
	assert.Empty(t, e.shareEvents(t, a))
}

// share_added_projects is off by default; on, it shares the editor's own
// projects as they are added; off again, it makes nothing private.
func TestProjectGroupShareAddedProjects(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	b := e.project(t, f.AdminID, "b")
	c := e.project(t, f.AdminID, "c")

	g, err := e.create(f.Admin, explicit("Team", orgWide, a))
	require.NoError(t, err)
	row, err := store.GetProjectGroup(context.Background(), f.Repo.ORM(), g.GetId())
	require.NoError(t, err)
	assert.False(t, row.ShareAddedProjects, "stored off by default")

	// Off: adding b shares nothing.
	resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Members: &pb.ProjectGroupMembers{ProjectIds: []string{a, b}}})
	require.NoError(t, err)
	assert.Empty(t, resp.GetSharedProjectIds())
	assert.Empty(t, e.visibility(t, b))

	// On, in the same request that adds c: c is shared, a and b (already
	// members) are not.
	resp, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true),
		Members: &pb.ProjectGroupMembers{ProjectIds: []string{a, b, c}},
	})
	require.NoError(t, err)
	assert.True(t, resp.GetGroup().GetShareAddedProjects())
	assert.Equal(t, []string{c}, resp.GetSharedProjectIds())
	assert.Equal(t, "org", e.visibility(t, c))
	assert.Empty(t, e.visibility(t, a))

	// Off again: nothing is made private.
	resp, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareAddedProjects: ptr.Of(false)})
	require.NoError(t, err)
	assert.False(t, resp.GetGroup().GetShareAddedProjects())
	assert.Equal(t, "org", e.visibility(t, c))

	// Making the group private clears it.
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true)})
	require.NoError(t, err)
	resp, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Visibility: ptr.Of(private)})
	require.NoError(t, err)
	assert.False(t, resp.GetGroup().GetShareAddedProjects())

	// A private group cannot turn it on.
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true)})
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}

// pauseAfterGroupReplace lets another transaction move a validated member
// before the automatic-share read, without replacing any of the real stores.
type pauseAfterGroupReplace struct {
	Groups
	entered chan struct{}
	resume  chan struct{}
}

func (p pauseAfterGroupReplace) ReplaceProjectGroup(ctx context.Context, g *core.ProjectGroup) error {
	if err := p.Groups.ReplaceProjectGroup(ctx, g); err != nil {
		return err
	}
	close(p.entered)
	select {
	case <-p.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type twoOrgGroupAdmin struct{ groupAdmin }

func (twoOrgGroupAdmin) IsMember(context.Context, string, string) (bool, bool, error) {
	return true, true, nil
}

func TestProjectGroupNeverAutoSharesAProjectMovedAfterValidation(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	moved := e.project(t, f.AdminID, "moving")
	stays := e.project(t, f.AdminID, "staying")
	g, err := e.create(f.Admin, explicit("Team", orgWide))
	require.NoError(t, err)

	paused := pauseAfterGroupReplace{
		Groups: e.svc.deps.Groups, entered: make(chan struct{}), resume: make(chan struct{}),
	}
	updating := *e.svc
	updating.deps.Groups = paused
	ctx, cancel := context.WithCancel(f.ContextWith(f.AdminID, twoOrgGroupAdmin{groupAdmin{f.Membership}}))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		resp, err := updating.UpdateProjectGroup(ctx, connect.NewRequest(&pb.UpdateProjectGroupRequest{
			GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true),
			Members: &pb.ProjectGroupMembers{ProjectIds: []string{moved, stays}},
		}))
		if err == nil {
			assert.Equal(t, []string{stays}, resp.Msg.GetSharedProjectIds())
		}
		done <- err
	}()
	testkit.Receive(t, "members validated before automatic sharing", paused.entered)
	_, err = f.Repo.ORM().Bun().NewRaw(`UPDATE projects SET org_id = ? WHERE id = ?`, viewertest.OtherOrgID, moved).
		Exec(context.Background())
	require.NoError(t, err)
	close(paused.resume)
	require.NoError(t, testkit.Receive(t, "group update completes", done))

	// Membership in both orgs leaves the owner able to share the moved row;
	// it is the group's original org boundary that must prevent that share.
	readable, err := e.svc.deps.Members.Readable(ctx, f.AdminID, []string{moved})
	require.NoError(t, err)
	require.Contains(t, readable, moved)
	p := readable[moved].Project
	assert.Equal(t, viewertest.OtherOrgID, orgOf(p.OrgID))
	_, err = authz.ProjectShareChange(ctx, f.AdminID, p, core.VisibilityOrg)
	require.NoError(t, err)
	assert.Empty(t, e.visibility(t, moved))
	assert.Empty(t, e.shareEvents(t, moved), "no share event in the destination org")
	assert.Equal(t, "org", e.visibility(t, stays), "same-org additions still share")
	assert.Len(t, e.shareEvents(t, stays), 1)
}

// A project the person chose to keep private is never shared by the edit that
// adds it, whether that edit turns share_added_projects on or it was on
// already: keep_private_project_ids wins over the flag.
func TestProjectGroupKeepsAnAddedProjectPrivateWhenAsked(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.AdminID, "a")
	kept := e.project(t, f.AdminID, "kept")
	shared := e.project(t, f.AdminID, "shared")
	later := e.project(t, f.AdminID, "later")

	g, err := e.create(f.Admin, explicit("Team", orgWide, a))
	require.NoError(t, err)

	t.Run("the flag turned on in the same request", func(t *testing.T) {
		resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{
			GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true),
			Members:               &pb.ProjectGroupMembers{ProjectIds: []string{a, kept, shared}},
			ShareProjectIds:       []string{shared},
			KeepPrivateProjectIds: []string{kept},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{shared}, resp.GetSharedProjectIds())
		assert.Equal(t, "org", e.visibility(t, shared))
		assert.Empty(t, e.visibility(t, kept), "unticked stays private")
		assert.Empty(t, e.shareEvents(t, kept))
	})

	t.Run("the flag already on", func(t *testing.T) {
		resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{
			GroupId:               g.GetId(),
			Members:               &pb.ProjectGroupMembers{ProjectIds: []string{a, kept, shared, later}},
			KeepPrivateProjectIds: []string{later},
		})
		require.NoError(t, err)
		assert.Empty(t, resp.GetSharedProjectIds())
		assert.Empty(t, e.visibility(t, later))
		assert.Empty(t, e.visibility(t, kept))
	})

	t.Run("an id in both lists is refused, and nothing lands", func(t *testing.T) {
		other := e.project(t, f.AdminID, "other")
		_, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{
			GroupId:               g.GetId(),
			Members:               &pb.ProjectGroupMembers{ProjectIds: []string{a, kept, shared, later, other}},
			ShareProjectIds:       []string{other},
			KeepPrivateProjectIds: []string{other},
		})
		assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		assert.Empty(t, e.visibility(t, other))
		row, err := store.GetProjectGroup(context.Background(), f.Repo.ORM(), g.GetId())
		require.NoError(t, err)
		assert.NotContains(t, row.MemberIDs, other)
	})
}

// A tag-rule group offers the one-time share but never shares what a tag
// adds: share_added_projects is an explicit group's alone.
func TestProjectGroupTagRuleSharesOnlyWhenAsked(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	tagged := e.project(t, f.AdminID, "mobile", "team:mobile")
	later := e.project(t, f.AdminID, "later")

	rule := &pb.CreateProjectGroupRequest{
		Name: "Mobile", Visibility: orgWide,
		Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE,
		TagRule:    []string{"team:mobile"},
	}
	withFlag := &pb.CreateProjectGroupRequest{
		Name: rule.Name, Visibility: rule.Visibility, Membership: rule.Membership, TagRule: rule.TagRule,
		ShareAddedProjects: true,
	}
	_, err := e.create(f.Admin, withFlag)
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a tag rule cannot share what it gains")

	g, err := e.create(f.Admin, rule)
	require.NoError(t, err)
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareAddedProjects: ptr.Of(true)})
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))

	// The one-time share: a member by its tag.
	resp, err := e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{tagged}})
	require.NoError(t, err)
	assert.Equal(t, []string{tagged}, resp.GetSharedProjectIds())
	assert.Equal(t, "org", e.visibility(t, tagged))

	// A project not carrying the tag is not a member, so not shared.
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), ShareProjectIds: []string{later}})
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))

	// Tagging it later brings it into the group, still private.
	e.tag(t, later, "team:mobile")
	got, err := e.get(f.Admin, g.GetId())
	require.NoError(t, err)
	assert.Contains(t, got.Group.GetMemberProjectIds(), later)
	assert.Empty(t, e.visibility(t, later))
}
