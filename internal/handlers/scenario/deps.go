// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies
// Repository.
package scenario

import (
	"context"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
)

// ProjectReader reads a project by id. It checks no owner: every caller
// decides access on the row it returns. store.ProjectExtStore satisfies it.
type ProjectReader interface {
	GetProject(ctx context.Context, id string) (*db.Project, error)
}

// Repository is what the scenario handlers read through the repository to
// feed workflowsource.Loader and launch, which resolve the workflows a
// scenario runs.
type Repository interface {
	GetProjectWorkflowsJSON(ctx context.Context, projectID string) (*string, error)

	// Installs is each machine's checkout of the project and who owns each
	// machine (projectcheckout.Resolve).
	daemonplacement.Installs
}

// Scenarios is the workflow_scenarios rows the handlers find, list, write,
// record results on and delete. store.WorkflowScenarioExtStore satisfies it.
type Scenarios interface {
	FindWorkflowScenario(ctx context.Context, id string) (*db.WorkflowScenario, error)
	ListDraftWorkflowScenarios(ctx context.Context, draftID string) ([]*db.WorkflowScenario, error)
	InsertWorkflowScenario(ctx context.Context, s *db.WorkflowScenario) error
	RecordWorkflowScenarioResult(ctx context.Context, id string, status string, result string) error
	RemoveWorkflowScenario(ctx context.Context, id string) error
}

// Drafts is the caller's saved workflows, each read scoped to what the caller
// may see. workflowdrafts.Service satisfies it.
type Drafts interface {
	GetWorkflowDraft(ctx context.Context, id string) (*db.WorkflowDraft, error)
	GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
	GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
}

// ProjectConfigs reads the synced project scenarios column of a project's
// config record, and nothing else from it. It returns svcerr.NotFound when the
// project has no record. store.ProjectConfigExtStore satisfies it.
type ProjectConfigs interface {
	GetProjectScenariosJSON(ctx context.Context, projectID string) (*string, error)
}

// Sender runs a command on the machine holding a project's checkout.
// *toolexec.NATSDaemonRouter implements it.
type Sender interface {
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	// PlacementDaemonID ranks the machines holding a checkout the way the
	// project's other work is placed (daemonplacement.Machines).
	PlacementDaemonID(ctx context.Context, userID, daemonID string) (string, error)
}
