// Copyright (c) 2026 Reliant Labs
package project

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/google/uuid"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// A project with no checkout is created with a name alone, asks no machine
// anything, and gets the main worktree and seed config a no-machine chat
// needs.
func TestCreateProjectNoCheckout(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	userID := "user-no-checkout-" + uuid.NewString()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)

	router := &mkdirRecordingRouter{}
	s := newProjectService(t, rowreads.WithRepo(repo), router)
	resp, err := s.CreateProject(ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: " GTM ", NoCheckout: true}))
	require.NoError(t, err)
	p := resp.Msg.GetProject()
	assert.True(t, p.GetNoCheckout())
	assert.False(t, p.GetIsGitRepo())
	assert.Equal(t, "GTM", p.GetName())
	assert.True(t, strings.HasPrefix(p.GetPath(), noCheckoutPathPrefix), p.GetPath())
	assert.Nil(t, resp.Msg.GetProjectDaemon())

	router.mu.Lock()
	assert.Empty(t, router.mkdired, "no machine is asked anything")
	assert.Empty(t, router.unpinned, "no machine is asked anything")
	router.mu.Unlock()

	stored, err := rowreads.Of(repo).GetProjectByPathAndUser(ctx, p.GetPath(), userID)
	require.NoError(t, err)
	assert.True(t, stored.NoCheckout, "read back from the row")
	mains, err := rowreads.Of(repo).ListMainWorktreesForUser(ctx, userID, []string{p.GetId()})
	require.NoError(t, err)
	require.Len(t, mains, 1, "the main worktree a no-machine chat binds to")
	daemons, err := rowreads.Of(repo).ListProjectDaemonsForProject(ctx, p.GetId())
	require.NoError(t, err)
	assert.Empty(t, daemons, "on no machine")

	// A second one of the same name is a second project: the path is the id's.
	again, err := s.CreateProject(ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "GTM", NoCheckout: true}))
	require.NoError(t, err)
	assert.NotEqual(t, p.GetPath(), again.Msg.GetProject().GetPath())
}

func TestCreateProjectNoCheckoutRefusesAFolderOrAMachine(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "user-no-checkout-refusals")
	s := newProjectService(t, rowreads.WithRepo(repo), &mkdirRecordingRouter{})
	daemon := "daemon-1"
	for name, req := range map[string]*reliantv1.CreateProjectRequest{
		"no name":  {NoCheckout: true},
		"a path":   {Name: "x", Path: "/home/me/x", NoCheckout: true},
		"a daemon": {Name: "x", DaemonId: &daemon, NoCheckout: true},
	} {
		_, err := s.CreateProject(ctx, connect.NewRequest(req))
		require.Error(t, err, name)
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(svcerr.ToConnect(err)), name)
	}
}

// Checkout mutations must refuse before any machine or config-sync command.
func TestNoCheckoutRefusesInstallation(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	userID := "user-install-nocheckout-" + uuid.NewString()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	router := &noCheckoutCommandRouter{t: t}
	s := newProjectService(t, rowreads.WithRepo(repo), router)
	created, err := s.CreateProject(ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "GTM", NoCheckout: true}))
	require.NoError(t, err)
	id := created.Msg.Project.Id
	for _, rpc := range []string{"attach", "installed"} {
		t.Run(rpc, func(t *testing.T) {
			var err error
			if rpc == "attach" {
				_, err = s.AttachProjectToDaemon(ctx, connect.NewRequest(&reliantv1.AttachProjectToDaemonRequest{ProjectId: id, DaemonId: "daemon-1", Path: "/tmp/project"}))
			} else {
				_, err = s.MarkProjectInstalled(ctx, connect.NewRequest(&reliantv1.MarkProjectInstalledRequest{ProjectId: id, DaemonId: "daemon-1", Path: "/tmp/project"}))
			}
			require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(svcerr.ToConnect(err)))
			checkouts, err := rowreads.Of(repo).ListProjectDaemonsForProject(ctx, id)
			require.NoError(t, err)
			assert.Empty(t, checkouts)
		})
	}
}

type noCheckoutCommandRouter struct {
	mkdirRecordingRouter
	t *testing.T
}

func (r *noCheckoutCommandRouter) SendDaemonCommandToDaemon(context.Context, string, string, string, []byte, int32) ([]byte, error) {
	r.t.Error("no-checkout project sent a machine command")
	return nil, nil
}

func (r *noCheckoutCommandRouter) SendDaemonCommand(context.Context, string, string, []byte, int32) ([]byte, error) {
	r.t.Error("no-checkout project sent an unpinned machine command")
	return nil, nil
}

// Connecting a machine never makes a folder for a project with no checkout.
func TestProjectDirHeal_SkipsAProjectWithNoCheckout(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	userID := "user-heal-nocheckout-" + uuid.NewString()
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	router := &mkdirRecordingRouter{}
	s := newProjectService(t, rowreads.WithRepo(repo), router)
	resp, err := s.CreateProject(ctx, connect.NewRequest(&reliantv1.CreateProjectRequest{Name: "GTM", NoCheckout: true}))
	require.NoError(t, err)

	require.NoError(t, s.ensureProjectDirsOnDaemon(userID, "daemon-1"))
	router.mu.Lock()
	defer router.mu.Unlock()
	assert.NotContains(t, router.mkdired, resp.Msg.GetProject().GetPath())
}
