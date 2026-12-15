package db

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

// Run retention: the worker's hourly pass over Reliant Engine's run tables,
// the run event log (run_event_log) and the run-start idempotency keys
// (run_start_idempotency_keys). The same shape as ledger retention
// (ledger_retention.go): small batches, each its own statement on the pool,
// paced by a pause, so no lock or snapshot is held for longer than a batch.
// Every replica runs it; the work is idempotent and a batch another replica
// holds is skipped.
//
// What is deleted, and why each reader is unaffected, is the section comment
// of store.RunLogRetentionPage (the log) and store.PruneRunStartKeys (the
// keys).

// RunRetentionBatches sizes a pass's statements. The zero value is the
// production sizes (DefaultRunRetentionBatches); a test shrinks them to make
// a backlog span several batches.
type RunRetentionBatches struct {
	// LogPage is how many runs one judgment statement reads.
	LogPage int
	// LogRows is the most run_event_log rows one delete takes.
	LogRows int
	// StartKeys is the most run_start_idempotency_keys one delete takes.
	StartKeys int
}

// DefaultRunRetentionBatches is what a pass uses for each size left at 0. A
// log row is small (ids, statuses, a jsonb payload with no content), so a
// delete batch is the chat compaction batch's.
var DefaultRunRetentionBatches = RunRetentionBatches{LogPage: 500, LogRows: 1000, StartKeys: 1000}

func (b RunRetentionBatches) orDefault() RunRetentionBatches {
	if b.LogPage <= 0 {
		b.LogPage = DefaultRunRetentionBatches.LogPage
	}
	if b.LogRows <= 0 {
		b.LogRows = DefaultRunRetentionBatches.LogRows
	}
	if b.StartKeys <= 0 {
		b.StartKeys = DefaultRunRetentionBatches.StartKeys
	}
	return b
}

// RunLogRetentionResult is what one PruneRunEventLogs pass did.
type RunLogRetentionResult struct {
	// Runs is how many runs' logs it deleted (in whole, or up to an event
	// appended after it judged them), Deleted how many rows.
	Runs    int
	Deleted int64
}

// PruneRunEventLogs deletes the event log of every root run that stopped for
// good (completed, failed or cancelled) before cutoff and has had no event
// since (store.RunLogRetentionPage), keeping each run's counter row. It walks
// every run with a counter in run_id order, one page a statement, and returns
// what it did, also on error. It records nothing: a run whose log is gone is
// no longer due, and one left part-way (an error, a stop) still is.
func (r *Repo) PruneRunEventLogs(ctx context.Context, cutoff time.Time, batches RunRetentionBatches, pause LedgerRetentionPause) (RunLogRetentionResult, error) {
	var res RunLogRetentionResult
	ctx = orm.Detached(ctx)
	b := batches.orDefault()
	after := ""
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		page, err := store.RunLogRetentionPage(ctx, r.ORM(), cutoff, after, b.LogPage)
		if err != nil {
			return res, err
		}
		for _, run := range page {
			after = run.RunID
			if !run.Due {
				continue
			}
			for {
				if err := ctx.Err(); err != nil {
					return res, err
				}
				n, err := store.PruneRunEventLog(ctx, r.ORM(), run.RunID, run.ThroughSeq, b.LogRows)
				res.Deleted += n
				if err != nil {
					return res, err
				}
				if n < int64(b.LogRows) {
					break
				}
				if err := pause.wait(ctx); err != nil {
					return res, err
				}
			}
			res.Runs++
			if err := pause.wait(ctx); err != nil {
				return res, err
			}
		}
		if len(page) < b.LogPage {
			return res, nil
		}
	}
}

// PruneRunStartKeys deletes every run-start idempotency key whose window
// ended at or before cutoff and that no start leases at now
// (store.PruneRunStartKeys), a batch at a time, and returns how many it
// deleted, also on error. A key past its window is already dead to a claim,
// which rebinds it, so deleting it changes no answer.
func (r *Repo) PruneRunStartKeys(ctx context.Context, cutoff, now time.Time, batches RunRetentionBatches, pause LedgerRetentionPause) (int64, error) {
	var deleted int64
	ctx = orm.Detached(ctx)
	b := batches.orDefault()
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		n, err := store.PruneRunStartKeys(ctx, r.ORM(), cutoff, now, b.StartKeys)
		deleted += n
		if err != nil {
			return deleted, err
		}
		if n < int64(b.StartKeys) {
			return deleted, nil
		}
		if err := pause.wait(ctx); err != nil {
			return deleted, err
		}
	}
}
