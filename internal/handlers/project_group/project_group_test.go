package project_group

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// groupEnv is the viewer fixture (an org with an owner, a viewer, an admin and
// an outsider of another org; the owner's project "Shared" shared with the
// org) and the service over its database.
type groupEnv struct {
	f   *viewertest.Fixture
	svc *Service
}

func newGroupEnv(t *testing.T) *groupEnv {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	o := repo.ORM()
	svc := NewTestProjectGroup(t, WithProjectGroupDeps(Deps{
		Logger:  slog.Default(),
		Config:  &config.Config{},
		Groups:  store.NewProjectGroupExtStore(o),
		Members: projectgroups.Resolver{ByID: store.NewProjectExtStore(o), Tagged: store.NewShareEventExtStore(o)},
		Shares:  store.NewShareEventExtStore(o),
		Tx:      o,
		Orgs:    f.Membership,
	}))
	return &groupEnv{f: f, svc: svc}
}

// project creates a private project of owner in the fixture's org, tagged.
func (e *groupEnv) project(t *testing.T, owner, name string, tags ...string) string {
	t.Helper()
	id := "p-" + name + "-" + uuid.NewString()[:8]
	org := viewertest.OrgID
	now := time.Now().UTC()
	ctx := context.Background()
	require.NoError(t, rowreads.Of(e.f.Repo).CreateProject(ctx, &db.Project{
		ID: id, UserID: owner, OrgID: &org, Name: name, Path: "/home/" + owner + "/" + name,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	if len(tags) > 0 {
		e.tag(t, id, tags...)
	}
	return id
}

func (e *groupEnv) tag(t *testing.T, projectID string, tags ...string) {
	t.Helper()
	norm, err := core.NormalizeProjectTags(tags)
	require.NoError(t, err)
	require.NoError(t, store.SetProjectTags(context.Background(), e.f.Repo.ORM(), projectID, norm))
}

func (e *groupEnv) create(ctx context.Context, req *pb.CreateProjectGroupRequest) (*pb.ProjectGroup, error) {
	resp, err := e.svc.CreateProjectGroup(ctx, connect.NewRequest(req))
	if err != nil {
		return nil, err
	}
	return resp.Msg.Group, nil
}

func (e *groupEnv) get(ctx context.Context, id string) (*pb.GetProjectGroupResponse, error) {
	resp, err := e.svc.GetProjectGroup(ctx, connect.NewRequest(&pb.GetProjectGroupRequest{GroupId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (e *groupEnv) list(t *testing.T, ctx context.Context) map[string]*pb.ProjectGroup {
	t.Helper()
	resp, err := e.svc.ListProjectGroups(ctx, connect.NewRequest(&pb.ListProjectGroupsRequest{}))
	require.NoError(t, err)
	out := map[string]*pb.ProjectGroup{}
	for _, g := range resp.Msg.Groups {
		out[g.GetId()] = g
	}
	return out
}

func explicit(name string, vis pb.ResourceVisibility, ids ...string) *pb.CreateProjectGroupRequest {
	return &pb.CreateProjectGroupRequest{
		Name: name, Visibility: vis,
		Membership:       pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT,
		MemberProjectIds: ids,
	}
}

const (
	private = pb.ResourceVisibility_RESOURCE_VISIBILITY_PRIVATE
	orgWide = pb.ResourceVisibility_RESOURCE_VISIBILITY_ORG
)

// A group never widens access: each caller sees only the members they may
// read, and a project they cannot read is never named, not even by id.
func TestProjectGroupMembersAreResolvedPerViewerAndNeverWiden(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	adminOwn := e.project(t, f.AdminID, "admin-only")
	ownerPrivate := e.project(t, f.OwnerID, "owner-private")

	// The admin cannot list a project it cannot read.
	_, err := e.create(f.Admin, explicit("Platform", orgWide, adminOwn, ownerPrivate))
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), "a member the creator cannot read is NOT_FOUND")

	g, err := e.create(f.Admin, explicit("Platform", orgWide, adminOwn, f.ProjectID))
	require.NoError(t, err)
	assert.Equal(t, []string{adminOwn, f.ProjectID}, g.GetMemberProjectIds())
	assert.True(t, g.GetCanEdit())

	for _, tc := range []struct {
		who  string
		ctx  context.Context
		want []string
	}{
		{"admin", f.Admin, []string{adminOwn, f.ProjectID}},
		{"owner", f.Owner, []string{f.ProjectID}},
		{"viewer", f.Viewer, []string{f.ProjectID}},
	} {
		t.Run(tc.who, func(t *testing.T) {
			got, err := e.get(tc.ctx, g.GetId())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Group.GetMemberProjectIds())
			assert.Equal(t, int32(len(tc.want)), got.Group.GetMemberCount())
			require.Len(t, got.Members, len(tc.want))
			listed := e.list(t, tc.ctx)[g.GetId()]
			require.NotNil(t, listed, "an org group lists for every member of the org")
			assert.Equal(t, tc.want, listed.GetMemberProjectIds())
		})
	}

	// The viewer reads the shared project in the viewer's shape.
	got, err := e.get(f.Viewer, g.GetId())
	require.NoError(t, err)
	assert.True(t, got.Members[0].GetViewerAccess())
	assert.Empty(t, got.Members[0].GetPath())
	assert.False(t, got.Group.GetCanEdit(), "a member who is not an admin cannot edit an org group")

	// Another org's member does not see it at all.
	_, err = e.get(f.Outsider, g.GetId())
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.NotContains(t, e.list(t, f.Outsider), g.GetId())
}

// A tag rule is an OR of tags, resolved per viewer, and follows the tags.
func TestProjectGroupTagRuleResolvesPerViewer(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	mobile := e.project(t, f.OwnerID, "taskapp", "team:mobile")
	_ = e.project(t, f.OwnerID, "website", "kind:site")
	e.tag(t, f.ProjectID, "kind:expo")

	rule := &pb.CreateProjectGroupRequest{
		Name: "Mobile", Visibility: private,
		Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE,
		TagRule:    []string{"Team:Mobile", "kind:expo"},
	}
	mine, err := e.create(f.Owner, rule)
	require.NoError(t, err)
	assert.Equal(t, []string{"kind:expo", "team:mobile"}, mine.GetTagRule(), "the rule is normalized")
	assert.Equal(t, []string{f.ProjectID, mobile}, mine.GetMemberProjectIds(), "by name: Shared, taskapp")

	// The viewer's own group with the same rule sees only what the viewer
	// may read: the shared project, not the owner's private one.
	theirs, err := e.create(f.Viewer, rule)
	require.NoError(t, err)
	assert.Equal(t, []string{f.ProjectID}, theirs.GetMemberProjectIds())

	// Kept up to date as tags change.
	e.tag(t, mobile, "team:web")
	got, err := e.get(f.Owner, mine.GetId())
	require.NoError(t, err)
	assert.Equal(t, []string{f.ProjectID}, got.Group.GetMemberProjectIds())
}

func TestProjectGroupTagRulesIncludeAllCandidatesAndAreIndependent(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	// One set-based insert exceeds the former 2,000-candidate cap without
	// thousands of individual round trips. All these projects precede Other.
	_, err := f.Repo.ORM().Bun().NewRaw(`
		INSERT INTO projects (id, user_id, org_id, name, path, created_at, updated_at, last_active, tags)
		SELECT 'tagged-' || n, ?, ?, 'Tagged ' || n, '/tagged/' || n,
		       NOW() - INTERVAL '1 day', NOW(), NOW() - INTERVAL '1 day', ARRAY['team:large']
		FROM generate_series(1, 2001) AS n`, f.OwnerID, viewertest.OrgID).Exec(context.Background())
	require.NoError(t, err)
	createRule := func(name, tag string) *pb.ProjectGroup {
		t.Helper()
		g, err := e.create(f.Owner, &pb.CreateProjectGroupRequest{
			Name: name, Visibility: private,
			Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE,
			TagRule:    []string{tag},
		})
		require.NoError(t, err)
		return g
	}
	g := createRule("Large", "team:large")
	require.Len(t, g.GetMemberProjectIds(), 2001)
	before := e.list(t, f.Owner)[g.GetId()]
	require.NotNil(t, before)
	assert.Equal(t, g.GetMemberProjectIds(), before.GetMemberProjectIds())

	otherID := e.project(t, f.OwnerID, "Other", "team:other")
	other := createRule("Other", "team:other")
	listed := e.list(t, f.Owner)
	require.NotNil(t, listed[g.GetId()])
	assert.Equal(t, before.GetMemberProjectIds(), listed[g.GetId()].GetMemberProjectIds())
	assert.Equal(t, int32(2001), listed[g.GetId()].GetMemberCount())
	require.NotNil(t, listed[other.GetId()])
	assert.Equal(t, []string{otherID}, listed[other.GetId()].GetMemberProjectIds())
	got, err := e.get(f.Owner, g.GetId())
	require.NoError(t, err)
	assert.Equal(t, got.Group.GetMemberProjectIds(), listed[g.GetId()].GetMemberProjectIds())

	resolver := projectgroups.Resolver{ByID: store.NewProjectExtStore(f.Repo.ORM()), Tagged: store.NewShareEventExtStore(f.Repo.ORM())}
	counts, err := resolver.TagCounts(f.Owner, f.OwnerID, viewertest.OrgID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []projectgroups.TagCount{{Tag: "team:large", Count: 2001}, {Tag: "team:other", Count: 1}}, counts)
}

// An explicit group keeps its order; an edit replaces the list, and never
// drops a member the editor cannot see.
func TestProjectGroupExplicitOrderAndUnseenMembers(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	a := e.project(t, f.OwnerID, "a")
	b := e.project(t, f.OwnerID, "b")
	c := e.project(t, f.OwnerID, "c")

	g, err := e.create(f.Owner, explicit("Mine", private, b, a, c, b))
	require.NoError(t, err)
	assert.Equal(t, []string{b, a, c}, g.GetMemberProjectIds(), "listed order, repeats dropped")

	resp, err := e.svc.UpdateProjectGroup(f.Owner, connect.NewRequest(&pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), Members: &pb.ProjectGroupMembers{ProjectIds: []string{c, a}},
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{c, a}, resp.Msg.Group.GetMemberProjectIds())

	// An org group whose stored members include one the admin cannot read
	// (written straight to the store): the admin's edit keeps it, after the
	// admin's own list.
	ownerPrivate := e.project(t, f.OwnerID, "owner-private")
	org := viewertest.OrgID
	stored := &core.ProjectGroup{
		ID: uuid.NewString(), OrgID: &org, CreatedBy: f.AdminID, Name: "Org",
		Visibility: core.ProjectGroupOrg, Membership: core.ProjectGroupExplicit,
		MemberIDs: []string{ownerPrivate, f.ProjectID},
	}
	require.NoError(t, store.InsertProjectGroup(context.Background(), f.Repo.ORM(), stored))
	adminOwn := e.project(t, f.AdminID, "admin-own")
	_, err = e.svc.UpdateProjectGroup(f.Admin, connect.NewRequest(&pb.UpdateProjectGroupRequest{
		GroupId: stored.ID, Members: &pb.ProjectGroupMembers{ProjectIds: []string{adminOwn, f.ProjectID}},
	}))
	require.NoError(t, err)
	row, err := store.GetProjectGroup(context.Background(), f.Repo.ORM(), stored.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{adminOwn, f.ProjectID, ownerPrivate}, row.MemberIDs)
	got, err := e.get(f.Owner, stored.ID)
	require.NoError(t, err)
	assert.Equal(t, []string{f.ProjectID, ownerPrivate}, got.Group.GetMemberProjectIds(), "the owner still sees their project in it")
}

// Who may change a group: its creator for a private one, an org admin for an
// org one. Who cannot see it is NOT_FOUND; who sees it but cannot change it
// is PERMISSION_DENIED.
func TestProjectGroupEditPermissions(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	rename := func(ctx context.Context, id string) error {
		_, err := e.svc.UpdateProjectGroup(ctx, connect.NewRequest(&pb.UpdateProjectGroupRequest{GroupId: id, Name: ptr.Of("Renamed")}))
		return err
	}
	del := func(ctx context.Context, id string) error {
		_, err := e.svc.DeleteProjectGroup(ctx, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: id}))
		return err
	}

	t.Run("private: its creator alone", func(t *testing.T) {
		g, err := e.create(f.Owner, explicit("Mine", private, f.ProjectID))
		require.NoError(t, err)
		for _, ctx := range []context.Context{f.Viewer, f.Admin, f.Outsider} {
			_, err := e.get(ctx, g.GetId())
			assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
			assert.Equal(t, connect.CodeNotFound, svcerr.Code(rename(ctx, g.GetId())))
			assert.Equal(t, connect.CodeNotFound, svcerr.Code(del(ctx, g.GetId())))
		}
		require.NoError(t, rename(f.Owner, g.GetId()))
		// Sharing it with the org is creating an org group: an admin's act.
		_, err = e.svc.UpdateProjectGroup(f.Owner, connect.NewRequest(&pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Visibility: ptr.Of(orgWide)}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
		require.NoError(t, del(f.Owner, g.GetId()))
		_, err = e.get(f.Owner, g.GetId())
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	})

	t.Run("org: seen by members, changed by admins", func(t *testing.T) {
		_, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a member cannot create an org group")

		g, err := e.create(f.Admin, explicit("Team", orgWide, f.ProjectID))
		require.NoError(t, err)
		for _, ctx := range []context.Context{f.Owner, f.Viewer} {
			assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(rename(ctx, g.GetId())))
			assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(del(ctx, g.GetId())))
		}
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(rename(f.Outsider, g.GetId())))
		require.NoError(t, rename(f.Admin, g.GetId()))

		// An admin making it private takes it as their own.
		resp, err := e.svc.UpdateProjectGroup(f.Admin, connect.NewRequest(&pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Visibility: ptr.Of(private)}))
		require.NoError(t, err)
		assert.Equal(t, f.AdminID, resp.Msg.Group.GetCreatedByUserId())
		assert.Equal(t, private, resp.Msg.Group.GetVisibility())
		_, err = e.get(f.Owner, g.GetId())
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
		require.NoError(t, del(f.Admin, g.GetId()))
	})
}

// pausedGroupTx stops after authorization but before the transaction reads.
// The real transaction and row lock still run against the fixture database.
type pausedGroupTx struct {
	TxRunner
	entered chan struct{}
	resume  chan struct{}
}

func (p pausedGroupTx) RunTx(ctx context.Context, policy orm.TxPolicy, fn func(context.Context) error) error {
	close(p.entered)
	select {
	case <-p.resume:
	case <-ctx.Done():
		return ctx.Err()
	}
	return p.TxRunner.RunTx(ctx, policy, fn)
}

type groupAdmin struct{ authz.Membership }

func (groupAdmin) RoleFresh(context.Context, string, string) (string, bool, error) {
	return "admin", true, nil
}

func TestProjectGroupDeleteRejectsConcurrentPrivatization(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Admin, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)

	paused := pausedGroupTx{TxRunner: f.Repo.ORM(), entered: make(chan struct{}), resume: make(chan struct{})}
	deleting := *e.svc
	deleting.deps.Tx = paused
	ctx, cancel := context.WithCancel(f.Admin)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := deleting.DeleteProjectGroup(ctx, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: g.GetId()}))
		done <- err
	}()
	testkit.Receive(t, "delete has authorized the org group", paused.entered)

	// A second admin takes ownership while A's authorized delete is pending.
	other := f.ContextWith(f.OwnerID, groupAdmin{f.Membership})
	_, err = e.svc.UpdateProjectGroup(other, connect.NewRequest(&pb.UpdateProjectGroupRequest{
		GroupId: g.GetId(), Visibility: ptr.Of(private),
	}))
	require.NoError(t, err)
	close(paused.resume)
	err = testkit.Receive(t, "pending delete finishes", done)
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	kept, err := e.get(other, g.GetId())
	require.NoError(t, err)
	assert.Equal(t, f.OwnerID, kept.Group.GetCreatedByUserId())
	assert.Equal(t, private, kept.Group.GetVisibility())
}

func TestProjectGroupValidation(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	for name, req := range map[string]*pb.CreateProjectGroupRequest{
		"no name":           explicit("  ", private),
		"no visibility":     explicit("G", pb.ResourceVisibility_RESOURCE_VISIBILITY_UNSPECIFIED),
		"no membership":     {Name: "G", Visibility: private},
		"rule with members": {Name: "G", Visibility: private, Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE, TagRule: []string{"a:b"}, MemberProjectIds: []string{f.ProjectID}},
		"empty rule":        {Name: "G", Visibility: private, Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE},
		"malformed tag":     {Name: "G", Visibility: private, Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_TAG_RULE, TagRule: []string{"mobile"}},
		"members with rule": {Name: "G", Visibility: private, Membership: pb.ProjectGroupMembership_PROJECT_GROUP_MEMBERSHIP_EXPLICIT, TagRule: []string{"a:b"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := e.create(f.Owner, req)
			assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
		})
	}
}
