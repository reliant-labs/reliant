// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.
package llmusage

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Retention is how long the per-call rows live. The daily rollup is kept;
// docs/help/privacy.mdx states this number.
const Retention = 90 * 24 * time.Hour

// pruneBatch bounds one retention DELETE, so a backlog is worked off in short
// transactions rather than one long one.
const pruneBatch = 5000

// Deps holds dependencies for the llmusage package.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Ledger holds the per-call rows and their daily rollups.
	Ledger Ledger
	// Tools holds the tool calls' rows (agent-analytics.md §3.5).
	Tools ToolLedger
	// Contributions holds what the runs behind pull requests cost.
	Contributions Contributions
	// Tx opens the transaction a call's row and rollup are written in.
	Tx TxRunner
}

//forge:contract
type service struct {
	deps Deps
}

// New creates a new llmusage service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Ledger == nil || deps.Tools == nil || deps.Contributions == nil || deps.Tx == nil {
		return nil, errors.New("llmusage: Deps.Ledger, Deps.Tools, Deps.Contributions and Deps.Tx are required")
	}
	return &service{deps: deps}, nil
}

// RecordToolCallUsage writes one tool call's record, (rec.ID, rec.Attempt):
// a repeated write of the same attempt changes nothing, and a user whose
// account was purged is refused (false, nil). Reports whether anything was
// written.
func (s *service) RecordToolCallUsage(ctx context.Context, rec store.ToolCallUsageRecord) (bool, error) {
	var written bool
	err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		var err error
		written, err = s.deps.Tools.RecordToolCallUsage(ctx, rec)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("record tool call usage: %w", err)
	}
	return written, nil
}

// PruneToolCallUsage deletes the tool calls' rows older than Retention at
// now, in batches, and returns how many.
func (s *service) PruneToolCallUsage(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-Retention)
	var total int64
	for {
		n, err := s.deps.Tools.PruneToolCallUsage(orm.Detached(ctx), cutoff, pruneBatch)
		total += n
		if err != nil {
			return total, fmt.Errorf("prune tool call usage: %w", err)
		}
		if n < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// RecordLLMCallUsage writes one provider request and its rollup. A request is
// (rec.ID, rec.Attempt): each Temporal attempt is its own call and is counted,
// and only a repeated write of the same attempt changes nothing. A user whose
// account was purged is refused (false, nil). Reports whether anything was
// written.
func (s *service) RecordLLMCallUsage(ctx context.Context, rec store.LLMCallUsageRecord) (bool, error) {
	var written bool
	err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		var err error
		written, err = s.deps.Ledger.RecordLLMCallUsage(ctx, rec)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("record llm call usage: %w", err)
	}
	return written, nil
}

// PruneLLMCallUsage deletes the per-call rows older than Retention at now, in
// batches, and returns how many. The rollup keeps their totals. A row whose
// cost a linked pull request still lacks stays up to store.LLMUsageFreezeGrace
// longer; one that goes without it is logged as an error.
func (s *service) PruneLLMCallUsage(ctx context.Context, now time.Time) (int64, error) {
	cutoff := now.Add(-Retention)
	var total int64
	for {
		pruned, err := s.deps.Ledger.PruneLLMCallUsage(orm.Detached(ctx), cutoff, pruneBatch)
		total += pruned.Deleted
		if err != nil {
			return total, fmt.Errorf("prune llm call usage: %w", err)
		}
		if pruned.Lost > 0 {
			logging.ErrorContext(ctx, "model calls were deleted before the cost of their pull request was frozen", "calls", pruned.Lost)
		}
		if pruned.Deleted < pruneBatch {
			return total, nil
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
	}
}

// foldBatch bounds one insights backlog fold: the rows it claims and the
// rollup rows it adds them to are locked until it commits.
const foldBatch = 1000

// FoldInsights adds the per-call rows the insights rollups do not count yet,
// model calls then tool calls, in batches, and returns how many it added.
// These are the rows written before the rollups existed (the backfill of the
// 90 days that exist) and any a previous release writes during a rollout;
// every row written since is folded with its write. It is idempotent: each
// row is marked in the transaction that adds it. Run it before pruning, which
// keeps a row until it is folded.
func (s *service) FoldInsights(ctx context.Context) (int64, error) {
	var total int64
	for _, src := range []struct {
		name string
		fold func(ctx context.Context, batch int) (int64, error)
	}{
		{"llm call usage", s.deps.Ledger.FoldLLMCallUsageIntoInsights},
		{"tool call usage", s.deps.Tools.FoldToolCallUsageIntoInsights},
	} {
		for {
			var n int64
			err := s.deps.Tx.RunTx(orm.Detached(ctx), orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
				var err error
				n, err = src.fold(ctx, foldBatch)
				return err
			})
			if err != nil {
				return total, fmt.Errorf("fold %s into insights: %w", src.name, err)
			}
			total += n
			if n < foldBatch {
				break
			}
			if err := ctx.Err(); err != nil {
				return total, err
			}
		}
	}
	return total, nil
}

const (
	// contributionSettle is how long a link or a model call is left alone
	// before it is read: by then the step that wrote the link is recorded and
	// no call made earlier is still being written (its write has seconds).
	contributionSettle = time.Hour
	// contributionPage is how many ids are listed at a time.
	contributionPage = 500
)

// FreezeContributions records which run each pull request link stands for and
// adds the model calls those runs made up to an hour before now to their
// frozen cost, and returns how many contributions it brought up to date. The
// first run is the backfill of the links that exist; a repeated one adds
// nothing twice. Run it before pruning, which keeps a linked run's calls until
// they are added. One that fails is reported and does not stop the others.
func (s *service) FreezeContributions(ctx context.Context, now time.Time) (int, error) {
	settled := now.Add(-contributionSettle)
	c := s.deps.Contributions
	_, recordErr := eachPage(ctx, func(ctx context.Context, after string) ([]string, error) {
		return c.ListPRLinksToRecord(ctx, settled, after, contributionPage)
	}, c.RecordChangeContribution)
	frozen, freezeErr := eachPage(ctx, func(ctx context.Context, after string) ([]string, error) {
		return c.ListContributionsToFreeze(ctx, settled, after, contributionPage)
	}, func(ctx context.Context, id string) error {
		return c.FreezeContributionCost(ctx, id, settled)
	})
	return frozen, errors.Join(recordErr, freezeErr)
}

// eachPage calls do for every id list returns, a page after the last id at a
// time, and returns how many succeeded with the errors of the rest.
func eachPage(ctx context.Context, list func(ctx context.Context, after string) ([]string, error), do func(ctx context.Context, id string) error) (int, error) {
	var (
		done  int
		after string
		errs  []error
	)
	for {
		ids, err := list(orm.Detached(ctx), after)
		if err != nil {
			return done, errors.Join(append(errs, err)...)
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return done, errors.Join(append(errs, err)...)
			}
			if err := do(orm.Detached(ctx), id); err != nil {
				errs = append(errs, err)
				continue
			}
			done++
		}
		if len(ids) < contributionPage {
			return done, errors.Join(errs...)
		}
		after = ids[len(ids)-1]
	}
}

// PruneLLMUsagePurgeFences deletes the account-deletion fences old enough that
// no call in flight at deletion can still be running.
func (s *service) PruneLLMUsagePurgeFences(ctx context.Context, now time.Time) (int64, error) {
	n, err := s.deps.Ledger.PruneLLMUsagePurgeFences(orm.Detached(ctx), now)
	if err != nil {
		return 0, fmt.Errorf("prune llm usage purge fences: %w", err)
	}
	return n, nil
}
