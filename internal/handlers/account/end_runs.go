// Copyright (c) 2026 Reliant Labs
package account

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// endRunsBudget bounds ending an account's runs before anything is deleted.
	// The platform calls and the purge share the rpc's 14s with it
	// (interceptors.ProcedureTimeouts).
	endRunsBudget = 5 * time.Second
	// endLateRunsBudget bounds ending the runs that started since, once the
	// platform account is gone: the purge still has to fit.
	endLateRunsBudget = 2 * time.Second
	// endRunsConcurrency bounds how many runs are ended at once.
	endRunsConcurrency = 8
	// endRunsPasses is how often the open runs are listed: again after the
	// first were ended, for one that started meanwhile.
	endRunsPasses = 2
)

// endRuns ends every run in the chats the purge is about to remove, so that
// none is left working without its rows. It terminates them, so their finally:
// steps do not run: waiting for those takes longer than this rpc has.
//
// Every run is tried, for at most budget in all. A run not known to have ended
// is an error, and calling again tries those that are left.
//
// Live and recent rows require direct checks. Old terminal rows use batched
// Temporal discovery on every pass, so closed history does not consume a
// terminate and describe RPC per row. Discovered open executions still require
// direct closure confirmation, even when their database rows are terminal.
func (s *Service) endRuns(ctx context.Context, userID string, budget time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for range endRunsPasses {
		open, err := s.deps.OpenRuns.ListOpenAccountRuns(ctx, userID)
		if err != nil {
			return err
		}
		if len(open) == 0 {
			return nil
		}
		var direct, historical []string
		for _, run := range open {
			if run.Historical {
				historical = append(historical, run.WorkflowID)
			} else {
				direct = append(direct, run.WorkflowID)
			}
		}
		if len(historical) > 0 {
			found, err := s.deps.Runs.OpenHistoricalForDelete(ctx, historical)
			if err != nil {
				return err
			}
			direct = append(direct, found...)
		}
		var failed atomic.Int64
		var group errgroup.Group
		group.SetLimit(endRunsConcurrency)
		for _, id := range direct {
			group.Go(func() error {
				err := s.deps.Runs.TerminateForDelete(ctx, id)
				if err != nil {
					failed.Add(1)
				}
				return err
			})
		}
		err = group.Wait()
		logging.InfoContext(ctx, "[AccountService] ended an account's open runs before deleting it",
			"user_id", userID, "open", len(open), "failed", failed.Load())
		if err != nil {
			return fmt.Errorf("%d of %d open runs did not end: %w", failed.Load(), len(open), err)
		}
	}
	return nil
}
