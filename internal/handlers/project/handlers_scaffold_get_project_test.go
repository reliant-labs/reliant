package project_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/db"
	project "github.com/reliant-labs/reliant/internal/handlers/project"
)

func TestGetProject_Generated(t *testing.T) {
	t.Parallel()

	unrouted := newService(t, ownedProjectRepo(t), nil)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetProjectRequest, pb.GetProjectResponse]{
		{
			Name:    "a project the caller does not own is not found",
			Req:     connect.NewRequest(&pb.GetProjectRequest{ProjectId: "p-2"}),
			Ctx:     project.AuthedContext(t),
			WantErr: connect.CodeNotFound,
		},
		{
			Name: "without a daemon the stored git flag is kept",
			Req:  connect.NewRequest(&pb.GetProjectRequest{ProjectId: "p-1"}),
			Ctx:  project.AuthedContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.GetProjectResponse]) {
				if got := resp.Msg.GetProject(); got.GetId() != "p-1" || got.GetPath() != creatorPath || !got.GetIsGitRepo() {
					t.Fatalf("project = %v, want p-1 at its creator path, a git repository", got)
				}
			},
		},
	}, unrouted.GetProject)

	// GetProject declares NO_SIDE_EFFECTS: it neither asks a machine nor
	// writes, even when a machine would report the flag differently. The
	// machine's config sync reconciles it (ToolsDaemonService).
	store := ownedProjectRepo(t)
	store.UpdateProjectFunc = func(context.Context, *db.Project, string) error {
		t.Error("GetProject wrote the project row; it is a read")
		return nil
	}
	asked := false
	quiet := newService(t, store, fakeDaemon(func(commandType string, _ []byte) ([]byte, error) {
		asked = true
		return []byte(`{"is_git_repo":false}`), nil
	}))
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetProjectRequest, pb.GetProjectResponse]{
		{
			Name: "a read serves the stored git flag and asks no machine",
			Req:  connect.NewRequest(&pb.GetProjectRequest{ProjectId: "p-1"}),
			Ctx:  project.AuthedContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.GetProjectResponse]) {
				if !resp.Msg.GetProject().GetIsGitRepo() {
					t.Fatal("the stored git flag must be served as stored")
				}
				if asked {
					t.Fatal("GetProject sent a daemon command; it is a read")
				}
			},
		},
	}, quiet.GetProject)
}
