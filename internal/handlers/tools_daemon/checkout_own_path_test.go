// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	shopRemote  = "https://github.com/acme/shop.git"
	otherRemote = "https://github.com/acme/other.git"
)

// ownPathFixture is one machine connected to a real gateway over a fake link:
// its disk is folders (path -> the origin of the checkout there), and what it
// is asked to clone is recorded and appears on that disk.
type ownPathFixture struct {
	repo    *db.TestDB
	svc     *Service
	conn    *daemonConnection
	link    *fakeLink
	ctx     context.Context
	userID  string
	machine string

	mu      sync.Mutex
	folders map[string]string
	clones  []cloneStep
}

func newOwnPathFixture(t *testing.T) *ownPathFixture {
	t.Helper()
	shrinkLinkTimings(t)
	f := &ownPathFixture{
		repo:    db.NewTestRepo(t),
		ctx:     context.Background(),
		userID:  "own-path-user-" + uuid.NewString(),
		machine: "machine-" + uuid.NewString(),
		folders: map[string]string{},
	}
	require.NoError(t, rowreads.Of(f.repo).UpsertDaemon(f.ctx, &db.Daemon{ID: f.machine, UserID: f.userID}))
	f.svc = newTestService(rowreads.WithRepo(f.repo))
	t.Cleanup(f.svc.Close)

	f.conn = newTestConn(f.userID, f.machine, nil)
	f.conn.sendCh = make(chan *reliantv1.ServerMessage, 64)
	f.conn.link = newLinkState(time.Now())
	f.svc.mu.Lock()
	f.svc.connections[f.machine] = f.conn
	f.svc.userDaemons[f.userID] = []string{f.machine}
	f.svc.mu.Unlock()
	t.Cleanup(f.conn.closeDone)
	f.link = &fakeLink{respond: f.answer}
	f.link.run(t, f.conn)
	return f
}

// answer is the machine's answer to a command; nil is a plain success.
func (f *ownPathFixture) answer(commandType string, payload []byte) *reliantv1.DaemonCommandResponse {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch commandType {
	case "repo.discover":
		var req struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(payload, &req)
		remote, ok := f.folders[req.Path]
		if !ok {
			return &reliantv1.DaemonCommandResponse{ErrorMessage: "stat " + req.Path + ": no such file or directory"}
		}
		found, _ := json.Marshal(map[string]any{"discovered": []map[string]string{{"relative_path": "", "remote_url": remote}}})
		return &reliantv1.DaemonCommandResponse{Success: true, Payload: found}
	case "git.clone":
		var step cloneStep
		_ = json.Unmarshal(payload, &step)
		f.clones = append(f.clones, step)
		f.folders[step.Path] = step.Repo
		return &reliantv1.DaemonCommandResponse{Success: true, Payload: []byte(`{}`)}
	}
	return nil
}

// connect is the work of one connect of the machine: the reconcile, then the
// restore.
func (f *ownPathFixture) connect(t *testing.T) {
	t.Helper()
	_, err := f.svc.probeLink(f.ctx, f.conn)
	require.NoError(t, err)
	require.NoError(t, f.svc.reconcileProjectDaemonsOnConnect(f.ctx, f.conn))
}

func (f *ownPathFixture) joinPool(t *testing.T) {
	t.Helper()
	merged, err := store.MergeDeclaredDaemonLabels(f.ctx, f.repo.ORM(), f.userID, f.machine, false, map[string]string{"pool": "cicd"}, 10)
	require.NoError(t, err)
	require.True(t, merged)
	f.svc.deps.Pools = &StubPools{ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) {
		return []*core.MachinePool{{Name: "cicd", Selector: map[string]string{"pool": "cicd"}}}, nil
	}}
}

// project creates a project of the user's at a path another machine has; ""
// is no remote. Its default branch is main.
func (f *ownPathFixture) project(t *testing.T, remote string) *db.Project {
	t.Helper()
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	branch := "main"
	p := &db.Project{ID: uuid.NewString(), UserID: f.userID, Name: "shop",
		Path: "/home/workspace/projects/shop-" + uuid.NewString(), DefaultBranch: &branch,
		CreatedAt: now, UpdatedAt: now, LastActive: now}
	if remote != "" {
		p.RemoteURL = &remote
	}
	require.NoError(t, rowreads.Of(f.repo).CreateProject(f.ctx, p))
	return p
}

// checkout records the machine's checkout of p at path on branch trunk, not
// confirmed since.
func (f *ownPathFixture) checkout(t *testing.T, p *db.Project, path string) {
	t.Helper()
	branch := "trunk"
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.machine, path, &branch))
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE project_daemons SET verified_at = NULL WHERE project_id = ?`, p.ID).Exec(f.ctx)
	require.NoError(t, err)
}

// row is the machine's checkout of p, nil when it has none.
func (f *ownPathFixture) row(t *testing.T, p *db.Project) *core.ProjectDaemon {
	t.Helper()
	rows, err := rowreads.Of(f.repo).ListProjectDaemonsForProject(f.ctx, p.ID)
	require.NoError(t, err)
	for _, r := range rows {
		if r.DaemonID == f.machine {
			return r
		}
	}
	return nil
}

func (f *ownPathFixture) cloned() []cloneStep {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cloneStep(nil), f.clones...)
}

func (f *ownPathFixture) requireConfirmed(t *testing.T, p *db.Project, path string) {
	t.Helper()
	row := f.row(t, p)
	require.NotNil(t, row, "the machine's checkout record")
	assert.Equal(t, path, row.Path, "the checkout keeps its path")
	require.NotNil(t, row.DefaultBranch)
	assert.Equal(t, "trunk", *row.DefaultBranch, "the checkout keeps its default branch")
	assert.Equal(t, core.ProjectInstallInstalled, row.InstallState)
	assert.NotNil(t, row.VerifiedAt, "the checkout was confirmed on this connect")
}

const ownPath = "/Users/me/src/shop"

func TestReconnect_ConfirmsACheckoutAtItsOwnPath(t *testing.T) {
	f := newOwnPathFixture(t)
	p := f.project(t, shopRemote)
	f.checkout(t, p, ownPath)
	f.folders[ownPath] = shopRemote

	f.connect(t)

	f.requireConfirmed(t, p, ownPath)
	assert.NotContains(t, f.link.received(), "repo.discover "+p.Path, "the creation path says nothing about this checkout")
}

func TestReconnect_KeepsTheCheckoutsOwnDefaultBranch(t *testing.T) {
	f := newOwnPathFixture(t)
	p := f.project(t, shopRemote)
	f.checkout(t, p, p.Path)
	f.folders[p.Path] = shopRemote

	f.connect(t)

	f.requireConfirmed(t, p, p.Path)
}

// The folder at the creation path is there, and still never stands in for the
// checkout the machine's row names.
func TestReconnect_APoolMemberGetsItsCheckoutBackAtItsOwnPath(t *testing.T) {
	f := newOwnPathFixture(t)
	f.joinPool(t)
	p := f.project(t, shopRemote)
	f.checkout(t, p, ownPath)
	f.folders[p.Path] = shopRemote

	f.connect(t)

	assert.Equal(t, []cloneStep{{Repo: shopRemote, Branch: "trunk", Path: ownPath}}, f.cloned())
	f.requireConfirmed(t, p, ownPath)
}

func TestReconnect_AMachineOutsideAPoolClonesNothing(t *testing.T) {
	f := newOwnPathFixture(t)
	p := f.project(t, shopRemote)
	f.checkout(t, p, ownPath)

	f.connect(t)

	assert.Empty(t, f.cloned())
	row := f.row(t, p)
	require.NotNil(t, row)
	assert.Equal(t, ownPath, row.Path)
	assert.Equal(t, core.ProjectInstallInstalled, row.InstallState)
	assert.Nil(t, row.VerifiedAt, "a checkout that is not there is not confirmed")
}

func TestReconnect_OtherCodeAtTheProjectsPathIsNotItsCheckout(t *testing.T) {
	f := newOwnPathFixture(t)
	f.joinPool(t)
	p := f.project(t, shopRemote)
	f.folders[p.Path] = otherRemote

	f.connect(t)

	assert.Nil(t, f.row(t, p), "other code at the project's path is not recorded as its checkout")
	assert.Empty(t, f.cloned(), "and nothing is cloned over it")
}

func TestReconnect_RecordsANewCheckoutThatIsNotDefinitelyOtherCode(t *testing.T) {
	for name, remotes := range map[string]struct{ project, folder string }{
		"ssh and https forms of one remote": {shopRemote, "git@github.com:Acme/shop"},
		"an ssh config host alias":          {shopRemote, "git@github-work:acme/shop.git"},
		"a folder with no remote":           {shopRemote, ""},
		"a local path remote":               {shopRemote, "/srv/git/other.git"},
		"a project with no remote":          {"", otherRemote},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwnPathFixture(t)
			p := f.project(t, remotes.project)
			f.folders[p.Path] = remotes.folder

			f.connect(t)

			row := f.row(t, p)
			require.NotNil(t, row)
			assert.Equal(t, p.Path, row.Path)
		})
	}
}

// A checkout on record is never removed or refused for its remote: people
// change one to a fork.
func TestReconnect_ACheckoutWhoseRemoteChangedStays(t *testing.T) {
	f := newOwnPathFixture(t)
	atCreation, elsewhere := f.project(t, shopRemote), f.project(t, "")
	f.checkout(t, atCreation, atCreation.Path)
	f.checkout(t, elsewhere, ownPath)
	f.folders[atCreation.Path] = "https://github.com/someone/shop.git"
	f.folders[ownPath] = otherRemote

	f.connect(t)

	f.requireConfirmed(t, atCreation, atCreation.Path)
	f.requireConfirmed(t, elsewhere, ownPath)
	got, err := rowreads.Of(f.repo).ListProjects(f.ctx, db.ProjectFilters{UserID: f.userID})
	require.NoError(t, err)
	for _, p := range got {
		if p.ID == elsewhere.ID {
			assert.Nil(t, p.RemoteURL, "a checkout away from the creation path does not say what the project is")
		}
	}
}

func TestReconnect_ADetachedProjectStaysDetached(t *testing.T) {
	f := newOwnPathFixture(t)
	f.joinPool(t)
	p := f.project(t, shopRemote)
	f.checkout(t, p, ownPath)
	require.NoError(t, store.DetachProjectFromDaemon(f.ctx, f.repo.ORM(), p.ID, f.machine, ownPath, nil))

	f.connect(t)

	assert.Nil(t, f.row(t, p))
	assert.Empty(t, f.cloned())
}

// discover is the machine's report of the folder at path with origin remote.
func (f *ownPathFixture) discover(path, remote string) (*db.Project, error) {
	return f.svc.ensureOwnedProjectForPath(f.ctx, f.conn, path,
		&reliantv1.DiscoveredProject{Path: path, Name: "shop", IsGitRepo: true, RemoteUrl: remote})
}

func TestDiscovery_OtherCodeAtAProjectsPathIsNobodys(t *testing.T) {
	f := newOwnPathFixture(t)
	p := f.project(t, shopRemote)

	got, err := f.discover(p.Path, otherRemote)

	require.ErrorIs(t, err, errProjectDetached, "dropped quietly, like a dismissed folder")
	assert.Nil(t, got)
	assert.Nil(t, f.row(t, p))
	projects, err := rowreads.Of(f.repo).ListProjects(f.ctx, db.ProjectFilters{UserID: f.userID})
	require.NoError(t, err)
	assert.Len(t, projects, 1, "no second project at the path")
}

func TestDiscovery_OtherCodeAtAProjectsPathJoinsItsOwnProject(t *testing.T) {
	f := newOwnPathFixture(t)
	shop, other := f.project(t, shopRemote), f.project(t, otherRemote)

	got, err := f.discover(shop.Path, "git@github.com:acme/other.git")

	require.NoError(t, err)
	assert.Equal(t, other.ID, got.ID)
	assert.Nil(t, f.row(t, shop))
	row := f.row(t, other)
	require.NotNil(t, row)
	assert.Equal(t, shop.Path, row.Path)
}

func TestDiscovery_AProjectsPathIsStillItsProject(t *testing.T) {
	for name, remote := range map[string]string{
		"ssh form of its remote":        "git@github.com:acme/shop.git",
		"no remote, or an older daemon": "",
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwnPathFixture(t)
			p := f.project(t, shopRemote)
			got, err := f.discover(p.Path, remote)
			require.NoError(t, err)
			assert.Equal(t, p.ID, got.ID)
			assert.NotNil(t, f.row(t, p))
		})
	}
	// Only a project the machine has no record of is judged by the remote.
	t.Run("a project the machine already holds", func(t *testing.T) {
		f := newOwnPathFixture(t)
		p := f.project(t, shopRemote)
		f.checkout(t, p, ownPath)
		got, err := f.discover(p.Path, otherRemote)
		require.NoError(t, err)
		assert.Equal(t, p.ID, got.ID, "the machine holds the project: the path stays its")
		assert.Equal(t, ownPath, f.row(t, p).Path)
	})
}
