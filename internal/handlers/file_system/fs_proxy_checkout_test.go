package file_system

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/machinewake"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/toolexectest"
)

// fsMissingDirRouter answers fs.get_tree the way a daemon does when the
// project directory is not there, verbatim from the reliant-api-server log on
// 2026-10-07 (15:04:10, the queued forge clone; 14:48:21, houndersclub).
type fsMissingDirRouter struct {
	toolexectest.Stub
	daemonID string
}

func (r *fsMissingDirRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, _ string, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return r.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
}

func (r *fsMissingDirRouter) SendDaemonCommand(_ context.Context, _ string, commandType string, payload []byte, _ int32) ([]byte, error) {
	return nil, toolexec.DaemonReportedFailure(commandType, `read dir /home/workspace/projects/forge: open /home/workspace/projects/forge: no such file or directory`)
}

func (r *fsMissingDirRouter) ResolveDaemonID(context.Context, string) (string, error) {
	return r.daemonID, nil
}

func checkoutMissingDetail(t *testing.T, err error) *reliantv1.ProjectCheckoutMissing {
	t.Helper()
	cerr := svcerr.ToConnect(err) // the wire form svcerr.Interceptor sends
	require.True(t, cerr != nil, "want a connect error, got %v", err)
	for _, d := range cerr.Details() {
		v, verr := d.Value()
		if verr != nil {
			continue
		}
		if m, ok := v.(*reliantv1.ProjectCheckoutMissing); ok {
			return m
		}
	}
	t.Fatalf("no ProjectCheckoutMissing detail on %v", err)
	return nil
}

// TestFileSystemProxy_GetFileTree_QueuedCloneIsCloningNotInternal is the
// owner's forge clone: CreateProjectFromRepo queued the clone at 15:04:10.74,
// the UI opened the project at once, and every tree read until the clone
// landed eight seconds later came back INTERNAL with "no such file or
// directory" — rendered verbatim, repeatedly. The project root missing while a
// clone onto THIS machine is installing is a state, not a failure.
func TestFileSystemProxy_GetFileTree_QueuedCloneIsCloningNotInternal(t *testing.T) {
	repo, projectID, base := seedFSProxyProjectOn(t)
	// On no machine yet: the clone onto 2aab1465 is the only record.
	ctx := fsProxyContext()
	remote := "https://github.com/reliant-labs/forge.git"
	require.NoError(t, rowreads.Of(repo).UpdateProject(ctx, &db.Project{ID: projectID, Name: "forge", Path: base, UserID: fsProxyTestUser, RemoteURL: &remote}, fsProxyTestUser))
	require.NoError(t, rowreads.Of(repo).UpsertQueuedProjectDaemon(ctx, projectID, "2aab1465", base, nil, "clone:"+projectID+":2aab1465", nil))

	svc := newProxy(t, &fsMissingDirRouter{daemonID: "2aab1465"}, repo)
	_, err := svc.GetFileTree(ctx, connect.NewRequest(&reliantv1.GetFileTreeRequest{ProjectId: projectID, Path: "/"}))
	require.Error(t, err)
	// Known from the machine's own record before any command is sent.
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a clone landing on this machine is a state, not INTERNAL")

	d := checkoutMissingDetail(t, err)
	assert.Equal(t, reliantv1.ProjectCheckoutState_PROJECT_CHECKOUT_STATE_CLONING, d.GetState())
	assert.Equal(t, "2aab1465", d.GetDaemonId())
	assert.Equal(t, projectID, d.GetProjectId())
	assert.Equal(t, remote, d.GetRemoteUrl())
}

// TestFileSystemProxy_GetFileTree_ProjectNotOnThisMachineIsAbsent is
// houndersclub: a repository project whose checkout was never cloned onto the
// owner's new machine. Nothing is putting it there, and project-dir-heal
// deliberately never mkdirs a repository's directory, so the honest answer is
// ABSENT — with the remote, so the UI can offer to clone it here.
func TestFileSystemProxy_GetFileTree_ProjectNotOnThisMachineIsAbsent(t *testing.T) {
	repo, projectID, base := seedFSProxyProjectOn(t)
	// On none of the user's machines: with a machine that HAS it, the tree
	// is read there instead (TestFileSystemProxy_ChatlessTreeIsReadOnAMachineThatHasIt).
	ctx := fsProxyContext()
	remote := "https://github.com/acme/houndersclub.git"
	require.NoError(t, rowreads.Of(repo).UpdateProject(ctx, &db.Project{ID: projectID, Name: "houndersclub", Path: base, UserID: fsProxyTestUser, RemoteURL: &remote}, fsProxyTestUser))
	// Cloned onto a DIFFERENT machine, still installing there: that must not
	// make this machine read as "cloning".
	require.NoError(t, rowreads.Of(repo).UpsertQueuedProjectDaemon(ctx, projectID, "old-machine", base, nil, "clone:"+projectID+":old-machine", nil))

	svc := newProxy(t, &fsMissingDirRouter{daemonID: "2aab1465"}, repo)
	_, err := svc.GetFileTree(ctx, connect.NewRequest(&reliantv1.GetFileTreeRequest{ProjectId: projectID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))

	d := checkoutMissingDetail(t, err)
	assert.Equal(t, reliantv1.ProjectCheckoutState_PROJECT_CHECKOUT_STATE_ABSENT, d.GetState())
	assert.Equal(t, "2aab1465", d.GetDaemonId(), "the machine asked, not the one cloning")
	assert.Equal(t, remote, d.GetRemoteUrl())
}

// TestFileSystemProxy_GetFileTree_MissingSubdirStaysAsItWas: only the project
// ROOT gets the checkout treatment. A missing subdirectory is an ordinary race
// with the user's own edits and keeps its existing handling.
func TestFileSystemProxy_GetFileTree_MissingSubdirStaysAsItWas(t *testing.T) {
	repo, projectID, base := seedFSProxyProject(t)
	// The machine has the checkout; only the subdirectory is missing.
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(context.Background(), &db.Daemon{ID: "2aab1465", UserID: fsProxyTestUser}))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(context.Background(), projectID, "2aab1465", base, nil))
	svc := newProxy(t, &fsMissingDirRouter{daemonID: "2aab1465"}, repo)
	_, err := svc.GetFileTree(fsProxyContext(), connect.NewRequest(&reliantv1.GetFileTreeRequest{ProjectId: projectID, Path: "pkg"}))
	require.Error(t, err)
	cerr := svcerr.ToConnect(err) // the wire form svcerr.Interceptor sends
	require.True(t, cerr != nil)
	assert.Empty(t, cerr.Details(), "a missing subdirectory must not be reported as a missing checkout")
	// ...but it is still the state of the user's disk, not a server fault:
	// as INTERNAL it was reported to Sentry by the server and the browser.
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// ELECTRON-9Y: the client names the project's MAIN worktree when the user is on
// the main checkout, so a missing project root arrived with a worktree id and
// skipped the checkout classification entirely, coming back INTERNAL.
func TestFileSystemProxy_GetFileTree_MissingRootViaMainWorktreeIsACheckoutState(t *testing.T) {
	repo, projectID, base := seedFSProxyProjectOn(t)
	ctx := fsProxyContext()
	now := time.Now()
	mainID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateWorktree(ctx, &db.Worktree{
		ID: mainID, Name: "main", Path: base, Branch: "main", BaseBranch: "main", ProjectID: projectID,
		Status: int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), IsMain: true,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	svc := newProxy(t, &fsMissingDirRouter{daemonID: "2aab1465"}, repo)
	_, err := svc.GetFileTree(ctx, connect.NewRequest(&reliantv1.GetFileTreeRequest{ProjectId: projectID, WorktreeId: &mainID}))
	require.Error(t, err)
	// The main row is the main checkout ON THE REQUEST'S MACHINE, which has
	// none: refused with the detail, never sent at the creation path.
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	d := checkoutMissingDetail(t, err)
	assert.Equal(t, reliantv1.ProjectCheckoutState_PROJECT_CHECKOUT_STATE_ABSENT, d.GetState())
}

// fsFailRouter fails every daemon command with a fixed error.
type fsFailRouter struct {
	toolexectest.Stub
	err error
}

func (r *fsFailRouter) SendDaemonCommand(context.Context, string, string, []byte, int32) ([]byte, error) {
	return nil, r.err
}

// sendCommand is where every proxied fs command's daemon failure gets its
// code, so a missing path is NOT_FOUND for all of them — not only the tree.
func TestFileSystemProxy_SendCommand_ClassifiesMissingPath(t *testing.T) {
	cases := []struct {
		name string
		err  string
		want connect.Code
	}{
		{"missing dir (linux)", `daemon command "fs.get_tree" failed: read dir /home/workspace/projects/laptop: open /home/workspace/projects/laptop: no such file or directory`, connect.CodeNotFound},
		{"missing file", `daemon command "fs.read_file" failed: open /w/a.txt: no such file or directory`, connect.CodeNotFound},
		{"missing path (windows)", `daemon command "fs.stat" failed: CreateFile C:\\w\\a: The system cannot find the path specified.`, connect.CodeNotFound},
		// The daemon's own install, not the user's files: still a server fault.
		{"missing binary", `daemon command "fs.search" failed: ripgrep failed: fork/exec /usr/local/bin/rg: no such file or directory`, connect.CodeInternal},
		{"anything else", `daemon command "fs.read_file" failed: read /w/a.txt: input/output error`, connect.CodeInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &Service{deps: Deps{Router: &fsFailRouter{err: errors.New(tc.err)}}}
			var resp struct{}
			err := svc.sendCommand(fsProxyContext(), fsProxyTestUser, machinewake.Target{}, "fs.read_file", map[string]any{}, &resp, 1000)
			require.Error(t, err)
			assert.Equal(t, tc.want, svcerr.Code(err))
		})
	}
}
