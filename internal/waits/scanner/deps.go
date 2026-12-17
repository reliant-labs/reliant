// forge:deps — consumer-declared interfaces for this package's Deps.
package scanner

import (
	"context"
	"encoding/json"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Store is the waits the scan claims, checks, resolves and delivers.
// store.WaitExtStore satisfies it.
type Store interface {
	// WithDueWaits calls fn with the due open waits (at most limit),
	// claimed FOR UPDATE SKIP LOCKED in one transaction ctx carries, with
	// the database's now(); it does not call fn when none is due.
	WithDueWaits(ctx context.Context, limit int, fn func(ctx context.Context, now time.Time, due []*core.Wait) error) error
	RecordWaitCheck(ctx context.Context, id string, c core.WaitCheck) (bool, error)
	ResolveWait(ctx context.Context, id string, outcome core.WaitOutcome, detail json.RawMessage) (*core.Wait, error)
	ListUndeliveredWaits(ctx context.Context, limit int) ([]*core.Wait, error)
	DeferWaitDelivery(ctx context.Context, id string, retryAt time.Time, errText string) (bool, error)
	DeferOwnerWaits(ctx context.Context, userID string, until time.Time) (int64, error)
	CountOpenWaitsByKind(ctx context.Context) (map[string]int, error)
}

// Deliverer brings a resolved wait's result into the chat that waited and
// records it delivered; idempotent per wait. It reports whether it
// delivered one (false: nothing was owed, or the chat was archived and its
// waits cancelled). internal/app adapts the worker's chat service
// (chat.Service.DeliverWaitResult) to it.
type Deliverer interface {
	DeliverWaitResult(ctx context.Context, waitID string) (bool, error)
}
