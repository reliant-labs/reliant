// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package repo

import (
	"context"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Repository is the slice of rowreads.Repo the repo handlers use.
type Repository interface {
	UpdateProject(ctx context.Context, project *db.Project, userID string) error

	GetRepo(ctx context.Context, id string) (*core.Repo, error)
	GetRepoByProjectAndPath(ctx context.Context, projectID, relativePath string) (*core.Repo, error)
	// ListRepoForgeAppsByProject is every forge app recorded in the
	// project's repos (repo_forge_apps), for ListRepos' Repo.forge_apps.
	ListRepoForgeAppsByProject(ctx context.Context, projectID string) ([]core.RepoForgeApp, error)
	CreateRepo(ctx context.Context, repo *core.Repo) error
	DeleteRepo(ctx context.Context, id string) error

	// Installs is each machine's checkout of the project and who owns each
	// machine (projectcheckout.Resolve).
	daemonplacement.Installs
}

// RepoLister is a project's nested repos. store.RepoExtStore satisfies it.
type RepoLister interface {
	ListReposByProject(ctx context.Context, projectID string) ([]*core.Repo, error)
}

// Sender sends one request/response command to the machine holding a
// project's checkout. *toolexec.NATSDaemonRouter implements it.
type Sender interface {
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	// PlacementDaemonID ranks the machines holding a checkout the way the
	// project's other work is placed (daemonplacement.Machines).
	PlacementDaemonID(ctx context.Context, userID, daemonID string) (string, error)
}
