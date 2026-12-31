package worktree

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/reliant-labs/reliant/internal/projectaccess"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Deps holds dependencies for the worktree service. The composition graph
// constructs it (internal/app/compose.go), and the api root mounts it with the
// machine-wake interceptor (apiMountOptions): a worktree lives on one of the
// user's machines, and a request that finds that machine asleep wakes it. The
// rpc methods on *Service are where this service's logic lives; see the forge
// `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo reads and writes worktrees, their projects, repos and chats
	// (deps.go).
	Repo Repository
	// Locks takes the run-control lock of each chat archived with a
	// worktree (RunControlLocks, deps.go).
	Locks RunControlLocks
	// Refetch tells the user's clients to re-read what a write changed
	// (UserRefetch, deps.go).
	Refetch UserRefetch
	// Chats reads the chat a worktree is placed for (store.ChatsWithActivityExtStore).
	Chats Chats
	// Rows reads a worktree, looks up a create's prior row and deletes a
	// worktree (deps.go).
	Rows Rows
	// Projects reads a project the caller may write (owner and org decided
	// together: projectaccess).
	Projects projectaccess.Service
	// ProjectRows reads a project row with no owner check (deps.go).
	ProjectRows ProjectReader
	// Repos lists a project's nested repos (deps.go).
	Repos RepoLister
	// Daemons reads a machine's row (deps.go).
	Daemons DaemonReader
	// Recoveries is the recovery journal (deps.go).
	Recoveries Recoveries
	// GitCredentials resolves the owner's current credential only at call time.
	GitCredentials GitCredentialProvider
	// Router carries each worktree command to the machine that holds the
	// workspace. A router that can also resume a suspended machine
	// (machinewake.Resumer) has asleep machines woken; see wake. The API
	// server always has one; without it every rpc that needs the machine
	// fails, and the DB-only rpcs still answer.
	// forge:optional-dep
	Router Router
	// Temporal cancels the workflows of the chats archived with a worktree.
	// Without it archiving leaves them running to their own end.
	// forge:optional-dep
	Temporal WorkflowCanceler
	// Settler removes an archived worktree's directory when that is provably
	// safe (worktreesweep). Without it archiving leaves the directory for the
	// periodic sweep, and a permanent delete does not wait on the machine.
	// forge:optional-dep
	Settler Settler
	// PRLinks records which chats a pull request CreateWorktreePR opens was
	// produced by (chat_pr_links). Without it the pull request is opened and
	// no chat is linked to it.
	// forge:optional-dep
	PRLinks PRLinker
}

// Router is the slice of toolexec.DaemonRouter the worktree handlers use.
type Router interface {
	SendDaemonCommand(ctx context.Context, userID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
	ResolveDaemonID(ctx context.Context, userID string) (string, error)
}

// WorkflowCanceler cancels a running Temporal workflow. client.Client
// implements it.
type WorkflowCanceler interface {
	CancelWorkflow(ctx context.Context, workflowID string, runID string) error
}

// Settler is what archiving needs from the sweep: one immediate attempt to
// settle the directory of a worktree that was just archived.
// *worktreesweep.Sweeper implements it.
type Settler interface {
	Settle(ctx context.Context, userID string, cand *core.ReclaimCandidate)
	SettleBlocking(ctx context.Context, userID string, cand *core.ReclaimCandidate) *core.CleanupMetadata
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("worktree: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("worktree: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("worktree: Deps.Repo is required")
	}
	if d.Locks == nil {
		return fmt.Errorf("worktree: Deps.Locks is required")
	}
	if d.Refetch == nil {
		return fmt.Errorf("worktree: Deps.Refetch is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("worktree: Deps.Chats is required")
	}
	if d.Rows == nil {
		return fmt.Errorf("worktree: Deps.Rows is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("worktree: Deps.Projects is required")
	}
	if d.ProjectRows == nil {
		return fmt.Errorf("worktree: Deps.ProjectRows is required")
	}
	if d.Repos == nil {
		return fmt.Errorf("worktree: Deps.Repos is required")
	}
	if d.Daemons == nil {
		return fmt.Errorf("worktree: Deps.Daemons is required")
	}
	if d.Recoveries == nil {
		return fmt.Errorf("worktree: Deps.Recoveries is required")
	}
	if d.GitCredentials == nil {
		return fmt.Errorf("worktree: Deps.GitCredentials is required")
	}
	return nil
}

// Service implements the worktree Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedWorktreeServiceHandler
	deps Deps
}

// New creates a new worktree service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{deps: deps}, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "worktree"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewWorktreeServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {
	// No HTTP endpoints by default. Example:
	//   mux.Handle("POST /api/callbacks/oauth", stack(http.HandlerFunc(s.HandleOAuthCallback)))
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_worktree_proto
