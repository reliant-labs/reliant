package project_group

import (
	"context"
	"sync"
	"sync/atomic"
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

// columns reads a group's stored visibility, and whether folder_saved_at
// marks it ORG.
func (e *groupEnv) columns(t *testing.T, id string) (visibility string, marked bool) {
	t.Helper()
	require.NoError(t, e.f.Repo.ORM().Bun().NewRaw(
		`SELECT visibility, COALESCE(folder_saved_at = updated_at, false) FROM project_groups WHERE id = ?`, id).
		Scan(context.Background(), &visibility, &marked))
	return visibility, marked
}

// foldersOf is the ids of the groups listing projectID.
func (e *groupEnv) foldersOf(t *testing.T, projectID string) []string {
	t.Helper()
	var ids []string
	require.NoError(t, e.f.Repo.ORM().Bun().NewRaw(
		`SELECT group_id FROM project_group_members WHERE project_id = ? ORDER BY group_id`, projectID).
		Scan(context.Background(), &ids))
	return ids
}

// underFolderRules is req as the folder screens send it.
func underFolderRules(req *pb.CreateProjectGroupRequest) *pb.CreateProjectGroupRequest {
	req.FolderRules = true
	return req
}

// ORG is never stored as 'org': the release before folders shows an 'org'
// group to the whole org, and this one to its creator alone.
func TestFolderIsStoredPrivateWithItsMark(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a")

	g, err := e.create(f.Owner, explicit("Team", orgWide, a))
	require.NoError(t, err)
	visibility, marked := e.columns(t, g.GetId())
	assert.Equal(t, "private", visibility)
	assert.True(t, marked)

	mine, err := e.create(f.Owner, explicit("Mine", private))
	require.NoError(t, err)
	visibility, marked = e.columns(t, mine.GetId())
	assert.Equal(t, "private", visibility)
	assert.False(t, marked)

	resp, err := e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: mine.GetId(), Visibility: ptr.Of(orgWide)})
	require.NoError(t, err)
	assert.Equal(t, orgWide, resp.GetGroup().GetVisibility())
	visibility, marked = e.columns(t, mine.GetId())
	assert.Equal(t, "private", visibility)
	assert.True(t, marked)

	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: mine.GetId(), Visibility: ptr.Of(private)})
	require.NoError(t, err)
	assert.Equal(t, private, resp.GetGroup().GetVisibility())
	_, marked = e.columns(t, mine.GetId())
	assert.False(t, marked)

	// A row stored 'org' before folders reads as ORG, and is saved as one.
	old := e.stored(t, core.ProjectGroup{CreatedBy: f.OwnerID, Name: "Old", Visibility: core.ProjectGroupPrivate})
	_, err = f.Repo.ORM().Bun().NewRaw(`UPDATE project_groups SET visibility = 'org' WHERE id = ?`, old).Exec(context.Background())
	require.NoError(t, err)
	got, err := e.get(f.Owner, old)
	require.NoError(t, err)
	assert.Equal(t, orgWide, got.Group.GetVisibility())
	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: old, Name: ptr.Of("Renamed")})
	require.NoError(t, err)
	visibility, marked = e.columns(t, old)
	assert.Equal(t, "private", visibility)
	assert.True(t, marked)
}

// oldServerSave saves a group as the release before folders does: its own
// columns, which do not include folder_saved_at, and its own updated_at.
func (e *groupEnv) oldServerSave(t *testing.T, id string, change func(*store.ProjectGroup)) {
	t.Helper()
	ctx := context.Background()
	row, err := store.GetProjectGroupByID(ctx, e.f.Repo.ORM(), id)
	require.NoError(t, err)
	change(row)
	row.UpdatedAt = time.Now().UTC()
	_, err = e.f.Repo.ORM().Bun().NewUpdate().Model(row).
		Column("name", "visibility", "membership", "tag_rule", "created_by", "share_added_projects", "updated_at").
		WherePK().
		Exec(ctx)
	require.NoError(t, err)
}

// The release before folders can serve beside this one, and back it out. It
// shows a folder to its creator alone, so whatever they save there must stay
// private here: making it private, or only renaming it.
func TestFolderSavedByThePreviousReleaseIsPrivate(t *testing.T) {
	for name, change := range map[string]func(*store.ProjectGroup){
		"made private": func(row *store.ProjectGroup) { row.Visibility = ptr.Of(string(core.ProjectGroupPrivate)) },
		"renamed only": func(row *store.ProjectGroup) { row.Name = "Renamed there" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newGroupEnv(t)
			f := e.f
			g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
			require.NoError(t, err)
			require.Contains(t, e.list(t, f.Viewer), g.GetId())

			e.oldServerSave(t, g.GetId(), change)

			assert.NotContains(t, e.list(t, f.Viewer), g.GetId())
			_, err = e.get(f.Viewer, g.GetId())
			assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
			got, err := e.get(f.Owner, g.GetId())
			require.NoError(t, err)
			assert.Equal(t, private, got.Group.GetVisibility())

			// Saved here again, it is as private as it reads.
			_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Name: ptr.Of("Back")})
			require.NoError(t, err)
			_, marked := e.columns(t, g.GetId())
			assert.False(t, marked)
			assert.NotContains(t, e.list(t, f.Viewer), g.GetId())
		})
	}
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

// Who may do what to a folder they can see, under folder rules: anyone adds
// and takes out their own projects; renaming, sharing and deleting are the
// creator's and an admin's, who may also take another's project out but never
// add one.
func TestFolderRights(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	viewers := e.project(t, f.ViewerID, "viewers")
	second := e.project(t, f.ViewerID, "viewers-second")
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	id := g.GetId()

	// The viewer, who neither made it nor administers the org. Without folder
	// rules they change nothing.
	_, err = e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: id, Members: members(f.ProjectID, viewers)})
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	resp, err := e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: id, FolderRules: true, Members: members(viewers, f.ProjectID)})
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
		"take out another's": {GroupId: id, FolderRules: true, Members: members(viewers)},
	} {
		req.FolderRules = true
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
	_, err = e.update(f.Admin, &pb.UpdateProjectGroupRequest{GroupId: id, FolderRules: true, Members: members(f.ProjectID, ownersShared)})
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
	_, err = e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: id, FolderRules: true, Members: members()})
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

// Under folder rules a project is in one folder: adding it takes it out of
// every other, one its owner cannot see too. Without them it may be in several.
func TestFolderRulesKeepAProjectInOneFolder(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a")
	first, err := e.create(f.Owner, explicit("First", private, a))
	require.NoError(t, err)
	second, err := e.create(f.Owner, explicit("Second", private, a))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{first.GetId(), second.GetId()}, e.foldersOf(t, a))

	third, err := e.create(f.Owner, underFolderRules(explicit("Third", private, a)))
	require.NoError(t, err)
	assert.Equal(t, []string{third.GetId()}, e.foldersOf(t, a))

	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: first.GetId(), FolderRules: true, Members: members(a)})
	require.NoError(t, err)
	assert.Equal(t, []string{first.GetId()}, e.foldersOf(t, a))

	// Someone else's private group listing the owner's project.
	theirs := e.stored(t, core.ProjectGroup{CreatedBy: f.ViewerID, Name: "Theirs", Visibility: core.ProjectGroupPrivate, MemberIDs: []string{f.ProjectID}})
	mine, err := e.create(f.Owner, underFolderRules(explicit("Mine", private, f.ProjectID)))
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

// lockWaiters is the number of sessions of this test's database waiting on a
// lock.
func lockWaiters(t *testing.T, e *groupEnv) int {
	t.Helper()
	var waiting int
	require.NoError(t, e.f.Repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(context.Background(), &waiting))
	return waiting
}

// Two requests adding one project to two folders take turns: the second sees
// the first's row, so the project ends in one folder.
func TestFolderAddsOfOneProjectTakeTurns(t *testing.T) {
	testkit.Slow(t, "two transactions against a real database, one held on the other's row lock")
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
				GroupId: group, FolderRules: true, Members: members(a),
			}))
			done <- err
		}()
		return done
	}
	firstDone := add(&holding, first.GetId())
	testkit.Receive(t, "the first add has locked the project", paused.entered)
	secondDone := add(e.svc, second.GetId())
	testkit.Eventually(t, "the second add waits on a row lock", func() bool { return lockWaiters(t, e) == 1 })
	close(paused.resume)
	require.NoError(t, testkit.Receive(t, "the first add finishes", firstDone))
	require.NoError(t, testkit.Receive(t, "the second add finishes", secondDone))
	assert.Equal(t, []string{second.GetId()}, e.foldersOf(t, a))
}

// pauseOnFirstProjectLock holds an edit before its first project lock, not
// before a retry's.
type pauseOnFirstProjectLock struct {
	pauseBeforeProjectLock
	once *sync.Once
}

func (p pauseOnFirstProjectLock) LockListedProjects(ctx context.Context, ids []string) error {
	first := false
	p.once.Do(func() { first = true })
	if !first {
		return p.Groups.LockListedProjects(ctx, ids)
	}
	return p.pauseBeforeProjectLock.LockListedProjects(ctx, ids)
}

// An edit rewrites the whole member list, so it holds every current member's
// lock, one added after it read the group too: a merge of that project waits
// for the write, and is not undone by it.
func TestFolderRewriteHoldsEveryMembersLock(t *testing.T) {
	testkit.Slow(t, "two transactions against a real database, one held on the other's row lock")
	e := newGroupEnv(t)
	f := e.f
	stays := e.project(t, f.OwnerID, "stays")
	source := e.project(t, f.OwnerID, "source")
	target := e.project(t, f.OwnerID, "target")
	g := e.stored(t, core.ProjectGroup{CreatedBy: f.OwnerID, Name: "Mine", Visibility: core.ProjectGroupPrivate, MemberIDs: []string{stays}})

	writing := pauseBeforeReplace{Groups: e.svc.deps.Groups, entered: make(chan struct{}), resume: make(chan struct{})}
	locking := pauseOnFirstProjectLock{
		pauseBeforeProjectLock: pauseBeforeProjectLock{Groups: writing, entered: make(chan struct{}), resume: make(chan struct{})},
		once:                   &sync.Once{},
	}
	renaming := *e.svc
	renaming.deps.Groups = locking
	ctx, cancel := context.WithTimeout(f.Owner, 30*time.Second)
	defer cancel()
	renamed := make(chan error, 1)
	go func() {
		_, err := renaming.UpdateProjectGroup(ctx, connect.NewRequest(&pb.UpdateProjectGroupRequest{GroupId: g, Name: ptr.Of("Renamed")}))
		renamed <- err
	}()
	testkit.Receive(t, "the rename has read the group and locked nothing", locking.entered)
	_, err := e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g, Members: members(stays, source)})
	require.NoError(t, err)
	close(locking.resume)
	testkit.Receive(t, "the rename is about to write", writing.entered)

	org := viewertest.OrgID
	merged := make(chan error, 1)
	var mergeDone atomic.Bool
	go func() {
		_, err := store.MergeProjects(ctx, f.Repo.ORM(), core.ProjectMerge{
			SourceID: source, TargetID: target, ActorUserID: f.OwnerID,
			Decided:     core.ProjectDecision{OwnerUserID: f.OwnerID, OrgID: &org},
			DeleteAfter: time.Now().Add(core.ProjectDeleteWindow),
		})
		mergeDone.Store(true)
		merged <- err
	}()
	testkit.Eventually(t, "the merge finishes or waits on a row lock", func() bool {
		return mergeDone.Load() || lockWaiters(t, e) > 0
	})
	close(writing.resume)
	require.NoError(t, testkit.Receive(t, "the rename finishes", renamed))
	require.NoError(t, testkit.Receive(t, "the merge finishes", merged))
	assert.Equal(t, []string{stays, target}, e.storedMembers(t, g))
}

// gainingMember answers every locked read with one more member than was there
// to lock.
type gainingMember struct {
	Groups
	reads *int
}

func (p gainingMember) LockProjectGroup(ctx context.Context, id string) (*core.ProjectGroup, error) {
	g, err := p.Groups.LockProjectGroup(ctx, id)
	if err != nil {
		return nil, err
	}
	*p.reads++
	g.MemberIDs = append(g.MemberIDs, uuid.NewString())
	return g, nil
}

// An edit whose group keeps gaining members gives up and writes nothing.
func TestFolderRewriteGivesUpOnAGroupThatKeepsChanging(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Mine", private))
	require.NoError(t, err)
	reads := 0
	changing := *e.svc
	changing.deps.Groups = gainingMember{Groups: e.svc.deps.Groups, reads: &reads}
	_, err = changing.UpdateProjectGroup(f.Owner, connect.NewRequest(&pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Name: ptr.Of("Renamed")}))
	assert.Equal(t, connect.CodeAborted, svcerr.Code(err))
	assert.Equal(t, 3, reads)
	got, err := e.get(f.Owner, g.GetId())
	require.NoError(t, err)
	assert.Equal(t, "Mine", got.Group.GetName())
}

// A folder's stored "share projects added later" is never acted on under
// folder rules: whoever adds through the folder screens was not told about it.
func TestFolderRulesShareNothingAdded(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g := e.stored(t, core.ProjectGroup{
		CreatedBy: f.OwnerID, Name: "Team", Visibility: core.ProjectGroupOrg,
		MemberIDs: []string{f.ProjectID}, ShareAddedProjects: true,
	})
	viewers := e.project(t, f.ViewerID, "viewers")
	resp, err := e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: g, FolderRules: true, Members: members(f.ProjectID, viewers)})
	require.NoError(t, err)
	assert.Empty(t, resp.GetSharedProjectIds())
	assert.Empty(t, e.visibility(t, viewers))

	owners := e.project(t, f.OwnerID, "owners")
	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g, Members: members(f.ProjectID, owners), FolderRules: true})
	require.NoError(t, err)
	assert.Empty(t, resp.GetSharedProjectIds())
	assert.Empty(t, e.visibility(t, owners))
	assert.Empty(t, e.shareEvents(t, owners))

	// share_project_ids is asked for, and shares under folder rules too.
	resp, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{GroupId: g, ShareProjectIds: []string{owners}, FolderRules: true})
	require.NoError(t, err)
	assert.Equal(t, []string{owners}, resp.GetSharedProjectIds())
}

// Under folder rules no group is made, or turned into, a tag rule; a stored
// one keeps resolving.
func TestFolderRulesMakeNoTagRule(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a", "team:mobile")
	_, err := e.create(f.Owner, &pb.CreateProjectGroupRequest{
		Name: "Mobile", Visibility: private, FolderRules: true,
		Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE,
		TagRule:    []string{"team:mobile"},
	})
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))

	g, err := e.create(f.Owner, explicit("Listed", private))
	require.NoError(t, err)
	_, err = e.update(f.Owner, &pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), FolderRules: true, Membership: ptr.Of(pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE),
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
	_, err = e.update(f.Viewer, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), FolderRules: true, Members: members(f.ProjectID, viewers)})
	require.NoError(t, err)
	_, err = e.update(member, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), FolderRules: true, Members: members(f.ProjectID)})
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
