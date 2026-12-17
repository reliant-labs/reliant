// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package engine_run

import (
	"context"

	"connectrpc.com/connect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// Runs is reliant.v1's RunService (internal/handlers/run's *Service): THE
// shared seam. Every run Engine starts, reads or cancels goes through the same
// code, ownership checks and idempotency keys as a reliant.v1 run, so the two
// APIs cannot drift in semantics (design §3.1). TestEveryRPCGoesThroughTheSeam
// holds every rpc of EngineRunService to it.
type Runs interface {
	// Start starts msg for the caller (reliant.v1 RunService.Start).
	Start(ctx context.Context, msg *reliantv1.StartRunRequest, opts runstart.Options) (*reliantv1.Run, error)
	// GetRun reads a run the caller owns; any other is NotFound.
	GetRun(ctx context.Context, req *connect.Request[reliantv1.GetRunRequest]) (*connect.Response[reliantv1.GetRunResponse], error)
	// CancelRun hard-stops a run the caller owns.
	CancelRun(ctx context.Context, req *connect.Request[reliantv1.CancelRunRequest]) (*connect.Response[reliantv1.CancelRunResponse], error)
}

// Records reads and writes engine_runs, Engine's record of the runs it
// started. store.EngineRunExtStore satisfies it.
type Records interface {
	RecordEngineRun(ctx context.Context, r store.EngineRun) error
	GetEngineRun(ctx context.Context, runID string) (view store.EngineRunView, found bool, err error)
	ListEngineRuns(ctx context.Context, f store.EngineRunFilters) (runs []store.EngineRunView, more bool, err error)
}

// Events reads a run's event log after a seq, checking the caller owns the
// run (runlog.Service).
type Events interface {
	Events(ctx context.Context, userID, runID string, afterSeq int64, limit int) ([]core.RunLogEvent, error)
}

// EndUsers resolves the app's own id for an end user to Reliant Engine's
// end-user principal in the app's org, creating it on first use
// (endusers.Service).
type EndUsers interface {
	Resolve(ctx context.Context, orgID, externalID string) (*core.EndUser, error)
}

// OrgResolver names the org a request acts in: a machine credential's own
// org, else the caller's default (orgs.Resolver.ActingOrg).
type OrgResolver interface {
	ActingOrg(ctx context.Context, userID, requested string) (string, error)
}

// Admission decides whether an org may start an Engine run now: its Engine
// rate is configured and its wallet covers a node execution
// (engineadmission.Service). A refusal is an *engineadmission.Refusal.
type Admission interface {
	Admit(ctx context.Context, orgID string) error
}

// Catalog resolves a workflow ref ("name", "name@v3", "name@label") to the
// published version a run is pinned to, in the org the caller acts in
// (workflowcatalog.Resolver).
type Catalog interface {
	Resolve(ctx context.Context, userID, orgID, ref string) (*workflowcatalog.Resolved, error)
}

// AppProjects returns the app's hidden app project in its org, creating it
// on first use (store.EnsureEngineAppProject).
type AppProjects interface {
	EnsureEngineAppProject(ctx context.Context, userID, orgID string) (*core.Project, error)
}

// Gate is the part of featuregate.Gate that this package uses through Deps.Gate:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Gate interface {
	Allowed(ctx context.Context, f featuregate.Feature, userID string, orgID string) (bool, error)
}
