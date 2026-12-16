// yours: scaffolded once, never touched again — forge will not overwrite this file
package retention_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/tdd"

	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/store"
)

// What each pass deletes, against a real database, is internal/store's
// ledger_retention_test.go and run_retention_test.go, which run these passes.
// These rows pin the batching every pass shares: it stops at the first short
// batch, and reports what it did when a batch fails.
func TestContract(t *testing.T) {
	t.Parallel()

	var svc retention.Service
	cutoff := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	failed := errors.New("delete failed")

	// startKeys returns full batches of 2 until left rows are gone, then
	// the remainder; fail makes the second batch fail after deleting one.
	left, fail := 5, false
	keys := &retention.MockStartKeys{PruneRunStartKeysFunc: func(_ context.Context, _, _ time.Time, limit int) (int64, error) {
		if fail && left < 5 {
			return 1, failed
		}
		n := min(left, limit)
		left -= n
		return int64(n), nil
	}}
	logs := &retention.MockRunLogs{
		RunLogRetentionPageFunc: func(context.Context, time.Time, string, int) ([]store.RunLogRetentionRun, error) {
			return []store.RunLogRetentionRun{{RunID: "run-due", Due: true, ThroughSeq: 3}, {RunID: "run-live"}}, nil
		},
		PruneRunEventLogFunc: func(context.Context, string, int64, int) (int64, error) { return 3, nil },
	}

	cases := []tdd.ContractCase{
		{
			Name: "PruneRunStartKeys deletes batch after batch until one is short",
			Call: func() (any, error) {
				left, fail = 5, false
				return svc.PruneRunStartKeys(context.Background(), cutoff, cutoff, retention.RunBatches{StartKeys: 2}, 0)
			},
			Want: int64(5),
		},
		{
			Name: "PruneRunStartKeys counts what a failing batch deleted",
			Call: func() (any, error) {
				left, fail = 5, true
				n, err := svc.PruneRunStartKeys(context.Background(), cutoff, cutoff, retention.RunBatches{StartKeys: 2}, 0)
				if n != 3 {
					t.Errorf("deleted = %d, want 3 (one full batch, then one row of the failed one)", n)
				}
				return nil, err
			},
			WantErr: failed,
		},
		{
			Name: "PruneRunEventLogs deletes only the runs the page judged due",
			Call: func() (any, error) {
				return svc.PruneRunEventLogs(context.Background(), cutoff, retention.RunBatches{}, 0)
			},
			Want: retention.RunLogRetentionResult{Runs: 1, Deleted: 3},
		},
	}

	var err error
	svc, err = retention.New(retention.Deps{
		ChatUpdates:  &retention.MockChatUpdates{},
		Steps:        &retention.MockSteps{},
		Observations: &retention.MockObservations{},
		Cursors:      &retention.MockCursors{},
		RunLogs:      logs,
		StartKeys:    keys,
	})
	if err != nil {
		t.Fatalf("retention.New: %v", err)
	}

	tdd.TableContract(t, svc, cases)
}

// New refuses a missing store rather than nil-dereferencing in the first
// hourly pass.
func TestNewRequiresEveryStore(t *testing.T) {
	t.Parallel()
	// Every field named, and nil on purpose: the required-deps guard reads
	// a literal that leaves one out as a forgotten store.
	if _, err := retention.New(retention.Deps{
		ChatUpdates: nil, Steps: nil, Observations: nil,
		Cursors: nil, RunLogs: nil, StartKeys: nil,
	}); err == nil {
		t.Fatal("New(Deps{}) succeeded; want an error naming the missing stores")
	}
}
