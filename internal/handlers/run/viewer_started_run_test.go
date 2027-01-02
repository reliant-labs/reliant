package run

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A run an agent started from a shared chat stays its owner's: who reads the
// shared chat, as a viewer, by being named on its project or as a member at any
// level, can neither read nor control nor list the run.
func TestSharingAChatSharesNoRunItStarted(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	run := f.SeedStartedRun(t)
	svc := NewTestRun(t, WithRunDeps(Deps{
		Repo: rowreads.WithRepo(repo), RunLists: store.NewRunListExtStore(repo.ORM()), Orgs: f.Membership,
		Workflows: store.NewWorkflowExtStore(repo.ORM()), ChatRows: store.NewChatExtStore(repo.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(repo.ORM()),
	}))
	list := func(ctx context.Context, req *reliantv1.ListRunsRequest) ([]*reliantv1.Run, error) {
		resp, err := svc.ListRuns(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg.Runs, nil
	}

	got, err := svc.GetRun(f.Owner, connect.NewRequest(&reliantv1.GetRunRequest{RunId: run}))
	require.NoError(t, err)
	require.Equal(t, run, got.Msg.Run.GetId())
	started, err := list(f.Owner, &reliantv1.ListRunsRequest{ParentChatId: &f.ChatID})
	require.NoError(t, err)
	require.Len(t, started, 1, "the owner lists the run the shared chat started")

	calls := map[string]func(context.Context) error{
		"GetRun": func(ctx context.Context) error {
			_, err := svc.GetRun(ctx, connect.NewRequest(&reliantv1.GetRunRequest{RunId: run}))
			return err
		},
		"PauseRun": func(ctx context.Context) error {
			_, err := svc.PauseRun(ctx, connect.NewRequest(&reliantv1.PauseRunRequest{RunId: run}))
			return err
		},
		"ResumeRun": func(ctx context.Context) error {
			_, err := svc.ResumeRun(ctx, connect.NewRequest(&reliantv1.ResumeRunRequest{RunId: run}))
			return err
		},
		"CancelRun": func(ctx context.Context) error {
			_, err := svc.CancelRun(ctx, connect.NewRequest(&reliantv1.CancelRunRequest{RunId: run}))
			return err
		},
		"InterruptRun": func(ctx context.Context) error {
			_, err := svc.InterruptRun(ctx, connect.NewRequest(&reliantv1.InterruptRunRequest{RunId: run}))
			return err
		},
		"SignalRun": func(ctx context.Context) error {
			_, err := svc.SignalRun(ctx, connect.NewRequest(&reliantv1.SignalRunRequest{RunId: run}))
			return err
		},
		"ListRuns of its children": func(ctx context.Context) error {
			_, err := list(ctx, &reliantv1.ListRunsRequest{ParentId: &run})
			return err
		},
		"ListRuns of its chat": func(ctx context.Context) error {
			_, err := list(ctx, &reliantv1.ListRunsRequest{SessionId: &run})
			return err
		},
	}
	refused := func(t *testing.T, who string) {
		t.Helper()
		for name, call := range calls {
			require.Equal(t, connect.CodeNotFound, svcerr.Code(call(f.Viewer)), "%s, %s", who, name)
		}
		for name, req := range map[string]*reliantv1.ListRunsRequest{
			"all runs": {}, "the shared chat's runs": {ParentChatId: &f.ChatID}, "the project's runs": {ProjectId: &f.ProjectID},
		} {
			runs, err := list(f.Viewer, req)
			require.NoError(t, err, "%s, %s", who, name)
			require.Empty(t, runs, "%s, %s", who, name)
		}
	}
	refused(t, "viewer")
	t.Run("named on the private project", func(t *testing.T) {
		f.NameViewer(t)
		refused(t, "someone named on the project")
	})
	for _, role := range []core.ChatMemberRole{core.ChatMemberView, core.ChatMemberReply, core.ChatMemberManage} {
		f.GrantOnSharedChat(t, role)
		refused(t, "member at "+string(role))
	}
}
