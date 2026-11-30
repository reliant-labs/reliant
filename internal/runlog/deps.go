// forge:deps — consumer-declared interfaces for this package's Deps.
package runlog

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Events reads a run's event log by seq. store.RunEventLogExtStore satisfies
// it.
type Events interface {
	// ListRunLogEvents returns runID's events with seq > afterSeq, in seq
	// order, at most limit of them.
	ListRunLogEvents(ctx context.Context, runID string, afterSeq int64, limit int) ([]core.RunLogEvent, error)
}

// Runs reads one workflow row by id; a missing one is a NotFound error.
// store.WorkflowExtStore satisfies it.
type Runs interface {
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
}

// Chats reads a chat's own row, for the access check; a missing one is
// core.ErrChatNotFound. store.ChatExtStore satisfies it.
type Chats interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}
