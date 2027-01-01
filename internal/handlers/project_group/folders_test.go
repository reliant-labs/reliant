package project_group

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// stored inserts a group straight into the store, as one made before today's
// rules: any members, any membership.
func (e *groupEnv) stored(t *testing.T, g core.ProjectGroup) string {
	t.Helper()
	g.ID = uuid.NewString()
	if g.OrgID == nil {
		g.OrgID = ptr.Of(viewertest.OrgID)
	}
	if g.Membership == "" {
		g.Membership = core.ProjectGroupExplicit
	}
	require.NoError(t, store.InsertProjectGroup(context.Background(), e.f.Repo.ORM(), &g))
	return g.ID
}

// columns reads a group's stored visibility and is_folder.
func (e *groupEnv) columns(t *testing.T, id string) (visibility string, isFolder bool) {
	t.Helper()
	require.NoError(t, e.f.Repo.ORM().Bun().NewRaw(`SELECT visibility, is_folder FROM project_groups WHERE id = ?`, id).
		Scan(context.Background(), &visibility, &isFolder))
	return visibility, isFolder
}

// foldersOf is the ids of the groups listing projectID.
func (e *groupEnv) foldersOf(t *testing.T, projectID string) []string {
	t.Helper()
	ids, err := store.ListProjectGroupIDsListing(context.Background(), e.f.Repo.ORM(), []string{projectID})
	require.NoError(t, err)
	return ids
}

func members(ids ...string) *pb.ProjectGroupMembers {
	return &pb.ProjectGroupMembers{ProjectIds: ids}
}

// ORG is never stored as 'org': the release before folders shows an 'org'
// group to the whole org, and this one to its creator alone.
func TestFolderIsStoredPrivateWithItsMark(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a")

	g, err := e.create(f.Owner, explicit("Team", orgWide, a))
	require.NoError(t, err)
	visibility, isFolder := e.columns(t, g.GetId())
	assert.Equal(t, "private", visibility)
	assert.True(t, isFolder)

	mine, err := e.create(f.Owner, explicit("Mine", private))
	require.NoError(t, err)
	visibility, isFolder = e.columns(t, mine.GetId())
	assert.Equal(t, "private", visibility)
	assert.False(t, isFolder)

	resp, err := e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: mine.GetId(), Visibility: ptr.Of(orgWide)})
	require.NoError(t, err)
	assert.Equal(t, orgWide, resp.GetGroup().GetVisibility())
	visibility, isFolder = e.columns(t, mine.GetId())
	assert.Equal(t, "private", visibility)
	assert.True(t, isFolder)

	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: mine.GetId(), Visibility: ptr.Of(private)})
	require.NoError(t, err)
	assert.Equal(t, private, resp.GetGroup().GetVisibility())
	_, isFolder = e.columns(t, mine.GetId())
	assert.False(t, isFolder)

	// A row stored 'org' before folders reads as ORG, and is saved as one.
	old := e.stored(t, core.ProjectGroup{CreatedBy: f.OwnerID, Name: "Old", Visibility: core.ProjectGroupPrivate})
	_, err = f.Repo.ORM().Bun().NewRaw(`UPDATE project_groups SET visibility = 'org' WHERE id = ?`, old).Exec(context.Background())
	require.NoError(t, err)
	got, err := e.get(f.Owner, old)
	require.NoError(t, err)
	assert.Equal(t, orgWide, got.Group.GetVisibility())
	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: old, Name: ptr.Of("Renamed")})
	require.NoError(t, err)
	visibility, isFolder = e.columns(t, old)
	assert.Equal(t, "private", visibility)
	assert.True(t, isFolder)
}

// A group stored private stays its creator's, even when it holds a project
// shared with the org.
func TestPrivateGroupHoldingASharedProjectStaysHidden(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Mine", private, f.ProjectID))
	require.NoError(t, err)
	for _, ctx := range []context.Context{f.Viewer, f.Admin} {
		assert.NotContains(t, e.list(t, ctx), g.GetId())
		_, err := e.get(ctx, g.GetId())
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	}
}

// Who may do what to a folder they can see: anyone adds and takes out their
// own projects; renaming, sharing and deleting are the creator's and an
// admin's, who may also take another's project out but never add one.
func TestFolderRights(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	viewers := e.project(t, f.ViewerID, "viewers")
	second := e.project(t, f.ViewerID, "viewers-second")
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	id := g.GetId()

	// The viewer, who neither made it nor administers the org.
	resp, err := e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: id, Members: members(viewers, f.ProjectID)})
	require.NoError(t, err, "a member adds their own project")
	assert.Equal(t, []string{f.ProjectID, viewers}, resp.GetGroup().GetMemberProjectIds(), "the stored order stays, the addition last")
	assert.False(t, resp.GetGroup().GetCanEdit())

	for name, req := range map[string]*pb.UpdateProjectGroupRequest{
		"rename":             {GroupId: id, Name: ptr.Of("Renamed")},
		"rename with add":    {GroupId: id, Name: ptr.Of("Renamed"), Members: members(f.ProjectID, viewers, second)},
		"visibility":         {GroupId: id, Visibility: ptr.Of(private)},
		"share":              {GroupId: id, ShareProjectIds: []string{viewers}},
		"share flag":         {GroupId: id, ShareAddedProjects: ptr.Of(true), Members: members(f.ProjectID, viewers)},
		"membership":         {GroupId: id, Membership: ptr.Of(pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT)},
		"nothing":            {GroupId: id},
		"take out another's": {GroupId: id, Members: members(viewers)},
	} {
		_, err := e.update(f.Viewer, req)
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), name)
	}
	_, err = e.svc.DeleteProjectGroup(f.Viewer, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: id}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))

	// An admin who can see it: renames and takes another's project out, but
	// never adds one.
	ownersShared := e.project(t, f.OwnerID, "owners-shared")
	_, err = f.Repo.ORM().Bun().NewRaw(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, ownersShared).
		Exec(context.Background())
	require.NoError(t, err)
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: id, Members: members(f.ProjectID, ownersShared)})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	require.NotNil(t, e.list(t, f.Admin)[id])
	assert.True(t, e.list(t, f.Admin)[id].GetCanEdit(), "an admin who sees it, in the list too")
	assert.True(t, e.list(t, f.Owner)[id].GetCanEdit(), "its creator")
	assert.False(t, e.list(t, f.Viewer)[id].GetCanEdit())
	resp, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: id, Name: ptr.Of("Platform"), Members: members()})
	require.NoError(t, err)
	assert.Equal(t, "Platform", resp.GetGroup().GetName())
	assert.Empty(t, resp.GetGroup().GetMemberProjectIds())
	assert.Equal(t, []string{viewers}, e.storedMembers(t, id), "the viewer's private project, unseen by the admin, is kept")

	// With no project they can read in it, the admin no longer sees it.
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: id, Name: ptr.Of("Again")})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = e.svc.DeleteProjectGroup(f.Admin, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: id}))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))

	// The viewer takes their own out again, which ends their sight of it.
	_, err = e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: id, Members: members()})
	require.NoError(t, err)
	assert.Empty(t, e.storedMembers(t, id))
	_, err = e.get(f.Viewer, id)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = e.get(f.Owner, id)
	assert.NoError(t, err, "its creator still sees it, empty")
}

func (e *groupEnv) storedMembers(t *testing.T, id string) []string {
	t.Helper()
	g, err := store.GetProjectGroup(context.Background(), e.f.Repo.ORM(), id)
	require.NoError(t, err)
	return g.MemberIDs
}

// A project is in one folder. Adding it to a second is refused, naming the
// first, unless move_members moves it; a folder its owner cannot see never
// stands in the way.
func TestFolderHoldsAProjectAlone(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a")
	first, err := e.create(f.Owner, explicit("First", private, a))
	require.NoError(t, err)

	_, err = e.create(f.Owner, explicit("Second", private, a))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.ErrorContains(t, err, "First")
	second, err := e.create(f.Owner, explicit("Second", private))
	require.NoError(t, err)
	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: second.GetId(), Members: members(a)})
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	assert.ErrorContains(t, err, "First")
	assert.Equal(t, []string{first.GetId()}, e.foldersOf(t, a))

	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: second.GetId(), Members: members(a), MoveMembers: true})
	require.NoError(t, err)
	assert.Equal(t, []string{second.GetId()}, e.foldersOf(t, a))

	third := explicit("Third", private, a)
	third.MoveMembers = true
	moved, err := e.create(f.Owner, third)
	require.NoError(t, err)
	assert.Equal(t, []string{moved.GetId()}, e.foldersOf(t, a))

	// Someone else's private group listing the owner's project (from when
	// anyone who could read a project could) does not block its owner.
	theirs := e.stored(t, core.ProjectGroup{CreatedBy: f.ViewerID, Name: "Theirs", Visibility: core.ProjectGroupPrivate, MemberIDs: []string{f.ProjectID}})
	mine, err := e.create(f.Owner, explicit("Mine", private, f.ProjectID))
	require.NoError(t, err)
	assert.Equal(t, []string{mine.GetId()}, e.foldersOf(t, f.ProjectID))
	assert.Empty(t, e.storedMembers(t, theirs))
}

// pauseBeforeReplace holds an edit after it has locked and decided.
type pauseBeforeReplace struct {
	Groups
	entered chan struct{}
	resume  chan struct{}
}

func (p pauseBeforeReplace) ReplaceProjectGroup(ctx context.Context, g *core.ProjectGroup) error {
	close(p.entered)
	select {
	case <-p.resume:
		return p.Groups.ReplaceProjectGroup(ctx, g)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Two requests adding one project to two folders take turns: the second sees
// the first's row, so the project ends in one folder.
func TestFolderAddsOfOneProjectTakeTurns(t *testing.T) {
	testkit.Slow(t, "two transactions against a real database, one held on the other's row lock")
	for _, move := range []bool{false, true} {
		name := map[bool]string{false: "the second is refused", true: "the second moves it"}[move]
		t.Run(name, func(t *testing.T) {
			e := newGroupEnv(t)
			f := e.f
			a := e.project(t, f.OwnerID, "a")
			first, err := e.create(f.Owner, explicit("First", private))
			require.NoError(t, err)
			second, err := e.create(f.Owner, explicit("Second", private))
			require.NoError(t, err)

			paused := pauseBeforeReplace{Groups: e.svc.deps.Groups, entered: make(chan struct{}), resume: make(chan struct{})}
			holding := *e.svc
			holding.deps.Groups = paused
			ctx, cancel := context.WithTimeout(f.Owner, 30*time.Second)
			defer cancel()
			add := func(svc *Service, group string) chan error {
				done := make(chan error, 1)
				go func() {
					_, err := svc.UpdateProjectGroup(ctx, connect.NewRequest(&pb.UpdateProjectGroupRequest{
						GroupId: group, Members: members(a), MoveMembers: move,
					}))
					done <- err
				}()
				return done
			}
			firstDone := add(&holding, first.GetId())
			testkit.Receive(t, "the first add has locked the project", paused.entered)
			secondDone := add(e.svc, second.GetId())
			testkit.Eventually(t, "the second add waits on a row lock", func() bool {
				var waiting int
				err := f.Repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(context.Background(), &waiting)
				return err == nil && waiting == 1
			})
			close(paused.resume)
			require.NoError(t, testkit.Receive(t, "the first add finishes", firstDone))
			err = testkit.Receive(t, "the second add finishes", secondDone)
			want := first.GetId()
			if move {
				require.NoError(t, err)
				want = second.GetId()
			} else {
				assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
			}
			assert.Equal(t, []string{want}, e.foldersOf(t, a))
		})
	}
}

// A folder's stored "share projects added later" is never acted on for
// someone who cannot rename the folder, nor with move_members: neither was
// told about it.
func TestFolderShareAddedIsNotActedOnForOthersOrMoves(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g := e.stored(t, core.ProjectGroup{
		CreatedBy: f.OwnerID, Name: "Team", Visibility: core.ProjectGroupOrg,
		MemberIDs: []string{f.ProjectID}, ShareAddedProjects: true,
	})
	viewers := e.project(t, f.ViewerID, "viewers")
	resp, err := e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: g, Members: members(f.ProjectID, viewers)})
	require.NoError(t, err)
	assert.Empty(t, resp.GetSharedProjectIds())
	assert.Empty(t, e.visibility(t, viewers))

	owners := e.project(t, f.OwnerID, "owners")
	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g, Members: members(f.ProjectID, owners), MoveMembers: true})
	require.NoError(t, err)
	assert.Empty(t, resp.GetSharedProjectIds())
	assert.Empty(t, e.visibility(t, owners))
	assert.Empty(t, e.shareEvents(t, owners))

	// share_project_ids is asked for, and shares with move_members too.
	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g, ShareProjectIds: []string{owners}, MoveMembers: true})
	require.NoError(t, err)
	assert.Equal(t, []string{owners}, resp.GetSharedProjectIds())
}

// No group is made, or turned into, a tag rule; a stored one keeps resolving.
func TestFolderTagRulesAreNoLongerMade(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a", "team:mobile")
	_, err := e.create(f.Owner, &pb.CreateProjectGroupRequest{
		Name: "Mobile", Visibility: private,
		Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE,
		TagRule:    []string{"team:mobile"},
	})
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))

	g, err := e.create(f.Owner, explicit("Listed", private))
	require.NoError(t, err)
	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), Membership: ptr.Of(pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE),
		TagRule: &pb.ProjectGroupTagRule{Tags: []string{"team:mobile"}},
	})
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))

	stored := e.stored(t, core.ProjectGroup{
		CreatedBy: f.OwnerID, Name: "Stored", Visibility: core.ProjectGroupPrivate,
		Membership: core.ProjectGroupTagRule, TagRule: []string{"team:mobile"},
	})
	got, err := e.get(f.Owner, stored)
	require.NoError(t, err)
	assert.Equal(t, []string{a}, got.Group.GetMemberProjectIds())
}

// A folder the org can see is changed by a person: an agent's CLI login (a
// machine credential) changes nothing in it, and makes none.
func TestFolderOfTheOrgIsChangedByAPerson(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	viewers := e.project(t, f.ViewerID, "viewers")
	owner := f.ContextAs(f.OwnerID, auth.CredentialAccessToken)
	member := f.ContextAs(f.ViewerID, auth.CredentialAccessToken)

	_, err = e.create(owner, explicit("Agent's", orgWide))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	_, err = e.update(owner, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Name: ptr.Of("Renamed")})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	// An agent reads no project shared with its user, so another person's
	// folder is not there for it at all.
	_, err = e.update(member, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Members: members(f.ProjectID, viewers)})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	// With the member's own project in it, it is there, and still not
	// theirs to change.
	_, err = e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Members: members(f.ProjectID, viewers)})
	require.NoError(t, err)
	_, err = e.update(member, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Members: members(f.ProjectID)})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	_, err = e.svc.DeleteProjectGroup(owner, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: g.GetId()}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	assert.Equal(t, []string{f.ProjectID, viewers}, e.storedMembers(t, g.GetId()))

	// Their own private group is theirs with any credential, as before.
	mine, err := e.create(owner, explicit("Mine", private))
	require.NoError(t, err)
	_, err = e.update(owner, &pb.UpdateProjectGroupRequest{GroupId: mine.GetId(), Name: ptr.Of("Still mine")})
	assert.NoError(t, err)
}

// A viewer of the shared project sees a folder holding it; another org's
// member does not.
func TestProjectGroupService_ViewerMatrix(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	viewertest.RunService(t, f, e.svc, "reliant.v1.ProjectGroupService", map[string]viewertest.Request{
		"GetProjectGroup": func(*viewertest.Fixture) proto.Message {
			return &pb.GetProjectGroupRequest{GroupId: g.GetId()}
		},
	})
}
