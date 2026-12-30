// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
package retention

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// ChatUpdates finds the chats with aged updates and compacts them, a batch
// at a time. store.ChatUpdateExtStore satisfies it.
type ChatUpdates interface {
	ChatsDueForCompaction(ctx context.Context, cutoff time.Time, afterChatID string, limit int) ([]store.ChatCompactionDue, error)
	CompactChatUpdates(ctx context.Context, chatID string, after int64, cutoff time.Time, limit int) (store.ChatCompactionBatch, error)
}

// Steps walks the finished root runs and prunes their internal steps,
// recording each run deferred or done. store.StepExecutionExtStore
// satisfies it.
type Steps interface {
	StepRetentionRoots(ctx context.Context, cutoff time.Time, afterAt time.Time, afterID string, limit int) ([]store.StepRetentionRoot, error)
	DeferredStepRetentionRoots(ctx context.Context, afterID string, limit int) ([]string, error)
	PruneRunSteps(ctx context.Context, rootID string, cutoff time.Time, limit int) (int64, error)
	RunStepsLeft(ctx context.Context, rootID string, cutoff time.Time) (bool, error)
	RunHasUnprunableWorkflows(ctx context.Context, rootID string, cutoff time.Time) (bool, error)
	DeferStepRetentionRoot(ctx context.Context, rootID string) error
	ClearStepRetentionRoot(ctx context.Context, rootID string) error
}

// Observations prunes the node observations of finished root runs,
// recording each run deferred or done. store.NodeObservationExtStore
// satisfies it.
type Observations interface {
	DeferredObservationRetentionRoots(ctx context.Context, afterID string, limit int) ([]string, error)
	PruneRunObservations(ctx context.Context, rootID string, cutoff time.Time, limit int) (int64, error)
	RunObservationsLeft(ctx context.Context, rootID string, cutoff time.Time) (bool, error)
	DeferObservationRetentionRoot(ctx context.Context, rootID string) error
	ClearObservationRetentionRoot(ctx context.Context, rootID string) error
}

// Cursors reads and advances a prune's ledger_retention_cursors row.
// store.LedgerRetentionCursorExtStore satisfies it.
type Cursors interface {
	ReadLedgerRetentionCursor(ctx context.Context, name string) (at time.Time, id string, err error)
	AdvanceLedgerRetentionCursor(ctx context.Context, name string, at time.Time, id string) error
	SetLedgerRetentionCursor(ctx context.Context, name string, id string) error
}

// RunLogs judges which runs' event logs are due and deletes them.
// store.RunEventLogExtStore satisfies it.
type RunLogs interface {
	RunLogRetentionPage(ctx context.Context, cutoff time.Time, afterRunID string, limit int) ([]store.RunLogRetentionRun, error)
	PruneRunEventLog(ctx context.Context, runID string, throughSeq int64, limit int) (int64, error)
}

// StartKeys deletes expired run-start idempotency keys.
// store.RunStartKeyExtStore satisfies it.
type StartKeys interface {
	PruneRunStartKeys(ctx context.Context, cutoff time.Time, now time.Time, limit int) (int64, error)
}
