// yours: scaffolded once, never touched again — forge will not overwrite this file

// Package retention is the worker's hourly retention passes over the tables
// that only ever grew: ledger retention (chat_updates, step_executions and
// node_observations; prod reliant-pg, 2026-11-10: chat_updates 10 GB,
// step_executions 8.8 GB, zero deletes) and run retention (Reliant Engine's
// run_event_log and run_start_idempotency_keys). Each pass works in small
// batches, each its own statement on the pool, with a wait between them, so no
// lock or snapshot is held for longer than a batch and the WAL is written a
// little at a time. The ledger passes delete the most and go at a Pace, on one
// worker at a time (internal/app LedgerRetention); the run passes run on every
// replica with a fixed Pause. All of it is idempotent.
//
// What is kept, and why each reader still reads what it did, is the section
// comment of each store query: store.CompactChatUpdates, store.PruneRunSteps,
// store.PruneRunObservations, store.RunLogRetentionPage and
// store.PruneRunStartKeys.
//
// It is deliberately not observed by the generated decorator: the worker's
// loops (internal/app LedgerRetention and RunRetention) wrap each pass in a
// root span and log its outcome, and a pass a shutdown cancels is not an
// error to log.
//
// forge:no-observe
package retention

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
)

const (
	// chatCompactionBatch is the most chat updates one compaction batch
	// covers: three short statements (read, raise the watermark, delete).
	chatCompactionBatch = 1000
	// chatCompactionPage is how many due chats one lookup returns.
	chatCompactionPage = 100
	// stepPruneBatch is the most step rows one delete takes. Smaller than the
	// chat batch: a step's output is out of line, so each row's delete also
	// frees its TOAST chunks.
	stepPruneBatch = 500
	// stepRetentionPage is how many root runs one lookup returns.
	stepRetentionPage = 100
	// stepRetentionCursorName is the step prune's ledger_retention_cursors row.
	stepRetentionCursorName = "step_executions"
	// observationPruneBatch is the most node observations one delete takes.
	// A row is small (8 KiB at its cap), so the batch is the step batch's.
	observationPruneBatch = 500
	// observationRetentionCursorName is the observation prune's
	// ledger_retention_cursors row.
	observationRetentionCursorName = "node_observations"
	// deferredCursorSuffix names the cursor row of a prune's walk over the
	// runs it deferred, after the prune's own.
	deferredCursorSuffix = "/deferred"
)

// Pause is the fixed pause between two batches of a run retention pass.
type Pause time.Duration

func (p Pause) wait(ctx context.Context) error {
	if p <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(time.Duration(p))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RunBatches sizes a run retention pass's statements. The zero value is the
// production sizes (defaultRunBatches); a test shrinks them to make a backlog
// span several batches.
type RunBatches struct {
	// LogPage is how many runs one judgment statement reads.
	LogPage int
	// LogRows is the most run_event_log rows one delete takes.
	LogRows int
	// StartKeys is the most run_start_idempotency_keys one delete takes.
	StartKeys int
}

// defaultRunBatches is what a pass uses for each size left at 0. A log row is
// small (ids, statuses, a jsonb payload with no content), so a delete batch is
// the chat compaction batch's.
var defaultRunBatches = RunBatches{LogPage: 500, LogRows: 1000, StartKeys: 1000}

func (b RunBatches) orDefault() RunBatches {
	if b.LogPage <= 0 {
		b.LogPage = defaultRunBatches.LogPage
	}
	if b.LogRows <= 0 {
		b.LogRows = defaultRunBatches.LogRows
	}
	if b.StartKeys <= 0 {
		b.StartKeys = defaultRunBatches.StartKeys
	}
	return b
}

// ChatCompactionResult is what one CompactChatUpdates pass did.
type ChatCompactionResult struct {
	// Chats is how many chats it compacted.
	Chats int
	// Examined is how many aged updates it covered, Deleted how many of
	// those it deleted.
	Examined int64
	Deleted  int64
}

// StepRetentionResult is what one PruneStepExecutions or
// PruneNodeObservations pass did.
type StepRetentionResult struct {
	// Runs is how many root runs it visited (new and deferred), Deferred how
	// many of them still hold a workflow that is not prunable yet, and
	// Deleted how many rows it deleted.
	Runs     int
	Deferred int
	Deleted  int64
}

// RunLogRetentionResult is what one PruneRunEventLogs pass did.
type RunLogRetentionResult struct {
	// Runs is how many runs' logs it deleted (in whole, or up to an event
	// appended after it judged them), Deleted how many rows.
	Runs    int
	Deleted int64
}

// Deps is the generated stores a pass reads and deletes through.
type Deps struct {
	ChatUpdates  ChatUpdates
	Steps        Steps
	Observations Observations
	Cursors      Cursors
	RunLogs      RunLogs
	StartKeys    StartKeys
}

//forge:contract
type service struct {
	deps Deps
}

// New returns the retention passes over deps.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.ChatUpdates == nil || deps.Steps == nil || deps.Observations == nil || deps.Cursors == nil || deps.RunLogs == nil || deps.StartKeys == nil {
		return nil, fmt.Errorf("retention: all dependencies are required")
	}
	return &service{deps: deps}, nil
}

// CompactChatUpdates compacts every chat's updates written before cutoff
// (store.CompactChatUpdates) and returns what it did, also on error.
func (s *service) CompactChatUpdates(ctx context.Context, cutoff time.Time, pace Pace) (ChatCompactionResult, error) {
	var res ChatCompactionResult
	ctx = orm.Detached(ctx)
	after := ""
	for {
		var due []store.ChatCompactionDue
		if err := pace.batch(ctx, func(ctx context.Context) (int64, error) {
			var err error
			due, err = s.deps.ChatUpdates.ChatsDueForCompaction(ctx, cutoff, after, chatCompactionPage)
			return 0, err
		}); err != nil {
			return res, err
		}
		for _, chat := range due {
			through, done := chat.Done, false
			for !done {
				if err := pace.batch(ctx, func(ctx context.Context) (int64, error) {
					batch, err := s.deps.ChatUpdates.CompactChatUpdates(ctx, chat.ChatID, through, cutoff, chatCompactionBatch)
					res.Examined += int64(batch.Examined)
					res.Deleted += batch.Deleted
					if err != nil {
						return 0, fmt.Errorf("compact chat %s: %w", chat.ChatID, err)
					}
					through, done = batch.Through, batch.Done
					return int64(batch.Examined), nil
				}); err != nil {
					return res, err
				}
			}
			res.Chats++
			after = chat.ChatID
		}
		if len(due) < chatCompactionPage {
			return res, nil
		}
	}
}

// PruneStepExecutions deletes the internal steps of every root run that
// completed or was cancelled before cutoff (store.PruneRunSteps): first the
// runs an earlier pass deferred, then the new ones after the cursor. It
// returns what it did, also on error. A run is recorded — deferred or done —
// before the cursor passes it, so an error or a stop retries it.
func (s *service) PruneStepExecutions(ctx context.Context, cutoff time.Time, pace Pace) (StepRetentionResult, error) {
	steps := s.deps.Steps
	return s.pruneRuns(ctx, cutoff, pace, stepRetentionCursorName, runPrune{
		deferred: steps.DeferredStepRetentionRoots,
		prune: func(ctx context.Context, rootID string) (int64, error) {
			return steps.PruneRunSteps(ctx, rootID, cutoff, stepPruneBatch)
		},
		batch:     stepPruneBatch,
		left:      steps.RunStepsLeft,
		deferRoot: steps.DeferStepRetentionRoot,
		clearRoot: steps.ClearStepRetentionRoot,
	})
}

// PruneNodeObservations deletes what the observe: blocks of every root run
// that completed or was cancelled before cutoff recorded
// (store.PruneRunObservations): first the runs an earlier pass deferred, then
// the new ones after its own cursor. The same walk and judgment as
// PruneStepExecutions, on its own retention period (worker config
// node_observation_retention). It returns what it did, also on error.
func (s *service) PruneNodeObservations(ctx context.Context, cutoff time.Time, pace Pace) (StepRetentionResult, error) {
	obs := s.deps.Observations
	return s.pruneRuns(ctx, cutoff, pace, observationRetentionCursorName, runPrune{
		deferred: obs.DeferredObservationRetentionRoots,
		prune: func(ctx context.Context, rootID string) (int64, error) {
			return obs.PruneRunObservations(ctx, rootID, cutoff, observationPruneBatch)
		},
		batch:     observationPruneBatch,
		left:      obs.RunObservationsLeft,
		deferRoot: obs.DeferObservationRetentionRoot,
		clearRoot: obs.ClearObservationRetentionRoot,
	})
}

// runPrune is one table's statements of a root-run prune.
type runPrune struct {
	// deferred lists the runs an earlier pass left for later.
	deferred func(ctx context.Context, afterID string, limit int) ([]string, error)
	// prune deletes up to batch rows of a root run's tree.
	prune func(ctx context.Context, rootID string) (int64, error)
	batch int64
	// left is whether prune would still delete a row of the tree.
	left func(ctx context.Context, rootID string, cutoff time.Time) (bool, error)
	// deferRoot and clearRoot record the run deferred or done.
	deferRoot, clearRoot func(ctx context.Context, rootID string) error
}

// pruneRuns is a root-run prune's walk: the runs p.deferred reads, then the
// finished root runs after the cursor row named cursor, each pruned and
// recorded before its cursor passes it.
//
// Each half has its own cursor, and the deferred one ends after half of the
// pass's time (Pace.Until), so a backlog in one never keeps the other waiting:
// a run that stays deferred for good stays in the list, and passes that began
// it from the start could each spend all their time on the same runs.
func (s *service) pruneRuns(ctx context.Context, cutoff time.Time, pace Pace, cursor string, p runPrune) (StepRetentionResult, error) {
	var res StepRetentionResult
	ctx = orm.Detached(ctx)
	deferredErr := s.pruneDeferredRuns(ctx, cutoff, pace.firstHalf(), cursor+deferredCursorSuffix, p, &res)
	if deferredErr != nil && !errors.Is(deferredErr, ErrPassOver) {
		return res, deferredErr
	}
	if err := s.pruneNewRuns(ctx, cutoff, pace, cursor, p, &res); err != nil {
		return res, err
	}
	return res, deferredErr
}

// pruneNewRuns walks the finished root runs after the cursor.
func (s *service) pruneNewRuns(ctx context.Context, cutoff time.Time, pace Pace, cursor string, p runPrune, res *StepRetentionResult) error {
	at, id, err := s.deps.Cursors.ReadLedgerRetentionCursor(ctx, cursor)
	if err != nil {
		return err
	}
	for {
		var roots []store.StepRetentionRoot
		if err := pace.batch(ctx, func(ctx context.Context) (int64, error) {
			var err error
			roots, err = s.deps.Steps.StepRetentionRoots(ctx, cutoff, at, id, stepRetentionPage)
			return 0, err
		}); err != nil {
			return err
		}
		for _, root := range roots {
			if err := s.pruneRun(ctx, root.ID, cutoff, pace, p, res); err != nil {
				return err
			}
			if err := s.deps.Cursors.AdvanceLedgerRetentionCursor(ctx, cursor, root.CompletedAt, root.ID); err != nil {
				return err
			}
			at, id = root.CompletedAt, root.ID
		}
		if len(roots) < stepRetentionPage {
			return nil
		}
	}
}

// pruneDeferredRuns walks the runs earlier passes deferred once round: from
// where the last pass stopped to the end, then from the start to the first
// run it has seen.
func (s *service) pruneDeferredRuns(ctx context.Context, cutoff time.Time, pace Pace, cursor string, p runPrune, res *StepRetentionResult) error {
	_, after, err := s.deps.Cursors.ReadLedgerRetentionCursor(ctx, cursor)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for wrapped := after == ""; ; {
		var roots []string
		if err := pace.batch(ctx, func(ctx context.Context) (int64, error) {
			var err error
			roots, err = p.deferred(ctx, after, stepRetentionPage)
			return 0, err
		}); err != nil {
			return err
		}
		for _, root := range roots {
			if seen[root] {
				return nil
			}
			seen[root] = true
			if err := s.pruneRun(ctx, root, cutoff, pace, p, res); err != nil {
				return err
			}
			if err := s.deps.Cursors.SetLedgerRetentionCursor(ctx, cursor, root); err != nil {
				return err
			}
			after = root
		}
		switch {
		case len(roots) == stepRetentionPage:
		case wrapped:
			return nil
		default:
			after, wrapped = "", true
		}
	}
}

// pruneRun prunes one root run's tree until none of its prunable rows is
// left, then records it deferred (part of the tree is not prunable yet) or
// done. The batch that ends the run does both, so a run of a few rows is paid
// for like any other batch.
func (s *service) pruneRun(ctx context.Context, rootID string, cutoff time.Time, pace Pace, p runPrune, res *StepRetentionResult) error {
	for done := false; !done; {
		if err := pace.batch(ctx, func(ctx context.Context) (int64, error) {
			n, err := p.prune(ctx, rootID)
			res.Deleted += n
			if err != nil {
				return n, err
			}
			if n < p.batch {
				left, err := p.left(ctx, rootID, cutoff)
				if err != nil {
					return n, err
				}
				if !left {
					done = true
					return n, s.recordRun(ctx, rootID, cutoff, p, res)
				}
			}
			return n, nil
		}); err != nil {
			return fmt.Errorf("prune run %s: %w", rootID, err)
		}
	}
	return nil
}

// recordRun records a pruned root run deferred or done.
func (s *service) recordRun(ctx context.Context, rootID string, cutoff time.Time, p runPrune, res *StepRetentionResult) error {
	pending, err := s.deps.Steps.RunHasUnprunableWorkflows(ctx, rootID, cutoff)
	if err != nil {
		return err
	}
	res.Runs++
	if pending {
		res.Deferred++
		return p.deferRoot(ctx, rootID)
	}
	return p.clearRoot(ctx, rootID)
}

// PruneRunEventLogs deletes the event log of every root run that stopped for
// good (completed, failed or cancelled) before cutoff and has had no event
// since (store.RunLogRetentionPage), keeping each run's counter row. It walks
// every run with a counter in run_id order, one page a statement, and returns
// what it did, also on error. It records nothing: a run whose log is gone is
// no longer due, and one left part-way (an error, a stop) still is.
func (s *service) PruneRunEventLogs(ctx context.Context, cutoff time.Time, batches RunBatches, pause Pause) (RunLogRetentionResult, error) {
	var res RunLogRetentionResult
	ctx = orm.Detached(ctx)
	b := batches.orDefault()
	after := ""
	for {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		page, err := s.deps.RunLogs.RunLogRetentionPage(ctx, cutoff, after, b.LogPage)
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
				n, err := s.deps.RunLogs.PruneRunEventLog(ctx, run.RunID, run.ThroughSeq, b.LogRows)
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
func (s *service) PruneRunStartKeys(ctx context.Context, cutoff, now time.Time, batches RunBatches, pause Pause) (int64, error) {
	var deleted int64
	ctx = orm.Detached(ctx)
	b := batches.orDefault()
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		n, err := s.deps.StartKeys.PruneRunStartKeys(ctx, cutoff, now, b.StartKeys)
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
