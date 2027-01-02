// Copyright (c) 2025 Reliant Labs
package repo

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// pinRecorder is a PinnedSender that records which entry point a command
// took, and answers repo.discover with a canned result or error.
type pinRecorder struct {
	discovered []map[string]any
	err        error

	defaultCalls int
	pinnedTo     []string
	paths        []string
	users        []string
}

func (p *pinRecorder) answer() ([]byte, error) {
	if p.err != nil {
		return nil, p.err
	}
	return json.Marshal(map[string]any{"discovered": p.discovered})
}

func (p *pinRecorder) SendDaemonCommand(_ context.Context, userID, _ string, _ []byte, _ int32) ([]byte, error) {
	p.users = append(p.users, userID)
	p.defaultCalls++
	return p.answer()
}

func (p *pinRecorder) SendDaemonCommandToDaemon(_ context.Context, userID, daemonID, _ string, payload []byte, _ int32) ([]byte, error) {
	p.users = append(p.users, userID)
	p.pinnedTo = append(p.pinnedTo, daemonID)
	var req struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(payload, &req)
	p.paths = append(p.paths, req.Path)
	return p.answer()
}

// memAdoptStore is an in-memory AdoptStore over MockAdoptStore.
func memAdoptStore() (*MockAdoptStore, *[]*core.Repo) {
	var rows []*core.Repo
	return &MockAdoptStore{
		GetRepoByProjectAndPathFunc: func(_ context.Context, projectID, rel string) (*core.Repo, error) {
			for _, r := range rows {
				if r.ProjectID == projectID && r.RelativePath == rel {
					return r, nil
				}
			}
			return nil, errors.New("not found")
		},
		CreateRepoFunc: func(_ context.Context, r *core.Repo) error {
			rows = append(rows, r)
			return nil
		},
		ListReposByProjectFunc: func(context.Context, string) ([]*core.Repo, error) {
			return rows, nil
		},
		UpdateProjectFunc: func(context.Context, *db.Project, string) error { return nil },
	}, &rows
}

func adoptProject() *db.Project {
	return &db.Project{ID: "p1", UserID: "u1", Name: "control-plane", Path: "/Users/owner/src/control-plane"}
}

// checkoutPath is the project's checkout on the machine asked, which is not
// where the project was created (adoptProject's Path).
const checkoutPath = "/home/workspace/projects/control-plane"

// Discovery acts as the user it is given.
func TestDiscovery_AsksAsTheUserItIsGiven(t *testing.T) {
	t.Parallel()
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "web", "name": "web"}}}
	store, _ := memAdoptStore()
	project := adoptProject()

	repos, err := AdoptFromDaemon(context.Background(), store, OnDaemon(router, "m"), "u-acting", project, checkoutPath)
	require.NoError(t, err)
	RefreshFromDaemon(context.Background(), store, OnDaemon(router, ""), "u-acting", project, checkoutPath, repos)

	assert.Equal(t, []string{"u-acting", "u-acting"}, router.users)
}

// The project's checkout lives on one machine; default resolution prefers a
// connected local daemon, which has no checkout at the cloud path. Adoption
// must ask the machine it is bound to.
func TestAdoptFromDaemon_AsksTheBoundMachine(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "", "name": "control-plane", "remote_url": "https://github.com/acme/cp.git"}}}
	store, rows := memAdoptStore()
	project := adoptProject()

	repos, err := AdoptFromDaemon(context.Background(), store, OnDaemon(router, "cloud-machine"), project.UserID, project, checkoutPath)
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.Equal(t, "", repos[0].RelativePath)
	assert.Equal(t, []string{"cloud-machine"}, router.pinnedTo)
	assert.Equal(t, []string{checkoutPath}, router.paths, "the machine is asked about ITS checkout, never projects.path")
	assert.Zero(t, router.defaultCalls, "a bound adoption never falls back to default resolution")
	require.Len(t, *rows, 1)
	assert.True(t, project.IsGitRepo)
}

func TestAdoptFromDaemon_UnboundUsesDefaultResolution(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "api"}}}
	store, _ := memAdoptStore()

	repos, err := AdoptFromDaemon(context.Background(), store, OnDaemon(router, ""), adoptProject().UserID, adoptProject(), checkoutPath)
	require.NoError(t, err)
	require.Len(t, repos, 1)
	assert.Equal(t, "api", repos[0].Name)
	assert.Equal(t, 1, router.defaultCalls)
	assert.Empty(t, router.pinnedTo)
}

// A machine that could not answer is not a machine that found nothing: the
// caller must be able to tell the two apart, or a real repo is reported as
// "no git repos".
func TestAdoptFromDaemon_DiscoverFailureIsAnError(t *testing.T) {
	cause := errors.New("daemon command repo.discover: nats: no responders available for request")
	router := &pinRecorder{err: cause}
	store, rows := memAdoptStore()

	repos, err := AdoptFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath)
	require.Error(t, err)
	assert.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), "/home/workspace/projects/control-plane")
	assert.Nil(t, repos)
	assert.Empty(t, *rows)
}

func TestAdoptFromDaemon_NothingOnDiskIsNoErrorAndNoRepos(t *testing.T) {
	router := &pinRecorder{}
	store, rows := memAdoptStore()

	repos, err := AdoptFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath)
	require.NoError(t, err)
	assert.Empty(t, repos)
	assert.Empty(t, *rows)
}

// registeredNested is a multi-repo project's registry: reliant and forge,
// registered when the project was created.
func registeredNested(t *testing.T, store *MockAdoptStore) []*core.Repo {
	t.Helper()
	var out []*core.Repo
	for _, rel := range []string{"reliant", "forge"} {
		r := &core.Repo{ID: "id-" + rel, ProjectID: "p1", Name: rel, RelativePath: rel}
		require.NoError(t, store.CreateRepo(context.Background(), r))
		out = append(out, r)
	}
	return out
}

// A repository cloned beside the others after the project was created (the
// prod report: landing-page next to reliant and forge) is registered when a
// workspace is made, from the machine it is made on, and checked out with
// the rest.
func TestRefreshFromDaemon_RegistersANestedRepoClonedLater(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{
		{"relative_path": "forge", "name": "forge"},
		{"relative_path": "landing-page", "name": "landing-page", "remote_url": "https://github.com/acme/landing-page.git"},
		{"relative_path": "reliant", "name": "reliant"},
	}}
	store, rows := memAdoptStore()
	registered := registeredNested(t, store)

	repos := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "cloud-machine"), adoptProject().UserID, adoptProject(), checkoutPath, registered)
	require.Len(t, repos, 3)
	assert.Equal(t, registered, repos[:2], "the registered repos keep their rows and order")
	added := repos[2]
	assert.Equal(t, "landing-page", added.RelativePath)
	assert.Equal(t, "landing-page", added.Name)
	require.NotNil(t, added.RemoteURL)
	assert.Equal(t, "https://github.com/acme/landing-page.git", *added.RemoteURL)
	assert.Equal(t, []string{"cloud-machine"}, router.pinnedTo, "asked the machine the workspace goes on")
	assert.Equal(t, []string{checkoutPath}, router.paths)
	require.Len(t, *rows, 3, "registered once, so the next workspace and every tool's repo parameter know it")

	// The next workspace adds nothing more.
	again := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "cloud-machine"), adoptProject().UserID, adoptProject(), checkoutPath, repos)
	assert.Len(t, again, 3)
	assert.Len(t, *rows, 3)
}

// A repository another workspace registered after the caller read its list
// is checked out too, from its existing row: never registered twice.
func TestRefreshFromDaemon_TakesARowRegisteredMeanwhile(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "reliant"}, {"relative_path": "status"}}}
	store, rows := memAdoptStore()
	registered := registeredNested(t, store)
	meanwhile := &core.Repo{ID: "id-status", ProjectID: "p1", Name: "status", RelativePath: "status"}
	require.NoError(t, store.CreateRepo(context.Background(), meanwhile))

	repos := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath, registered)
	require.Len(t, repos, 3)
	assert.Same(t, meanwhile, repos[2])
	assert.Len(t, *rows, 3)
}

func TestRefreshFromDaemon_IsolatesTenants(t *testing.T) {
	for _, daemonID := range []string{"", "target-machine"} {
		t.Run("daemon="+daemonID, func(t *testing.T) {
			ctx := context.Background()
			foreignProject := adoptProject()
			project := &db.Project{ID: "p2", UserID: "u2", Name: "target"}
			store, rows := memAdoptStore()
			// Put the foreign rows first: a path-only lookup would return them.
			foreign := []core.Repo{
				{ID: "foreign-existing", ProjectID: foreignProject.ID, RelativePath: "existing", Name: "foreign-existing"},
				{ID: "foreign-new", ProjectID: foreignProject.ID, RelativePath: "new", Name: "foreign-new"},
			}
			for i := range foreign {
				row := foreign[i]
				require.NoError(t, store.CreateRepo(ctx, &row))
			}
			registered := &core.Repo{ID: "target-known", ProjectID: project.ID, RelativePath: "known"}
			existing := &core.Repo{ID: "target-existing", ProjectID: project.ID, RelativePath: "existing"}
			require.NoError(t, store.CreateRepo(ctx, registered))
			require.NoError(t, store.CreateRepo(ctx, existing))
			lookup := store.GetRepoByProjectAndPathFunc
			var lookedUp []string
			store.GetRepoByProjectAndPathFunc = func(ctx context.Context, projectID, rel string) (*core.Repo, error) {
				assert.Equal(t, project.ID, projectID, "lookup must stay in the target project")
				lookedUp = append(lookedUp, rel)
				return lookup(ctx, projectID, rel)
			}
			router := &pinRecorder{discovered: []map[string]any{
				{"relative_path": "existing"},
				{"relative_path": "new", "name": "target-new"},
			}}

			repos := RefreshFromDaemon(ctx, store, OnDaemon(router, daemonID), project.UserID, project, checkoutPath, []*core.Repo{registered})

			assert.NotEqual(t, foreignProject.UserID, project.UserID)
			assert.Equal(t, []string{project.UserID}, router.users, "discovery goes as the user it was given")
			assert.Equal(t, []string{"existing", "new"}, lookedUp)
			require.Len(t, repos, 3)
			assert.Same(t, registered, repos[0])
			assert.Same(t, existing, repos[1], "reuse only the target project's existing row")
			assert.Equal(t, "new", repos[2].RelativePath)
			assert.Equal(t, "target-new", repos[2].Name)
			for _, row := range repos {
				assert.Equal(t, project.ID, row.ProjectID, "never return a foreign repository")
			}
			require.Len(t, *rows, 5, "create a target row even when a foreign row shares its path")
			assert.Same(t, repos[2], (*rows)[4])
			for i := range foreign {
				assert.Equal(t, foreign[i], *(*rows)[i], "foreign repositories must remain unchanged")
			}
		})
	}
}

// A project whose root is a registered repository is that repository: a
// checkout nested in it (a submodule, a clone it gitignores) is its content.
// The machine is not asked, and nothing is added.
func TestRefreshFromDaemon_LeavesASingleRepoProjectAlone(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "third_party/lib"}}}
	store, rows := memAdoptStore()
	root := &core.Repo{ID: "id-root", ProjectID: "p1", Name: "control-plane", RelativePath: ""}
	require.NoError(t, store.CreateRepo(context.Background(), root))

	repos := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath, []*core.Repo{root})
	assert.Equal(t, []*core.Repo{root}, repos)
	assert.Empty(t, router.pinnedTo)
	assert.Len(t, *rows, 1)
}

// A root the machine reports (the project folder was `git init`ed since) is
// not added beside the nested repositories.
func TestRefreshFromDaemon_NeverAddsTheRootBesideNestedRepos(t *testing.T) {
	router := &pinRecorder{discovered: []map[string]any{{"relative_path": "", "name": "reliant-labs"}}}
	store, rows := memAdoptStore()
	registered := registeredNested(t, store)

	repos := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath, registered)
	assert.Equal(t, registered, repos)
	assert.Len(t, *rows, 2)
}

// The workspace never waits on the refresh: a machine that cannot answer
// leaves the registered repos as they are.
func TestRefreshFromDaemon_AMachineThatCannotAnswerKeepsTheRegistry(t *testing.T) {
	router := &pinRecorder{err: errors.New("daemon command repo.discover: nats: timeout")}
	store, rows := memAdoptStore()
	registered := registeredNested(t, store)

	repos := RefreshFromDaemon(context.Background(), store, OnDaemon(router, "m"), adoptProject().UserID, adoptProject(), checkoutPath, registered)
	assert.Equal(t, registered, repos)
	assert.Len(t, *rows, 2)
}

func TestNoReposMessageNamesTheFolder(t *testing.T) {
	msg := NoReposMessage(checkoutPath)
	assert.Contains(t, msg, "/home/workspace/projects/control-plane")
	assert.Contains(t, msg, "git init")
	assert.NotContains(t, msg, "project has no git repos")
}
