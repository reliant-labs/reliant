package project_test

import (
	"context"
	"fmt"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	project "github.com/reliant-labs/reliant/internal/handlers/project"
)

func TestListProjectDaemons_Generated(t *testing.T) {
	t.Parallel()

	store := &project.MockRepository{
		ListProjectsFunc: func(_ context.Context, f db.ProjectFilters) ([]*db.Project, error) {
			if f.UserID != "test-user" || f.Offset > 0 {
				return nil, nil
			}
			return []*db.Project{ownedProject()}, nil
		},
		ListProjectDaemonsForProjectsFunc: func(_ context.Context, projectIDs []string) ([]*core.ProjectDaemon, error) {
			var out []*core.ProjectDaemon
			for _, projectID := range projectIDs {
				out = append(out,
					&core.ProjectDaemon{ProjectID: projectID, DaemonID: "d-1", Path: "/work"},
					&core.ProjectDaemon{ProjectID: projectID, DaemonID: "d-2", Path: "/work", InstallState: core.ProjectInstallInstalling},
				)
			}
			return out, nil
		},
	}
	svc := newService(t, store, nil)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListProjectDaemonsRequest, pb.ListProjectDaemonsResponse]{
		{
			Name: "every daemon of every one of the caller's projects is listed, with its install state",
			Req:  connect.NewRequest(&pb.ListProjectDaemonsRequest{}),
			Ctx:  project.AuthedContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.ListProjectDaemonsResponse]) {
				got := resp.Msg.GetProjectDaemons()
				if len(got) != 2 || got[0].GetDaemonId() != "d-1" || got[1].GetDaemonId() != "d-2" {
					t.Fatalf("project daemons = %v, want p-1 on d-1 and d-2", got)
				}
				// A row from before install states existed is installed.
				if got[0].GetInstallState() != pb.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLED ||
					got[1].GetInstallState() != pb.ProjectInstallState_PROJECT_INSTALL_STATE_INSTALLING {
					t.Fatalf("install states = %v, %v", got[0].GetInstallState(), got[1].GetInstallState())
				}
			},
		},
	}, svc.ListProjectDaemons)
}

// A user with more projects than one page of ListProjects has every one's
// checkouts listed: the least recently active ones were once left out, and a
// group chat then skipped cloning them and failed to start (2026-12-14).
func TestListProjectDaemons_ListsProjectsPastTheFirstPage(t *testing.T) {
	project.SetListProjectDaemonsPage(t, 2)
	projects := make([]*db.Project, 5)
	for i := range projects {
		p := ownedProject()
		p.ID = fmt.Sprintf("p-%d", i)
		projects[i] = p
	}
	// The pages as read: activity between two reads moved p-1 down a place,
	// so the second page repeats it. It is listed once.
	pages := map[int][]*db.Project{
		0: {projects[0], projects[1]},
		2: {projects[1], projects[2]},
		4: {projects[3], projects[4]},
	}
	store := &project.MockRepository{
		ListProjectsFunc: func(_ context.Context, f db.ProjectFilters) ([]*db.Project, error) {
			if f.Limit != 2 {
				t.Errorf("ListProjects limit = %d, want the page size 2", f.Limit)
			}
			return pages[f.Offset], nil
		},
		ListProjectDaemonsForProjectsFunc: func(_ context.Context, projectIDs []string) ([]*core.ProjectDaemon, error) {
			out := make([]*core.ProjectDaemon, 0, len(projectIDs))
			for _, id := range projectIDs {
				out = append(out, &core.ProjectDaemon{ProjectID: id, DaemonID: "d-1", Path: "/work/" + id})
			}
			return out, nil
		},
	}
	svc := newService(t, store, nil)

	resp, err := svc.ListProjectDaemons(project.AuthedContext(t), connect.NewRequest(&pb.ListProjectDaemonsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	for _, pd := range resp.Msg.GetProjectDaemons() {
		seen[pd.GetProjectId()]++
	}
	for _, p := range projects {
		if seen[p.ID] != 1 {
			t.Errorf("project %s listed %d times, want once (got %v)", p.ID, seen[p.ID], seen)
		}
	}
}
