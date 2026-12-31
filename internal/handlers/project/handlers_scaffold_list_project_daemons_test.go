package project_test

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/orgs"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/projectaccess"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	project "github.com/reliant-labs/reliant/internal/handlers/project"
)

// The complete read replaces pagination; denied rows on either side of the
// former 500-row boundary must never reach either checkout batch.
func TestListProjectDaemons_TenantIsolation(t *testing.T) {
	t.Parallel()
	for _, allDenied := range []bool{false, true} {
		t.Run(fmt.Sprintf("allDenied=%t", allDenied), func(t *testing.T) {
			ctx := authz.WithCredentialOrg(authz.WithMembership(project.AuthedContext(t), orgs.New(orgSource{})), "acme")
			var projects []*db.Project
			var want []string
			for i := 0; i < 505; i++ {
				p := ownedProject()
				p.ID = fmt.Sprintf("p-%03d", i)
				org := "acme"
				switch i % 4 {
				case 0:
					if allDenied {
						p.UserID = "another-owner"
					} else {
						want = append(want, p.ID)
					}
				case 1:
					p.UserID = "another-owner"
				case 2:
					org = "departed"
				case 3:
					org = "home" // still a member, but the credential is for acme
				}
				p.OrgID = &org
				projects = append(projects, p)
			}
			checkoutReads, nestedReads := 0, 0
			checkIDs := func(ids []string) {
				t.Helper()
				if !slices.Equal(ids, want) {
					t.Fatalf("batch IDs = %v, want only authorized IDs %v", ids, want)
				}
			}
			repo := &project.MockRepository{
				ListProjectsFunc: func(_ context.Context, f db.ProjectFilters) ([]*db.Project, error) {
					if f.UserID != "test-user" || !f.All || f.Org != nil {
						t.Fatalf("owner enumeration filters = %+v", f)
					}
					return projects, nil
				},
				ListProjectDaemonsForProjectsFunc: func(_ context.Context, ids []string) ([]*core.ProjectDaemon, error) {
					checkoutReads++
					checkIDs(ids)
					var rows []*core.ProjectDaemon
					for _, id := range ids {
						rows = append(rows, &core.ProjectDaemon{ProjectID: id, DaemonID: "d-1", Path: "/work/" + id})
					}
					return rows, nil
				},
			}
			installs := &project.MockDaemonInstalls{
				ListProjectDaemonReposForProjectsFunc: func(_ context.Context, ids []string) ([]*core.ProjectDaemonRepo, error) {
					nestedReads++
					checkIDs(ids)
					return nil, nil
				},
			}
			svc := project.NewTestProject(t, withDeps(project.Deps{
				Logger: testkit.Logger(t), Config: &config.Config{},
				Repo: repo, Installs: installs,
				ProjectRows: &project.MockProjectReader{}, Machines: &project.MockDaemonReader{},
				Repos: &project.MockRepoLister{}, Lookups: &project.MockProjectLookups{},
				Detachments: &project.MockDetachments{}, Projects: &projectaccess.MockService{},
				Purges: &project.MockProjectPurges{}, ProjectConfigs: &project.MockProjectConfigs{},
				Ledger: &project.MockMoveLedger{}, Shared: &project.MockSharedProjects{},
				Merges: &project.MockProjectMerges{},
			}))
			resp, err := svc.ListProjectDaemons(ctx, connect.NewRequest(&pb.ListProjectDaemonsRequest{}))
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range resp.Msg.GetProjectDaemons() {
				got = append(got, row.GetProjectId())
			}
			if !slices.Equal(got, want) || checkoutReads != 1 || nestedReads != 1 {
				t.Fatalf("response IDs = %v, want %v; checkout/nested reads = %d/%d", got, want, checkoutReads, nestedReads)
			}
		})
	}
}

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
	t.Parallel()
	projects := make([]*db.Project, 501)
	for i := range projects {
		p := ownedProject()
		p.ID = fmt.Sprintf("p-%d", i)
		p.LastActive = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		projects[i] = p
	}
	reads := 0
	store := &project.MockRepository{
		ListProjectsFunc: func(_ context.Context, f db.ProjectFilters) ([]*db.Project, error) {
			reads++
			if f.UserID != "test-user" || !f.All || f.Offset != 0 {
				t.Fatalf("ListProjects filters = %+v, want a single complete owner read", f)
			}
			// All timestamps initially tie. Activity promotes the unread last
			// project ahead of the old first-page boundary after this snapshot.
			snapshot := slices.Clone(projects)
			projects[len(projects)-1].LastActive = time.Now()
			projects = append(projects[len(projects)-1:], projects[:len(projects)-1]...)
			return snapshot, nil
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
	if reads != 1 {
		t.Fatalf("project reads = %d, want one snapshot", reads)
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
