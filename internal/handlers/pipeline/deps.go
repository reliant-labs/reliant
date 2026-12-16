// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package pipeline

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// PipelineQueueExtStore is the part of store.PipelineQueueExtStore that this package uses through Deps.Queue:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type PipelineQueueExtStore interface {
	LatestMainHealth(ctx context.Context, repoID string) (*core.MainHealthRecord, error)
	LatestQueueBatches(ctx context.Context, repoID string, limit int) ([]*core.QueueBatch, error)
}
