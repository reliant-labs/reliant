package project

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/store"
)

// newProjectService builds the service over a repository and a daemon router,
// the two collaborators server.go hands it, through the generated harness
// (which fills Logger and Config).
func newProjectService(t *testing.T, repo Repository, router Router) *Service {
	t.Helper()
	svc := NewTestProject(t, WithProjectDeps(withStores(Deps{Merges: &MockProjectMerges{}, Repo: repo, Projects: projectaccesstest.For(repo), Router: router})))
	// What an attach learns after its response must finish before the
	// test's database goes away.
	t.Cleanup(svc.WaitForCheckoutFacts)
	return svc
}

// withStores wires the stores over d.Repo's database when it has one, as the
// composition root does; a fake repository leaves the roles as mocks.
func withStores(d Deps) Deps {
	r, ok := d.Repo.(interface{ ORM() *orm.Client })
	if !ok {
		return d
	}
	if d.ProjectRows == nil {
		d.ProjectRows = store.NewProjectExtStore(r.ORM())
	}
	if d.Machines == nil {
		d.Machines = store.NewDaemonExtStore(r.ORM())
	}
	if d.Repos == nil {
		d.Repos = store.NewRepoExtStore(r.ORM())
	}
	if d.Detachments == nil {
		d.Detachments = store.NewProjectDaemonDetachmentExtStore(r.ORM())
	}
	if d.Lookups == nil {
		d.Lookups = store.NewProjectExtStore(r.ORM())
	}
	if d.Installs == nil {
		d.Installs = store.NewProjectDaemonExtStore(r.ORM())
	}
	if d.Tags == nil {
		d.Tags = store.NewProjectExtStore(r.ORM())
	}
	if d.AppLinks == nil {
		d.AppLinks = store.NewProjectHostedAppLinkExtStore(r.ORM())
	}
	if d.TagCounts == nil {
		d.TagCounts = projectgroups.Resolver{ByID: store.NewProjectExtStore(r.ORM()), Tagged: store.NewShareEventExtStore(r.ORM())}
	}
	return d
}

// placesAsNamed gives a test router the placement the project handlers rank
// checkouts by (daemonplacement.Machines): every named machine places as
// itself, and default resolution is "test-daemon-id", as toolexectest.Stub
// resolves it.
type placesAsNamed struct{}

func (placesAsNamed) PlacementDaemonID(_ context.Context, _, daemonID string) (string, error) {
	if daemonID == "" {
		return "test-daemon-id", nil
	}
	return daemonID, nil
}
