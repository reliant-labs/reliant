package mlremediator

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// The behavioural surface is split so a test stubs just the seam it needs:
//
//   - ControlPlane — the outbound connection (PullMlRemediationWork,
//     ReportMlRemediation), implemented by *Client.
//   - Ledger       — the training-run ledger's rewind rpcs
//     (ListMlRunCheckpoints, RewindMlRun), also *Client.
//   - Service      — the executor itself, implemented by *Executor.
//   - Inspector    — its state (history, queue, halt), also *Executor.
//   - LocalRecord  — the Events record and its replay, implemented by
//     Recorder.
//   - ReportQueue  — the bounded report buffer, implemented by *Buffer.
//
// Report, Work, Approval, Signal and ExecutorInfo are wire carriers.

// ControlPlane is the executor's outbound connection to the control plane.
type ControlPlane interface {
	// Pull long-polls the approved actions and signals for this cluster,
	// carrying the executor's version, policy digest, mode, leader and
	// permissions self-check.
	Pull(ctx context.Context, cursor string, info ExecutorInfo) (Work, error)
	// Report sends transitions; the server dedupes per (actionId,
	// transition, occurrenceId).
	Report(ctx context.Context, digest, mode string, rs []Report) error
}

// Ledger is the training-run ledger a rewind reads and fences through, on
// the executor's ml:remediate token.
type Ledger interface {
	// Checkpoints lists a run's published (fenced, durable) checkpoints.
	Checkpoints(ctx context.Context, runUID string) ([]LedgerCheckpoint, error)
	// Rewind opens the next attempt from a checkpoint and fences the
	// rewound one, before the run's workers restart.
	Rewind(ctx context.Context, r RewindRequest) (Rewound, error)
}

// Service is the executor: a leader-elected runnable that plans, records and
// reports.
type Service interface {
	// Init registers the informers' handlers and detects the run CRDs.
	Init(ctx context.Context) error
	// Start runs until ctx ends.
	Start(ctx context.Context) error
	// NeedLeaderElection is true: only the leader plans and reports.
	NeedLeaderElection() bool
	// Poke asks for a plan soon.
	Poke()
	// PlanOnce plans now and emits every transition not reported yet.
	PlanOnce(ctx context.Context) error
	// Emit records a report once and queues it.
	Emit(ctx context.Context, r Report)
	// Flush sends queued reports until the queue empties or a send fails.
	Flush(ctx context.Context)
	// Input gathers the planner's input from the cache.
	Input(ctx context.Context) (mlremediate.Input, error)
	// SelfCheck is what the executor holds, one entry per rule.
	SelfCheck(ctx context.Context) []string
}

// Inspector is what the executor shows of its state, for logs and tests.
type Inspector interface {
	// Watched names the run CRDs the executor watches.
	Watched() []schema.GroupVersionKind
	// History is every report emitted or replayed.
	History() []Report
	// Queued counts the reports waiting for the control plane.
	Queued() int
	// Halted says whether a budget halt (R7) holds.
	Halted() bool
}

// LocalRecord is the executor's record on the cluster (R6).
type LocalRecord interface {
	// Record writes the report's Events.
	Record(ctx context.Context, r Report) error
	// Replay reads back the reports the cluster still holds.
	Replay(ctx context.Context) ([]Report, error)
}

// ReportQueue holds reports not yet accepted.
type ReportQueue interface {
	// Add queues a report unless its key is queued.
	Add(r Report)
	// Peek returns up to n reports, oldest first.
	Peek(n int) []Report
	// Ack removes accepted reports.
	Ack(rs []Report)
	// Len counts the queued reports.
	Len() int
	// Dropped counts the reports dropped past the bound.
	Dropped() int
}

var (
	_ ControlPlane = (*Client)(nil)
	_ Ledger       = (*Client)(nil)
	_ Service      = (*Executor)(nil)
	_ Inspector    = (*Executor)(nil)
	_ LocalRecord  = Recorder{}
	_ ReportQueue  = (*Buffer)(nil)
)
