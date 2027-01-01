package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// fakeHostedApps is control-plane's ListApps: it answers apps or err, and
// records the bearer and org each call presented.
type fakeHostedApps struct {
	apps  []controlplane.HostedApp
	err   error
	calls []string
}

func (f *fakeHostedApps) ListHostedApps(_ context.Context, jwt, orgID string) ([]controlplane.HostedApp, error) {
	f.calls = append(f.calls, jwt+"@"+orgID)
	return f.apps, f.err
}

// withAppsFixture is viewertest's org (owner, viewer, outsider) plus the
// projects the Projects list joins with the org's apps.
type withAppsFixture struct {
	*viewertest.Fixture
	// SecretID is the owner's PRIVATE project in the org; its forge app
	// "secret-app" is hosted and its source remote points at it.
	SecretID string
	// ForkID is the viewer's own project: a fork of the shared one.
	ForkID string
	// ElsewhereID is the viewer's project in another org.
	ElsewhereID string
	// LegacyID is the viewer's project no daemon has scanned, known only by
	// its root forge.yaml name.
	LegacyID string
	// Apps is the org's apps, as control-plane lists them.
	Apps []controlplane.HostedApp
}

func newWithAppsFixture(t *testing.T) (*withAppsFixture, *db.TestDB) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := &withAppsFixture{Fixture: viewertest.New(t, repo)}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	suffix := strings.TrimPrefix(f.ProjectID, "shared-project-")
	f.SecretID, f.ForkID, f.ElsewhereID, f.LegacyID = "secret-"+suffix, "fork-"+suffix, "elsewhere-"+suffix, "legacy-"+suffix
	str := func(s string) *string { return &s }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := func(id, user, org, name string, lastActive time.Time, forgeName *string) {
		t.Helper()
		must(rowreads.Of(repo).CreateProject(ctx, &db.Project{
			ID: id, UserID: user, OrgID: &org, Name: name, Path: "/home/" + user + "/" + id,
			ForgeProjectName: forgeName, IsForge: forgeName != nil,
			CreatedAt: now, UpdatedAt: now, LastActive: lastActive,
		}))
	}
	repoWithApps := func(projectID, remote string, apps ...core.RepoForgeApp) {
		t.Helper()
		id := "repo-" + projectID
		must(rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: id, ProjectID: projectID, Name: projectID, RelativePath: "",
			RemoteURL: str(remote), CreatedAt: now, UpdatedAt: now}))
		must(rowreads.Of(repo).SetRepoForgeApps(ctx, id, apps, true))
	}

	// The shared project (viewertest's, the owner's): three forge.yamls.
	repoWithApps(f.ProjectID, "https://github.com/Acme/Shop.git",
		core.RepoForgeApp{Subpath: "", Name: "shop"},       // deployed from here: SOURCE
		core.RepoForgeApp{Subpath: "web", Name: "site"},    // deployed from elsewhere: NAME
		core.RepoForgeApp{Subpath: "tools", Name: "draft"}) // never deployed: NOT_HOSTED
	must(rowreads.Of(repo).UpsertProjectDaemon(ctx, f.ProjectID, "owner-laptop", "/home/owner/shared", nil))

	project(f.SecretID, f.OwnerID, viewertest.OrgID, "Secret project", now.Add(-time.Hour), nil)
	repoWithApps(f.SecretID, "git@github.com:acme/secret-repo.git", core.RepoForgeApp{Subpath: "", Name: "secret-app"})

	project(f.ForkID, f.ViewerID, viewertest.OrgID, "My fork", now.Add(time.Minute), nil)
	repoWithApps(f.ForkID, "git@github.com:viewer/shop.git", core.RepoForgeApp{Subpath: "", Name: "shop"})

	project(f.ElsewhereID, f.ViewerID, viewertest.OtherOrgID, "Globex thing", now.Add(time.Hour), nil)
	repoWithApps(f.ElsewhereID, "https://github.com/globex/thing.git", core.RepoForgeApp{Subpath: "", Name: "thing"})

	project(f.LegacyID, f.ViewerID, viewertest.OrgID, "Old one", now.Add(-2*time.Hour), str("legacy-app"))

	f.Apps = []controlplane.HostedApp{
		{Name: "shop", CreatedAt: now, Environments: []string{"prod"}, Sources: []controlplane.HostedAppSource{
			{Remote: "github.com/acme/shop", Subpath: "", Commit: "abc", LastSeenAt: now},
		}},
		{Name: "site", CreatedAt: now, HasStaticSite: true, Sources: []controlplane.HostedAppSource{
			{Remote: "github.com/acme/marketing", Subpath: "", LastSeenAt: now},
		}},
		{Name: "secret-app", CreatedAt: now, Sources: []controlplane.HostedAppSource{
			{Remote: "github.com/acme/secret-repo", Subpath: "", LastSeenAt: now},
		}},
		{Name: "legacy-app", CreatedAt: now},
	}
	return f, repo
}

// listWithApps calls ListProjectsWithApps as ctx's caller with bearer.
func listWithApps(t *testing.T, svc *Service, ctx context.Context, bearer string, org *string) (*reliantv1.ListProjectsWithAppsResponse, error) {
	t.Helper()
	req := connect.NewRequest(&reliantv1.ListProjectsWithAppsRequest{OrgId: org})
	req.Header().Set("Authorization", "Bearer "+bearer)
	resp, err := svc.ListProjectsWithApps(ctx, req)
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func byProjectID(resp *reliantv1.ListProjectsWithAppsResponse) map[string]*reliantv1.ProjectWithApps {
	out := map[string]*reliantv1.ProjectWithApps{}
	for _, p := range resp.GetProjects() {
		out[p.GetProject().GetId()] = p
	}
	return out
}

func appLinks(p *reliantv1.ProjectWithApps) string {
	var parts []string
	for _, a := range p.GetApps() {
		parts = append(parts, fmt.Sprintf("%s@%s:%s", a.GetName(), a.GetSubpath(),
			strings.TrimPrefix(a.GetLink().String(), "PROJECT_APP_LINK_")))
	}
	return strings.Join(parts, ",")
}

// A viewer's list: their own projects and the one shared with them, in the
// org only; another member's private project never appears and never links
// an app; the shared project comes in the viewer's shape.
func TestListProjectsWithApps_Viewer(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	apps := &fakeHostedApps{apps: f.Apps}
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo), Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(repo.ORM()), Orgs: f.Membership, Apps: apps})))
	org := viewertest.OrgID

	resp, err := listWithApps(t, svc, f.Viewer, "viewer-token", &org)
	if err != nil {
		t.Fatal(err)
	}
	if len(apps.calls) != 1 || apps.calls[0] != "viewer-token@"+viewertest.OrgID {
		t.Fatalf("control-plane calls %v, want the viewer's own bearer in the org", apps.calls)
	}
	if resp.GetOrgId() != viewertest.OrgID || resp.GetHostedAppsState() != reliantv1.HostedAppsState_HOSTED_APPS_STATE_OK {
		t.Fatalf("org %q state %v", resp.GetOrgId(), resp.GetHostedAppsState())
	}

	var order []string
	for _, p := range resp.GetProjects() {
		order = append(order, p.GetProject().GetId())
	}
	if want := []string{f.ForkID, f.ProjectID, f.LegacyID}; strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("projects %v, want %v (most recently active first; not the private one, not another org's)", order, want)
	}
	got := byProjectID(resp)

	shared := got[f.ProjectID]
	if !shared.GetProject().GetViewerAccess() || shared.GetProject().GetPath() != "" {
		t.Fatalf("shared project for a viewer: viewer_access %v path %q", shared.GetProject().GetViewerAccess(), shared.GetProject().GetPath())
	}
	if len(shared.GetCheckouts()) != 0 {
		t.Fatalf("a viewer sees the owner's checkouts: %v", shared.GetCheckouts())
	}
	for _, r := range shared.GetRepos() {
		if r.GetRemote() != "" || r.GetName() == "" {
			t.Fatalf("viewer's repo summary %+v: want name and path, no remote", r)
		}
	}
	if links := appLinks(shared); links != "shop@:SOURCE,draft@tools:NOT_HOSTED,site@web:NAME" {
		t.Fatalf("shared project's apps %s", links)
	}
	if links := appLinks(got[f.ForkID]); links != "shop@:NAME" {
		t.Fatalf("a fork's apps %s, want a name match only", links)
	}
	if links := appLinks(got[f.LegacyID]); links != "legacy-app@:NAME" {
		t.Fatalf("an unscanned project's apps %s, want its legacy forge name", links)
	}

	var unlinked []string
	for _, a := range resp.GetUnlinkedApps() {
		unlinked = append(unlinked, a.GetName())
	}
	if strings.Join(unlinked, ",") != "secret-app" {
		t.Fatalf("unlinked %v, want the private project's app alone", unlinked)
	}
	// Nothing about the private project leaks: not its id, name or path.
	body, err := protojson.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{f.SecretID, "Secret project", "/home/" + f.OwnerID, f.ElsewhereID, "Globex thing"} {
		if strings.Contains(string(body), leak) {
			t.Fatalf("the viewer's list carries %q:\n%s", leak, body)
		}
	}
}

// The owner's list, with no org named, is their default org's: their own
// projects with remotes and checkouts.
func TestListProjectsWithApps_OwnerDefaultOrg(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	apps := &fakeHostedApps{apps: f.Apps}
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo), Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(repo.ORM()), Orgs: f.Membership, Apps: apps})))

	resp, err := listWithApps(t, svc, f.Owner, "owner-token", nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetOrgId() != viewertest.OrgID || len(apps.calls) != 1 || apps.calls[0] != "owner-token@"+viewertest.OrgID {
		t.Fatalf("org %q calls %v, want the owner's default org", resp.GetOrgId(), apps.calls)
	}
	got := byProjectID(resp)
	if len(got) != 2 || got[f.ProjectID] == nil || got[f.SecretID] == nil {
		t.Fatalf("owner's projects %v", got)
	}
	shared := got[f.ProjectID]
	if shared.GetProject().GetViewerAccess() || shared.GetProject().GetPath() == "" {
		t.Fatalf("owner reads their own project as a viewer: %+v", shared.GetProject())
	}
	if len(shared.GetRepos()) != 1 || shared.GetRepos()[0].GetRemote() != "github.com/Acme/Shop" {
		t.Fatalf("owner's repos %+v, want the canonical remote", shared.GetRepos())
	}
	if len(shared.GetCheckouts()) != 1 || shared.GetCheckouts()[0].GetDaemonId() != "owner-laptop" ||
		shared.GetCheckouts()[0].GetInstallState() != reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED {
		t.Fatalf("owner's checkouts %+v", shared.GetCheckouts())
	}
	if links := appLinks(got[f.SecretID]); links != "secret-app@:SOURCE" {
		t.Fatalf("owner's private project's apps %s", links)
	}
	if h := got[f.SecretID].GetApps()[0].GetHosted(); h.GetName() != "secret-app" || len(h.GetSources()) != 1 {
		t.Fatalf("hosted %+v", h)
	}
	var unlinked []string
	for _, a := range resp.GetUnlinkedApps() {
		unlinked = append(unlinked, a.GetName())
	}
	if strings.Join(unlinked, ",") != "legacy-app" {
		t.Fatalf("owner's unlinked %v, want the app only the viewer's project holds", unlinked)
	}
}

// Deleting a project takes the apps it held that have no environment left out
// of the list with it, for every member: such an app is not listed again as an
// app without code, under the name the project just had, while the delete can
// be restored. Restoring it links the app to the project again, and the others
// see it as before.
func TestListProjectsWithApps_DeletedProjectsAppsLeaveWithIt(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	apps := &fakeHostedApps{apps: f.Apps}
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo), Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(repo.ORM()), Orgs: f.Membership, Apps: apps,
		Purges: projectpurge.New(projectpurge.Deps{DB: repo.ORM()})})))
	org := viewertest.OrgID
	unlinkedOf := func(ctx context.Context, bearer string) (string, *reliantv1.ListProjectsWithAppsResponse) {
		t.Helper()
		resp, err := listWithApps(t, svc, ctx, bearer, &org)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, a := range resp.GetUnlinkedApps() {
			names = append(names, a.GetName())
		}
		return strings.Join(names, ","), resp
	}

	if _, err := svc.DeleteProject(f.Owner, connect.NewRequest(&reliantv1.DeleteProjectRequest{ProjectId: f.SecretID})); err != nil {
		t.Fatal(err)
	}
	unlinked, resp := unlinkedOf(f.Owner, "owner-token")
	if got := byProjectID(resp); got[f.SecretID] != nil || got[f.ProjectID] == nil {
		t.Fatalf("owner's projects after the delete %v, want the deleted one gone", got)
	}
	if unlinked != "legacy-app" {
		t.Fatalf("owner's unlinked after deleting the project %v, want its app gone with it (only legacy-app)", unlinked)
	}
	if unlinked, _ := unlinkedOf(f.Viewer, "viewer-token"); unlinked != "" {
		t.Fatalf("viewer's unlinked %v, want the deleted project's app gone for a colleague too", unlinked)
	}

	if _, err := svc.RestoreProject(f.Owner, connect.NewRequest(&reliantv1.RestoreProjectRequest{ProjectId: f.SecretID})); err != nil {
		t.Fatal(err)
	}
	unlinked, resp = unlinkedOf(f.Owner, "owner-token")
	if links := appLinks(byProjectID(resp)[f.SecretID]); links != "secret-app@:SOURCE" || unlinked != "legacy-app" {
		t.Fatalf("after the restore: project apps %q unlinked %q, want secret-app linked again", links, unlinked)
	}
	if unlinked, _ := unlinkedOf(f.Viewer, "viewer-token"); unlinked != "secret-app" {
		t.Fatalf("viewer's unlinked after the restore %v, want the org's app listed as before the delete", unlinked)
	}
}

// scheduledAppsDeps is every dep ListProjectsWithApps and DeleteProject read,
// real stores over repo, with apps as the org's control plane.
func scheduledAppsDeps(t *testing.T, f *withAppsFixture, repo *db.TestDB, apps HostedApps) Deps {
	t.Helper()
	o := repo.ORM()
	return Deps{
		Logger: testkit.Logger(t), Config: &config.Config{},
		Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo),
		ProjectRows: store.NewProjectExtStore(o), Machines: store.NewDaemonExtStore(o), Repos: store.NewRepoExtStore(o),
		Lookups: store.NewProjectExtStore(o), Installs: store.NewProjectDaemonExtStore(o),
		Detachments: store.NewProjectDaemonDetachmentExtStore(o), ProjectConfigs: store.NewProjectConfigExtStore(o),
		Ledger: store.NewProjectOrgMoveExtStore(o), Purges: projectpurge.New(projectpurge.Deps{DB: o}),
		Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(o), Orgs: f.Membership, Apps: apps,
		AppLinks: store.NewProjectHostedAppLinkExtStore(o),
	}
}

// An app scheduled for deletion stays in the list, where a released client
// reaches its Cancel deletion, marked with purge_after wherever it is listed
// (an app-only row, or a project's chip) so a current client lists it apart.
// A live app and a never-deployed one carry no mark, and neither does any
// app from a control plane that predates the field: the list is today's.
func TestListProjectsWithApps_ScheduledForDeletion(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	now := time.Now().UTC().Truncate(time.Second)
	purge := now.Add(7 * 24 * time.Hour)
	deployed := now.Add(-time.Hour)
	org := viewertest.OrgID
	appsWith := func(marked bool) []controlplane.HostedApp {
		out := make([]controlplane.HostedApp, 0, len(f.Apps)+2)
		for _, a := range f.Apps {
			switch a.Name {
			case "shop": // linked to the fork and the shared project; live
				a.LastDeployedAt = &deployed
			case "secret-app", "site": // app-only, and a project's NAME chip; both scheduled
				if marked {
					a.PurgeAfter = &purge
				}
			}
			out = append(out, a)
		}
		idle := controlplane.HostedApp{Name: "idle", CreatedAt: now} // app-only, never deployed
		gone := controlplane.HostedApp{Name: "gone", CreatedAt: now, LastDeployedAt: &deployed}
		if marked {
			gone.PurgeAfter = &purge
		}
		return append(out, idle, gone)
	}
	list := func(apps []controlplane.HostedApp) *reliantv1.ListProjectsWithAppsResponse {
		t.Helper()
		svc := NewTestProject(t, WithProjectDeps(scheduledAppsDeps(t, f, repo, &fakeHostedApps{apps: apps})))
		resp, err := listWithApps(t, svc, f.Viewer, "viewer-token", &org)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	marks := func(resp *reliantv1.ListProjectsWithAppsResponse) string {
		var parts []string
		for _, a := range resp.GetUnlinkedApps() {
			parts = append(parts, fmt.Sprintf("%s=%s", a.GetName(), a.GetPurgeAfter()))
		}
		for _, a := range byProjectID(resp)[f.ProjectID].GetApps() {
			if a.GetHosted() != nil {
				parts = append(parts, fmt.Sprintf("chip:%s=%s", a.GetName(), a.GetHosted().GetPurgeAfter()))
			}
		}
		return strings.Join(parts, ",")
	}

	at := purge.Format(time.RFC3339)
	resp := list(appsWith(true))
	if got, want := marks(resp), "secret-app="+at+",idle=,gone="+at+",chip:shop=,chip:site="+at; got != want {
		t.Fatalf("marks %s\nwant  %s", got, want)
	}
	for _, a := range resp.GetUnlinkedApps() {
		if (a.GetName() == "idle") != (a.PurgeAfter == nil) {
			t.Fatalf("%s: purge_after set %v", a.GetName(), a.PurgeAfter != nil)
		}
	}

	// An older control plane sends no purge_after: the same rows, unmarked.
	old := list(appsWith(false))
	if got, want := marks(old), "secret-app=,idle=,gone=,chip:shop=,chip:site="; got != want {
		t.Fatalf("an older control plane's marks %s, want %s", got, want)
	}
	for _, a := range old.GetUnlinkedApps() {
		if a.PurgeAfter != nil {
			t.Fatalf("an older control plane's %s carries purge_after", a.GetName())
		}
	}
}

// A deleted project's app that still has an environment is running, and one
// scheduled for deletion is where Cancel deletion is reached: neither is
// hidden from anyone, the person who deleted the project included.
func TestListProjectsWithApps_DeletedProjectKeepsRunningAndScheduledApps(t *testing.T) {
	purge := time.Now().UTC().Truncate(time.Second).Add(7 * 24 * time.Hour)
	for _, tc := range []struct {
		name      string
		change    func(*controlplane.HostedApp)
		wantPurge string
	}{
		{name: "a live environment", change: func(a *controlplane.HostedApp) { a.Environments = []string{"prod"} }},
		{name: "scheduled for deletion", change: func(a *controlplane.HostedApp) { a.PurgeAfter = &purge }, wantPurge: purge.Format(time.RFC3339)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, repo := newWithAppsFixture(t)
			apps := append([]controlplane.HostedApp{}, f.Apps...)
			for i := range apps {
				if apps[i].Name == "secret-app" {
					tc.change(&apps[i])
				}
			}
			svc := NewTestProject(t, WithProjectDeps(scheduledAppsDeps(t, f, repo, &fakeHostedApps{apps: apps})))
			deleteProject(t, svc, f.Owner, f.SecretID)
			for who, ctx := range map[string]context.Context{"the deleter": f.Owner, "a colleague": f.Viewer} {
				app := unlinkedApp(t, svc, ctx, "secret-app")
				if app == nil || app.GetPurgeAfter() != tc.wantPurge {
					t.Errorf("%s's secret-app %v, want it listed with purge_after %q", who, app, tc.wantPurge)
				}
			}
		})
	}
}

// What a colleague is still offered after a project is deleted: an app another
// live project holds, even one they cannot read; an app only a nested
// repository of the deleted folder names; and an app only a deleted project of
// another org names.
func TestListProjectsWithApps_DeletedProjectsAppsThatStayListed(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	addProject := func(t *testing.T, repo *db.TestDB, id, user string, repos map[string]string) {
		t.Helper()
		ctx := context.Background()
		org := viewertest.OrgID
		if err := rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: id, UserID: user, OrgID: &org, Name: id,
			Path: "/home/" + user + "/" + id, CreatedAt: now, UpdatedAt: now, LastActive: now}); err != nil {
			t.Fatal(err)
		}
		for path, app := range repos {
			repoID := "repo-" + id + "-" + path
			if err := rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: repoID, ProjectID: id, Name: path, RelativePath: path,
				CreatedAt: now, UpdatedAt: now}); err != nil {
				t.Fatal(err)
			}
			if err := rowreads.Of(repo).SetRepoForgeApps(ctx, repoID, []core.RepoForgeApp{{Name: app}}, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	service := func(t *testing.T, f *withAppsFixture, repo *db.TestDB, extra ...string) *Service {
		apps := append([]controlplane.HostedApp{}, f.Apps...)
		for _, name := range extra {
			apps = append(apps, controlplane.HostedApp{Name: name, CreatedAt: now})
		}
		return NewTestProject(t, WithProjectDeps(scheduledAppsDeps(t, f, repo, &fakeHostedApps{apps: apps})))
	}

	t.Run("another member's private project names it", func(t *testing.T) {
		f, repo := newWithAppsFixture(t)
		addProject(t, repo, "also-"+f.SecretID, "third-"+f.SecretID, map[string]string{"": "secret-app"})
		svc := service(t, f, repo)
		deleteProject(t, svc, f.Owner, f.SecretID)
		if unlinkedApp(t, svc, f.Viewer, "secret-app") == nil {
			t.Fatal("secret-app left the list while another live project holds it")
		}
	})

	t.Run("a nested repository of the deleted folder names it", func(t *testing.T) {
		f, repo := newWithAppsFixture(t)
		folder := "folder-" + f.SecretID
		addProject(t, repo, folder, f.OwnerID, map[string]string{"services/a": "nested-app", "services/b": "other-app"})
		svc := service(t, f, repo, "nested-app")
		deleteProject(t, svc, f.Owner, folder)
		if unlinkedApp(t, svc, f.Viewer, "nested-app") == nil {
			t.Fatal("deleting a parent folder hid an app only a nested repository names")
		}
		if unlinkedApp(t, svc, f.Owner, "nested-app") != nil {
			t.Fatal("the deleter is offered an app of the folder they deleted")
		}
	})

	t.Run("a deleted project of another org names it", func(t *testing.T) {
		f, repo := newWithAppsFixture(t)
		if err := rowreads.Of(repo).SetRepoForgeApps(context.Background(), "repo-"+f.ElsewhereID,
			[]core.RepoForgeApp{{Name: "thing"}, {Subpath: "x", Name: "abroad-app"}}, true); err != nil {
			t.Fatal(err)
		}
		svc := service(t, f, repo, "abroad-app")
		// The viewer has left that org, so no rpc of theirs deletes it.
		if _, err := repo.ORM().Bun().NewRaw(`UPDATE projects SET delete_after = ?1, deleted_by = user_id WHERE id = ?0`,
			f.ElsewhereID, now.Add(7*24*time.Hour)).Exec(context.Background()); err != nil {
			t.Fatal(err)
		}
		for who, ctx := range map[string]context.Context{"its owner": f.Viewer, "a colleague": f.Owner} {
			if unlinkedApp(t, svc, ctx, "abroad-app") == nil {
				t.Errorf("%s no longer sees the org's app a deleted project of another org names", who)
			}
		}
	})
}

// failingDeletedAppsRead is the real link store with the deleted projects'
// read failing.
type failingDeletedAppsRead struct{ HostedAppLinks }

func (failingDeletedAppsRead) AppsOnlyDeletedProjectsHold(context.Context, string, []string) ([]string, error) {
	return nil, errors.New("database unavailable")
}

// Without the read of the deleted projects' apps the list is not failed and
// drops nothing for a colleague, and says so once.
func TestListProjectsWithApps_DeletedProjectsAppsReadUnavailable(t *testing.T) {
	for name, links := range map[string]func(HostedAppLinks) HostedAppLinks{
		"the read fails":    func(l HostedAppLinks) HostedAppLinks { return failingDeletedAppsRead{l} },
		"no app link store": func(HostedAppLinks) HostedAppLinks { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			f, repo := newWithAppsFixture(t)
			deps := scheduledAppsDeps(t, f, repo, &fakeHostedApps{apps: f.Apps})
			deps.AppLinks = links(store.NewProjectHostedAppLinkExtStore(repo.ORM()))
			svc := NewTestProject(t, WithProjectDeps(deps))
			deleteProject(t, svc, f.Owner, f.SecretID)

			var logs bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn})))
			defer slog.SetDefault(prev)
			if unlinkedApp(t, svc, f.Viewer, "secret-app") == nil {
				t.Fatal("the app left the list without the read that says to drop it")
			}
			if got := strings.Count(logs.String(), "stay listed"); got != 1 {
				t.Fatalf("%d warnings, want 1:\n%s", got, logs.String())
			}
		})
	}
}

func deleteProject(t *testing.T, svc *Service, ctx context.Context, projectID string) {
	t.Helper()
	if _, err := svc.DeleteProject(ctx, connect.NewRequest(&reliantv1.DeleteProjectRequest{ProjectId: projectID})); err != nil {
		t.Fatal(err)
	}
}

// unlinkedApp is the org's app-only row named name as ctx's caller lists it;
// nil when it is not listed.
func unlinkedApp(t *testing.T, svc *Service, ctx context.Context, name string) *reliantv1.HostedApp {
	t.Helper()
	org := viewertest.OrgID
	resp, err := listWithApps(t, svc, ctx, "token", &org)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range resp.GetUnlinkedApps() {
		if a.GetName() == name {
			return a
		}
	}
	return nil
}

// An org the caller is not a member of is refused, named or forged, before
// anything is read from control-plane.
func TestListProjectsWithApps_NotAMember(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	apps := &fakeHostedApps{apps: f.Apps}
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo), Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(repo.ORM()), Orgs: f.Membership, Apps: apps})))
	acme, globex, forged := viewertest.OrgID, viewertest.OtherOrgID, "org-that-does-not-exist"

	for name, call := range map[string]func() error{
		"the outsider names the org":   func() error { _, err := listWithApps(t, svc, f.Outsider, "x", &acme); return err },
		"the viewer names another org": func() error { _, err := listWithApps(t, svc, f.Viewer, "x", &globex); return err },
		"a forged org id":              func() error { _, err := listWithApps(t, svc, f.Viewer, "x", &forged); return err },
	} {
		if err := call(); svcerr.Code(err) != connect.CodePermissionDenied {
			t.Errorf("%s: %v, want PermissionDenied", name, err)
		}
	}
	if len(apps.calls) != 0 {
		t.Fatalf("control-plane was asked %v for a refused list", apps.calls)
	}
}

// Control-plane refusing or failing never fails the list: projects still
// list, their apps unlinked, and the state says why.
func TestListProjectsWithApps_HostedAppsUnreadable(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	org := viewertest.OrgID
	for _, tc := range []struct {
		name string
		apps HostedApps
		want reliantv1.HostedAppsState
	}{
		{"no deploy:read", &fakeHostedApps{err: fmt.Errorf("%w: permission_denied", controlplane.ErrHostedAppsDenied)}, reliantv1.HostedAppsState_HOSTED_APPS_STATE_NO_ACCESS},
		// A refusal that came with apps anyway (a misbehaving adapter or
		// control plane) still discloses none of them: the denied result
		// is never read, so no hosted metadata, no app-only rows, and a
		// link that is the same NOT_HOSTED whether or not the app exists.
		{"no deploy:read, apps returned anyway", &fakeHostedApps{apps: f.Apps, err: fmt.Errorf("%w: permission_denied", controlplane.ErrHostedAppsDenied)}, reliantv1.HostedAppsState_HOSTED_APPS_STATE_NO_ACCESS},
		{"unreachable, apps returned anyway", &fakeHostedApps{apps: f.Apps, err: errors.New("502 bad gateway")}, reliantv1.HostedAppsState_HOSTED_APPS_STATE_UNAVAILABLE},
		{"unreachable", &fakeHostedApps{err: errors.New("dial tcp: connection refused")}, reliantv1.HostedAppsState_HOSTED_APPS_STATE_UNAVAILABLE},
		{"no control plane", nil, reliantv1.HostedAppsState_HOSTED_APPS_STATE_UNAVAILABLE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewTestProject(t, WithProjectDeps(withStores(Deps{
				Logger: testkit.Logger(t), Config: &config.Config{},
				Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo),
				ProjectRows:    store.NewProjectExtStore(repo.ORM()),
				Machines:       store.NewDaemonExtStore(repo.ORM()),
				Repos:          store.NewRepoExtStore(repo.ORM()),
				Lookups:        store.NewProjectExtStore(repo.ORM()),
				Installs:       store.NewProjectDaemonExtStore(repo.ORM()),
				Detachments:    store.NewProjectDaemonDetachmentExtStore(repo.ORM()),
				ProjectConfigs: &MockProjectConfigs{}, Ledger: &MockMoveLedger{},
				Purges:   &MockProjectPurges{},
				Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(repo.ORM()),
				Orgs: f.Membership, Apps: tc.apps,
			})))
			resp, err := listWithApps(t, svc, f.Viewer, "viewer-token", &org)
			if err != nil {
				t.Fatal(err)
			}
			if resp.GetHostedAppsState() != tc.want || len(resp.GetProjects()) != 3 || len(resp.GetUnlinkedApps()) != 0 {
				t.Fatalf("state %v, %d projects, %d unlinked", resp.GetHostedAppsState(), len(resp.GetProjects()), len(resp.GetUnlinkedApps()))
			}
			if links := appLinks(byProjectID(resp)[f.ProjectID]); links != "shop@:NOT_HOSTED,draft@tools:NOT_HOSTED,site@web:NOT_HOSTED" {
				t.Fatalf("apps %s, want every one NOT_HOSTED", links)
			}
			for _, p := range resp.GetProjects() {
				for _, a := range p.GetApps() {
					if a.GetHosted() != nil || a.GetLink() != reliantv1.ProjectAppLink_PROJECT_APP_LINK_NOT_HOSTED {
						t.Fatalf("project %s app %s: link %v hosted %v, want NOT_HOSTED and no hosted metadata", p.GetProject().GetId(), a.GetName(), a.GetLink(), a.GetHosted())
					}
				}
			}
		})
	}
}

// Every hosted app belongs to a project: an app a listed project owns by its
// stored link is listed under it (owns), with repo_id "" when no forge.yaml
// of it names the app, and is no longer an app without code; a deleted
// project's owned app leaves the list with it; a link of a project in
// another org is no link; and a caller who cannot read the org's apps
// learns none from a link.
func TestListProjectsWithApps_OwnedApps(t *testing.T) {
	f, repo := newWithAppsFixture(t)
	ctx := context.Background()
	now := time.Now().UTC()
	org := viewertest.OrgID
	trashID := "trash-" + f.ForkID
	if err := rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: trashID, UserID: f.ViewerID, OrgID: &org, Name: "Trash",
		Path: "/home/" + f.ViewerID + "/trash", CreatedAt: now, UpdatedAt: now, LastActive: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.ORM().Bun().NewRaw(`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES
		(?0, 'orphan', ?1, 'created', true), (?0, 'shop', ?2, 'remote', false), (?0, 'trash-app', ?3, 'created', true),
		(?0, 'foreign-app', ?4, 'name', false)`, org, f.ForkID, f.ProjectID, trashID, f.ElsewhereID).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	hosted := append(append([]controlplane.HostedApp{}, f.Apps...),
		controlplane.HostedApp{Name: "orphan", CreatedAt: now, Sources: []controlplane.HostedAppSource{
			{Remote: "github.com/viewer/shop", Subpath: "apps/orphan", LastSeenAt: now}}},
		controlplane.HostedApp{Name: "trash-app", CreatedAt: now},
		controlplane.HostedApp{Name: "foreign-app", CreatedAt: now})
	service := func(apps HostedApps) *Service {
		o := repo.ORM()
		return NewTestProject(t, WithProjectDeps(Deps{
			Logger: testkit.Logger(t), Config: &config.Config{},
			Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(repo),
			ProjectRows: store.NewProjectExtStore(o), Machines: store.NewDaemonExtStore(o), Repos: store.NewRepoExtStore(o),
			Lookups: store.NewProjectExtStore(o), Installs: store.NewProjectDaemonExtStore(o),
			Detachments: store.NewProjectDaemonDetachmentExtStore(o), ProjectConfigs: store.NewProjectConfigExtStore(o),
			Ledger: store.NewProjectOrgMoveExtStore(o), Purges: projectpurge.New(projectpurge.Deps{DB: o}),
			Projects: projectaccesstest.For(repo), Shared: store.NewShareEventExtStore(o), Orgs: f.Membership, Apps: apps,
			AppLinks: store.NewProjectHostedAppLinkExtStore(o),
		}))
	}
	svc := service(&fakeHostedApps{apps: hosted})
	if _, err := svc.DeleteProject(f.Viewer, connect.NewRequest(&reliantv1.DeleteProjectRequest{ProjectId: trashID})); err != nil {
		t.Fatal(err)
	}

	resp, err := listWithApps(t, svc, f.Viewer, "viewer-token", &org)
	if err != nil {
		t.Fatal(err)
	}
	got := byProjectID(resp)
	owns := func(p *reliantv1.ProjectWithApps) string {
		var parts []string
		for _, a := range p.GetApps() {
			parts = append(parts, fmt.Sprintf("%s:%v:%q", a.GetName(), a.GetOwns(), a.GetRepoId()))
		}
		return strings.Join(parts, ",")
	}
	if links := appLinks(got[f.ForkID]); links != "shop@:NAME,orphan@:SOURCE" {
		t.Fatalf("the fork's apps %s, want its owned app linked by its own remote", links)
	}
	if o := owns(got[f.ForkID]); o != `shop:false:"repo-`+f.ForkID+`",orphan:true:""` {
		t.Fatalf("the fork's apps %s", o)
	}
	if h := got[f.ForkID].GetApps()[1].GetHosted(); h.GetName() != "orphan" {
		t.Fatalf("the owned app's hosted %+v", h)
	}
	if links := appLinks(got[f.ProjectID]); links != "shop@:SOURCE,draft@tools:NOT_HOSTED,site@web:NAME" {
		t.Fatalf("the shared project's apps %s, want no extra row for the app it names and owns", links)
	}
	if a := got[f.ProjectID].GetApps()[0]; a.GetName() != "shop" || !a.GetOwns() {
		t.Fatalf("the shared project's shop %+v, want it owned", a)
	}
	var unlinked []string
	for _, a := range resp.GetUnlinkedApps() {
		unlinked = append(unlinked, a.GetName())
	}
	if strings.Join(unlinked, ",") != "secret-app,foreign-app" {
		t.Fatalf("unlinked %v: want the private project's app, and the app linked to a project of another org", unlinked)
	}

	// No deploy:read: nothing is learnt from a link.
	resp, err = listWithApps(t, service(&fakeHostedApps{err: fmt.Errorf("%w: denied", controlplane.ErrHostedAppsDenied)}), f.Viewer, "viewer-token", &org)
	if err != nil {
		t.Fatal(err)
	}
	if o := owns(byProjectID(resp)[f.ForkID]); o != `shop:false:"repo-`+f.ForkID+`"` {
		t.Fatalf("the fork's apps without deploy:read %s", o)
	}
}
