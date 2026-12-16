// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package lander

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mergequeue/display"
)

// PipelineQueueExtStore is the part of store.PipelineQueueExtStore that this package uses through Deps.Queue:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
// The embedded interfaces are what the package passes the value on as.
type PipelineQueueExtStore interface {
	display.Store
	CreateQueueBatch(ctx context.Context, b core.QueueBatchNew) (*core.QueueBatch, error)
	EjectQueueEntry(ctx context.Context, id string, reason core.QueueEjectReason) (*core.QueueEntry, error)
	InsertMainHealth(ctx context.Context, h core.MainHealthRecord) (*core.MainHealthRecord, error)
	MarkQueueBatchLanded(ctx context.Context, id string, landedSHA string) (*core.QueueBatch, error)
	MarkQueueEntryLanded(ctx context.Context, id string, landedSHA string) (*core.QueueEntry, error)
	RequeueQueueEntries(ctx context.Context, batchID string) (int64, error)
	SetQueueBatchState(ctx context.Context, id string, from core.QueueBatchState, to core.QueueBatchState, u core.QueueBatchUpdate) (*core.QueueBatch, error)
}

// PipelineSchedulerExtStore is the part of store.PipelineSchedulerExtStore that this package uses through Deps.Records:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type PipelineSchedulerExtStore interface {
	GetQueuePRRecord(ctx context.Context, id string) (*core.PRRecord, error)
}
