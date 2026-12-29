package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// machinesDisk is a set of machines, each with its own disk, behind one
// router: what a command does depends on the machine it reaches, which is
// the whole point of naming one.
type machinesDisk struct {
	toolexectest.Stub
	placesAsNamed
	defaultID string

	mu      sync.Mutex
	offline map[string]bool
	// dirs[machine][path] is a folder there, with its git remote ("" for
	// none); files[machine][path] is a file.
	dirs  map[string]map[string]string
	files map[string]map[string]bool
	// calls records "machine command" for every command that reached one.
	calls []string
}

func newMachinesDisk(defaultID string) *machinesDisk {
	return &machinesDisk{
		defaultID: defaultID,
		offline:   map[string]bool{},
		dirs:      map[string]map[string]string{},
		files:     map[string]map[string]bool{},
	}
}

func (m *machinesDisk) folder(machine, path, remote string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dirs[machine] == nil {
		m.dirs[machine] = map[string]string{}
	}
	m.dirs[machine][path] = remote
}

func (m *machinesDisk) file(machine, path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.files[machine] == nil {
		m.files[machine] = map[string]bool{}
	}
	m.files[machine][path] = true
}

func (m *machinesDisk) callsTo(machine string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, c := range m.calls {
		if len(c) > len(machine) && c[:len(machine)+1] == machine+" " {
			out = append(out, c[len(machine)+1:])
		}
	}
	return out
}

func (m *machinesDisk) ResolveDaemonID(context.Context, string) (string, error) {
	return m.defaultID, nil
}

func (m *machinesDisk) SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return m.SendDaemonCommandToDaemon(ctx, userID, m.defaultID, commandType, payload, timeoutMs)
}

func (m *machinesDisk) SendDaemonCommandToDaemon(_ context.Context, _, machine, commandType string, payload []byte, _ int32) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, machine+" "+commandType)
	if m.offline[machine] {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("no daemon connected"))
	}
	var req struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(payload, &req)
	remote, isDir := m.dirs[machine][req.Path]
	switch commandType {
	case "fs.stat":
		return json.Marshal(map[string]any{"exists": isDir || m.files[machine][req.Path], "is_dir": isDir})
	case "fs.mkdir":
		if m.dirs[machine] == nil {
			m.dirs[machine] = map[string]string{}
		}
		if !isDir {
			m.dirs[machine][req.Path] = ""
		}
		return json.Marshal(map[string]any{})
	case "repo.discover":
		if !isDir || remote == "" {
			return json.Marshal(map[string]any{"discovered": []any{}})
		}
		return json.Marshal(map[string]any{"discovered": []any{
			map[string]any{"relative_path": "", "name": "repo", "remote_url": remote},
		}})
	case "project.init_git_repo":
		return json.Marshal(map[string]any{"success": false, "error": "not empty"})
	default:
		return json.Marshal(map[string]any{})
	}
}

// machinesFixture is a user with three machines — "laptop" (the default),
// "cloud" and "desktop" — and another user's machine.
type machinesFixture struct {
	repo                            *db.TestDB
	disk                            *machinesDisk
	svc                             *Service
	ctx                             context.Context
	userID                          string
	laptop, cloud, desktop, foreign string
}

func newMachinesFixture(t *testing.T) *machinesFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := &machinesFixture{
		repo:    repo,
		userID:  "user-machines-" + uuid.NewString(),
		laptop:  "laptop-" + uuid.NewString(),
		cloud:   "cloud-" + uuid.NewString(),
		desktop: "desktop-" + uuid.NewString(),
		foreign: "foreign-" + uuid.NewString(),
	}
	f.ctx = context.WithValue(context.Background(), auth.UserIDContextKey, f.userID)
	for id, host := range map[string]string{f.laptop: "laptop.local", f.cloud: "cloud-box", f.desktop: "desktop.local"} {
		require.NoError(t, rowreads.Of(repo).UpsertDaemon(f.ctx, &db.Daemon{ID: id, UserID: f.userID, Hostname: &host}))
	}
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(f.ctx, &db.Daemon{ID: f.foreign, UserID: "someone-else"}))
	f.disk = newMachinesDisk(f.laptop)
	f.svc = newProjectService(t, rowreads.WithRepo(repo), f.disk)
	return f
}

// project creates a project at path whose checkout is on machine.
func (f *machinesFixture) project(t *testing.T, name, path, machine string, remote *string) *db.Project {
	t.Helper()
	now := time.Now().UTC()
	p := &db.Project{ID: uuid.NewString(), UserID: f.userID, Name: name, Path: path, RemoteURL: remote,
		CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(f.repo).CreateProject(f.ctx, p))
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, machine, path, nil))
	f.disk.folder(machine, path, "")
	return p
}

func (f *machinesFixture) rows(t *testing.T, projectID string) map[string]string {
	t.Helper()
	rows, err := rowreads.Of(f.repo).ListProjectDaemonsForProject(f.ctx, projectID)
	require.NoError(t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.DaemonID] = r.Path
	}
	return out
}

func codeOf(err error) connect.Code { return svcerr.ToConnect(err).Code() }

func TestCreateProject_NamedMachine_RunsEverythingThereAndRecordsItsRow(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/projects/new-" + uuid.NewString()

	resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
		Name: "new", Path: path, DaemonId: &f.cloud,
	}))
	require.NoError(t, err)

	assert.False(t, resp.Msg.Attached)
	require.NotNil(t, resp.Msg.ProjectDaemon)
	assert.Equal(t, f.cloud, resp.Msg.ProjectDaemon.DaemonId)
	assert.Equal(t, "cloud-box", resp.Msg.ProjectDaemon.DaemonName)
	assert.Equal(t, map[string]string{f.cloud: path}, f.rows(t, resp.Msg.Project.Id))
	assert.Empty(t, f.disk.callsTo(f.laptop), "nothing may reach the default machine")
	assert.Contains(t, f.disk.callsTo(f.cloud), "fs.mkdir")
}

func TestCreateProject_NoMachine_StillUsesTheDefaultMachine(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/projects/default-" + uuid.NewString()

	resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "d", Path: path}))
	require.NoError(t, err)

	assert.Nil(t, resp.Msg.ProjectDaemon, "the response is unchanged for a request that names no machine")
	assert.Equal(t, map[string]string{f.laptop: path}, f.rows(t, resp.Msg.Project.Id))
	assert.Empty(t, f.disk.callsTo(f.cloud))
}

func TestCreateProject_NamedMachine_AttachesTheProjectAtThatPath(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/projects/shared-" + uuid.NewString()
	existing := f.project(t, "shared", path, f.laptop, nil)
	f.disk.folder(f.cloud, path, "")

	resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
		Name: "shared", Path: path, DaemonId: &f.cloud,
	}))
	require.NoError(t, err)

	assert.True(t, resp.Msg.Attached)
	assert.Equal(t, existing.ID, resp.Msg.Project.Id)
	assert.Equal(t, map[string]string{f.laptop: path, f.cloud: path}, f.rows(t, existing.ID))
	assert.NotContains(t, f.disk.callsTo(f.cloud), "fs.mkdir", "attaching a found project never creates its folder")
}

func TestCreateProject_NamedMachine_AttachesTheProjectOfTheFoldersRemote(t *testing.T) {
	f := newMachinesFixture(t)
	remote := "https://github.com/acme/properties-" + uuid.NewString() + ".git"
	existing := f.project(t, "properties", "/home/workspace/properties-"+uuid.NewString(), f.cloud, &remote)
	local := "/Users/me/properties-" + uuid.NewString()
	f.disk.folder(f.laptop, local, remote)

	resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
		Name: "properties", Path: local, DaemonId: &f.laptop,
	}))
	require.NoError(t, err)
	assert.True(t, resp.Msg.Attached)
	assert.Equal(t, existing.ID, resp.Msg.Project.Id)
	assert.Equal(t, map[string]string{f.cloud: existing.Path, f.laptop: local}, f.rows(t, existing.ID))
}

// The folder's remote is the SSH form of the repository the project was
// created from over HTTPS: one repository, attached — on a named machine, and
// on the default machine when none is named.
func TestCreateProject_AttachesTheProjectOfTheFoldersRepositoryInAnyRemoteForm(t *testing.T) {
	for name, named := range map[string]bool{"named machine": true, "default machine": false} {
		t.Run(name, func(t *testing.T) {
			f := newMachinesFixture(t)
			repoName := "properties-" + uuid.NewString()
			remote := "https://github.com/acme/" + repoName + ".git"
			existing := f.project(t, "properties", "/home/workspace/"+repoName, f.cloud, &remote)
			local := "/Users/me/" + repoName
			f.disk.folder(f.laptop, local, "git@github.com:Acme/"+repoName)

			req := &reliantv1.CreateProjectRequest{Name: "properties", Path: local}
			if named {
				req.DaemonId = &f.laptop
			}
			resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(req))
			require.NoError(t, err)
			assert.True(t, resp.Msg.Attached)
			assert.Equal(t, existing.ID, resp.Msg.Project.Id)
			require.NotNil(t, resp.Msg.ProjectDaemon)
			assert.Equal(t, local, resp.Msg.ProjectDaemon.Path)
			assert.Equal(t, map[string]string{f.cloud: existing.Path, f.laptop: local}, f.rows(t, existing.ID))
			projects, err := rowreads.Of(f.repo).ListProjects(f.ctx, db.ProjectFilters{UserID: f.userID})
			require.NoError(t, err)
			assert.Len(t, projects, 1, "no second project for the repository")
		})
	}
}

// A folder whose remote names no server (a relative or absolute local path)
// is not the project of another folder with the same remote text: it is
// created as a project of its own, without that remote.
func TestCreateProject_ALocalPathRemoteNeverAttaches(t *testing.T) {
	for _, remote := range []string{"repos/props", "/srv/git/props.git"} {
		t.Run(remote, func(t *testing.T) {
			f := newMachinesFixture(t)
			existing := f.project(t, "props", "/home/workspace/props-"+uuid.NewString(), f.cloud, &remote)
			local := "/Users/me/props-" + uuid.NewString()
			f.disk.folder(f.laptop, local, remote)

			resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
				Name: "props", Path: local, DaemonId: &f.laptop,
			}))
			require.NoError(t, err)
			assert.False(t, resp.Msg.Attached)
			assert.NotEqual(t, existing.ID, resp.Msg.Project.Id)
			assert.Nil(t, resp.Msg.Project.RemoteUrl, "the new project took a remote that identifies nothing")
			assert.Equal(t, map[string]string{f.cloud: existing.Path}, f.rows(t, existing.ID))
		})
	}
}

// Another user's project of the repository is never attached: the folder
// becomes the caller's own project.
func TestCreateProject_NeverAttachesAnotherUsersRepository(t *testing.T) {
	f := newMachinesFixture(t)
	remote := "https://github.com/acme/theirs-" + uuid.NewString() + ".git"
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	theirs := &db.Project{ID: uuid.NewString(), UserID: "someone-else", Name: "theirs", Path: "/srv/theirs",
		RemoteURL: &remote, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(f.repo).CreateProject(f.ctx, theirs))
	local := "/Users/me/theirs-" + uuid.NewString()
	f.disk.folder(f.laptop, local, remote)

	resp, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "theirs", Path: local}))
	require.NoError(t, err)
	assert.False(t, resp.Msg.Attached)
	assert.NotEqual(t, theirs.ID, resp.Msg.Project.Id)
	assert.Empty(t, f.rows(t, theirs.ID))
}

func TestSameRemote_IgnoresSpellingOfOneRepository(t *testing.T) {
	assert.True(t, sameRemote("https://github.com/Acme/x.git", "https://github.com/Acme/x"))
	assert.True(t, sameRemote("git@github.com:Acme/x.git", "https://GitHub.com/Acme/x"))
	assert.True(t, sameRemote("https://token@github.com/Acme/x.git", "https://github.com/Acme/x/"))
	assert.False(t, sameRemote("https://github.com/Acme/x.git", "https://github.com/Acme/y.git"))
}

func TestCreateProject_NamedMachine_ProjectAlreadyThereIsAlreadyExists(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/projects/here-" + uuid.NewString()
	existing := f.project(t, "here", path, f.cloud, nil)

	_, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
		Name: "here", Path: path, DaemonId: &f.cloud,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, codeOf(err))
	meta := svcerr.ToConnect(err).Meta()
	assert.Equal(t, existing.ID, meta.Get(errreason.ExistingProjectIDHeader))
	assert.Empty(t, meta.Get(svcerr.ReasonHeader), "the project is at this very path")
}

// A linked git worktree (or a second clone) of a project the machine already
// has: refused, saying which project it is and that it is at another path, so
// a client neither guesses by path nor runs in the wrong checkout.
func TestCreateProject_AnotherCheckoutOfAProjectThereNamesIt(t *testing.T) {
	for _, named := range []bool{true, false} {
		t.Run(fmt.Sprintf("named=%t", named), func(t *testing.T) {
			f := newMachinesFixture(t)
			machine := f.laptop
			var requested *string
			if named {
				machine = f.cloud
				requested = &machine
			}
			remote := "https://github.com/acme/linked-" + uuid.NewString() + ".git"
			existing := f.project(t, "linked", "/home/workspace/linked-"+uuid.NewString(), machine, &remote)
			linked := "/home/workspace/linked-wt-" + uuid.NewString()
			f.disk.folder(machine, linked, remote)

			_, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{
				Name: "linked", Path: linked, DaemonId: requested,
			}))
			require.Error(t, err)
			assert.Equal(t, connect.CodeAlreadyExists, codeOf(err))
			meta := svcerr.ToConnect(err).Meta()
			assert.Equal(t, existing.ID, meta.Get(errreason.ExistingProjectIDHeader))
			assert.Equal(t, machine, meta.Get(errreason.ResolvedDaemonIDHeader))
			assert.Equal(t, errreason.ProjectCheckedOutElsewhere, meta.Get(svcerr.ReasonHeader))
			assert.Equal(t, map[string]string{machine: existing.Path}, f.rows(t, existing.ID))
		})
	}
}

func TestCreateProject_NamedMachine_RefusesAnotherUsersMachineAndAnOfflineOne(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/projects/x-" + uuid.NewString()

	_, err := f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "x", Path: path, DaemonId: &f.foreign}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, codeOf(err))

	f.disk.offline[f.desktop] = true
	_, err = f.svc.CreateProject(f.ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "x", Path: path, DaemonId: &f.desktop}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, codeOf(err))
	_, lookupErr := rowreads.Of(f.repo).GetProjectByPathAndUser(f.ctx, path, f.userID)
	assert.Error(t, lookupErr, "nothing is recorded for a machine that did not answer")
}

func TestAttachProjectToDaemon_RecordsAnExistingFolder(t *testing.T) {
	f := newMachinesFixture(t)
	remote := "https://github.com/acme/a-" + uuid.NewString() + ".git"
	p := f.project(t, "a", "/home/workspace/a-"+uuid.NewString(), f.cloud, &remote)
	local := "/Users/me/a-" + uuid.NewString()
	f.disk.folder(f.laptop, local, remote)

	resp, err := f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: local,
	}))
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.Warnings)
	assert.Equal(t, reliantv1.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED, resp.Msg.ProjectDaemon.InstallState)
	assert.NotNil(t, resp.Msg.ProjectDaemon.VerifiedAt)
	assert.Equal(t, local, f.rows(t, p.ID)[f.laptop])
	assert.NotContains(t, f.disk.callsTo(f.laptop), "fs.mkdir")
}

func TestAttachProjectToDaemon_RefusesAMissingFolderOrAFile(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "b", "/home/workspace/b-"+uuid.NewString(), f.cloud, nil)

	missing := "/Users/me/typo-" + uuid.NewString()
	_, err := f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: missing,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, codeOf(err))
	assert.Contains(t, err.Error(), "does not exist on")

	file := "/Users/me/notes-" + uuid.NewString() + ".txt"
	f.disk.file(f.laptop, file)
	_, err = f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: file,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, codeOf(err))

	_, recorded := f.rows(t, p.ID)[f.laptop]
	assert.False(t, recorded, "a refused attach records nothing")

	f.disk.offline[f.desktop] = true
	_, err = f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.desktop, Path: "/x",
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, codeOf(err))
}

func TestAttachProjectToDaemon_WarnsOnAFolderOfAnotherRemote(t *testing.T) {
	f := newMachinesFixture(t)
	remote := "https://github.com/acme/c.git"
	p := f.project(t, "c", "/home/workspace/c-"+uuid.NewString(), f.cloud, &remote)
	local := "/Users/me/c-" + uuid.NewString()
	f.disk.folder(f.laptop, local, "https://github.com/acme/other.git")

	resp, err := f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: local,
	}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Warnings, 1)
	assert.Contains(t, resp.Msg.Warnings[0], "acme/other")
}

// slowReadsDisk is machinesDisk whose git and forge reads (repo.discover,
// forge.project_name) answer only once their ctx ends or the test releases
// them: a machine too slow to read a folder's git remote within a request.
type slowReadsDisk struct {
	*machinesDisk
	release chan struct{}
}

func (m *slowReadsDisk) SendDaemonCommandToDaemon(ctx context.Context, userID, machine, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if commandType != "repo.discover" && commandType != "forge.project_name" {
		return m.machinesDisk.SendDaemonCommandToDaemon(ctx, userID, machine, commandType, payload, timeoutMs)
	}
	m.mu.Lock()
	m.calls = append(m.calls, machine+" "+commandType)
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, connect.NewError(connect.CodeDeadlineExceeded, context.Cause(ctx))
	case <-m.release:
		return json.Marshal(map[string]any{})
	}
}

// A machine that does not answer the remote check within its budget still
// gets the folder attached, with no warning, and the attach does not wait
// on what it learns from the folder after recording it: prod saw the check
// run to the request's deadline, so the client timed out and nothing was
// recorded. Not parallel: the budget is package state.
func TestAttachProjectToDaemon_ASlowMachineStillRecordsTheCheckout(t *testing.T) {
	SetCheckoutWarningBudget(t, 50*time.Millisecond)
	f := newMachinesFixture(t)
	slow := &slowReadsDisk{machinesDisk: f.disk, release: make(chan struct{})}
	f.svc = newProjectService(t, rowreads.WithRepo(f.repo), slow)
	t.Cleanup(func() { close(slow.release) })

	remote := "https://github.com/acme/s-" + uuid.NewString() + ".git"
	p := f.project(t, "s", "/home/workspace/s-"+uuid.NewString(), f.cloud, &remote)
	local := "/Users/me/s-" + uuid.NewString()
	f.disk.folder(f.laptop, local, remote)

	// The client gives up on an rpc after 10s.
	const clientTimeout = 10 * time.Second
	ctx, cancel := context.WithTimeout(f.ctx, clientTimeout)
	defer cancel()
	start := time.Now()
	resp, err := f.svc.AttachProjectToDaemon(ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: local,
	}))
	elapsed := time.Since(start)

	require.NoError(t, err)
	assert.Empty(t, resp.Msg.Warnings, "an unanswered remote check warns nothing")
	assert.Equal(t, local, f.rows(t, p.ID)[f.laptop])
	assert.Contains(t, f.disk.callsTo(f.laptop), "repo.discover", "the remote check was asked")
	assert.Less(t, elapsed, clientTimeout/2, "the attach must answer well within the client's timeout")
}

func TestAttachProjectToDaemon_RefusesAnotherProjectsFolderAndAForeignMachine(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/d-" + uuid.NewString()
	f.project(t, "d", path, f.cloud, nil)
	other := f.project(t, "e", "/home/workspace/e-"+uuid.NewString(), f.laptop, nil)

	_, err := f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: other.ID, DaemonId: f.cloud, Path: path,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeAlreadyExists, codeOf(err))

	_, err = f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: other.ID, DaemonId: f.foreign, Path: path,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, codeOf(err))
}

func TestDetachProjectFromDaemon_ForgetsTheRowAndKeepsTheFiles(t *testing.T) {
	f := newMachinesFixture(t)
	path := "/home/workspace/f-" + uuid.NewString()
	p := f.project(t, "f", path, f.cloud, nil)
	local := "/Users/me/f-" + uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.laptop, local, nil))
	f.disk.folder(f.laptop, local, "")

	_, err := f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop,
	}))
	require.NoError(t, err)

	assert.Equal(t, map[string]string{f.cloud: path}, f.rows(t, p.ID))
	assert.Empty(t, f.disk.callsTo(f.laptop), "a detach sends the machine nothing: its files are not touched")
	detached, err := store.ListProjectDaemonDetachmentsForDaemon(f.ctx, f.repo.ORM(), f.laptop)
	require.NoError(t, err)
	require.Len(t, detached, 1)
	assert.Equal(t, local, detached[0].Path)

	// Idempotent.
	_, err = f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop,
	}))
	require.NoError(t, err)

	// The connect heal leaves the detached pair alone.
	require.NoError(t, f.svc.ensureProjectDirsOnDaemon(f.userID, f.laptop))
	_, recorded := f.rows(t, p.ID)[f.laptop]
	assert.False(t, recorded)

	// Attaching it again ends the detachment.
	_, err = f.svc.AttachProjectToDaemon(f.ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop, Path: local,
	}))
	require.NoError(t, err)
	detached, err = store.ListProjectDaemonDetachmentsForDaemon(f.ctx, f.repo.ORM(), f.laptop)
	require.NoError(t, err)
	assert.Empty(t, detached)
}

func TestDetachProjectFromDaemon_RefusesTheOnlyMachineAndOneWithWorkspaces(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "g", "/home/workspace/g-"+uuid.NewString(), f.cloud, nil)

	_, err := f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.cloud,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, codeOf(err))
	assert.Contains(t, err.Error(), "only machine")

	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.laptop, "/Users/me/g", nil))
	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(f.repo).CreateWorktree(f.ctx, &db.Worktree{
		ID: uuid.NewString(), Name: "feature", Path: "/home/workspace/.reliant/worktrees/x", Branch: "feature",
		BaseBranch: "main", ProjectID: p.ID, DaemonID: &f.cloud,
		Status:    int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err = f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.cloud,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, codeOf(err))
	assert.Contains(t, err.Error(), "workspace")
	assert.Len(t, f.rows(t, p.ID), 2, "a refused detach changes nothing")
}

// Archiving a workspace does not free the checkout: an archived workspace
// whose directory was kept (unmerged work) is a git worktree of the checkout
// until its clean-up removes it, so the detach is still refused. Once the
// directory is recorded removed, the detach goes through.
func TestDetachProjectFromDaemon_RefusesWhileAnArchivedWorkspaceRetainsItsDirectory(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "kept", "/home/workspace/kept-"+uuid.NewString(), f.cloud, nil)
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.laptop, "/Users/me/kept", nil))
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	wtID := uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).CreateWorktree(f.ctx, &db.Worktree{
		ID: wtID, Name: "unmerged", Path: "/home/workspace/.reliant/worktrees/kept", Branch: "unmerged",
		BaseBranch: "main", ProjectID: p.ID, DaemonID: &f.cloud,
		Status:    int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		CreatedAt: at, UpdatedAt: at, LastActive: at,
	}))
	require.NoError(t, rowreads.Of(f.repo).ArchiveWorktree(f.ctx, wtID))
	require.NoError(t, rowreads.Of(f.repo).MergeWorktreeCleanupMetadata(f.ctx, wtID, func(m *db.CleanupMetadata, _ bool) bool {
		m.HeldReason = "unmerged"
		return true
	}))

	detach := func() error {
		_, err := f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
			ProjectId: p.ID, DaemonId: f.cloud,
		}))
		return err
	}
	err := detach()
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, codeOf(err))
	assert.Contains(t, err.Error(), "archived")
	assert.Len(t, f.rows(t, p.ID), 2, "a refused detach changes nothing")

	require.NoError(t, rowreads.Of(f.repo).MergeWorktreeCleanupMetadata(f.ctx, wtID, func(m *db.CleanupMetadata, _ bool) bool {
		m.HeldReason = ""
		m.DirectoryDeleted = true
		return true
	}))
	require.NoError(t, detach())
	assert.Len(t, f.rows(t, p.ID), 1, "the cleaned-up workspace no longer holds the checkout")
}

func TestListProjectDaemons_NamesEachMachineAndWhenItWasVerified(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "h", "/home/workspace/h-"+uuid.NewString(), f.cloud, nil)

	resp, err := f.svc.ListProjectDaemons(f.ctx, connect.NewRequest(&reliantv1.ListProjectDaemonsRequest{}))
	require.NoError(t, err)
	var found *reliantv1.ProjectDaemon
	for _, pd := range resp.Msg.ProjectDaemons {
		if pd.ProjectId == p.ID {
			found = pd
		}
	}
	require.NotNil(t, found)
	assert.Equal(t, "cloud-box", found.DaemonName)
	require.NotNil(t, found.VerifiedAt)
	_, err = time.Parse(time.RFC3339, *found.VerifiedAt)
	assert.NoError(t, err)
}

// Two detaches of a project's last two checkouts, at once: the guard runs
// under the project's catalog lock, so the second sees the first's commit and
// is refused. One checkout always survives.
func TestDetachProjectFromDaemon_ConcurrentDetachesLeaveOneCheckout(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "race", "/home/workspace/race-"+uuid.NewString(), f.cloud, nil)
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.laptop, "/Users/me/race", nil))

	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, id := range []string{f.cloud, f.laptop} {
		wg.Add(1)
		go func(daemonID string) {
			defer wg.Done()
			_, err := f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
				ProjectId: p.ID, DaemonId: daemonID,
			}))
			errs <- err
		}(id)
	}
	wg.Wait()
	close(errs)
	var ok, refused int
	for err := range errs {
		switch {
		case err == nil:
			ok++
		case codeOf(err) == connect.CodeFailedPrecondition && strings.Contains(err.Error(), "only machine"):
			refused++
		default:
			t.Fatalf("unexpected detach error: %v", err)
		}
	}
	assert.Equal(t, 1, ok)
	assert.Equal(t, 1, refused)
	assert.Len(t, f.rows(t, p.ID), 1, "one checkout survives")
}

// moveBeforeDetach is the repository with an attach that moves the checkout
// landing between the detach's unlocked read and its locked one.
type moveBeforeDetach struct {
	Detachments
	move func(ctx context.Context)
}

func (m moveBeforeDetach) DetachProjectFromDaemon(ctx context.Context, projectID, daemonID, path string, guard func(context.Context) error) error {
	m.move(ctx)
	return m.Detachments.DetachProjectFromDaemon(ctx, projectID, daemonID, path, guard)
}

// A checkout moved by a concurrent attach is not detached under its old path:
// that would delete the new row and tombstone the old path, and the moved
// checkout's watcher would then make a duplicate project. The detach is
// refused, nothing changes, and a retry detaches the new path.
func TestDetachProjectFromDaemon_RefusesACheckoutMovedUnderIt(t *testing.T) {
	f := newMachinesFixture(t)
	p := f.project(t, "m", "/home/workspace/m-"+uuid.NewString(), f.cloud, nil)
	oldPath, newPath := "/Users/me/m-"+uuid.NewString(), "/Users/me/moved-"+uuid.NewString()
	require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(f.ctx, p.ID, f.laptop, oldPath, nil))
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: rowreads.WithRepo(f.repo), Projects: projectaccesstest.For(f.repo), Router: f.disk, Detachments: moveBeforeDetach{Detachments: store.NewProjectDaemonDetachmentExtStore(f.repo.ORM()), move: func(ctx context.Context) {
		require.NoError(t, rowreads.Of(f.repo).UpsertProjectDaemon(ctx, p.ID, f.laptop, newPath, nil))
	}}})))

	_, err := svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeAborted, codeOf(err))
	assert.Equal(t, newPath, f.rows(t, p.ID)[f.laptop], "the moved checkout's row stays")
	detached, err := store.ListProjectDaemonDetachmentsForDaemon(f.ctx, f.repo.ORM(), f.laptop)
	require.NoError(t, err)
	assert.Empty(t, detached, "no tombstone for the path it moved away from")

	_, err = f.svc.DetachProjectFromDaemon(f.ctx, connect.NewRequest(&reliantv1.DetachProjectFromDaemonRequest{
		ProjectId: p.ID, DaemonId: f.laptop,
	}))
	require.NoError(t, err)
	detached, err = store.ListProjectDaemonDetachmentsForDaemon(f.ctx, f.repo.ORM(), f.laptop)
	require.NoError(t, err)
	require.Len(t, detached, 1)
	assert.Equal(t, newPath, detached[0].Path)
}
