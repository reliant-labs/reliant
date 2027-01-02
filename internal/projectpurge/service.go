// Copyright (c) 2025 Reliant Labs
package projectpurge

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

type service struct {
	db   orm.Context
	runs Runs
	now  func() time.Time
}

func (s *service) ScheduleProjectDeletion(ctx context.Context, id, by string, deleteAfter time.Time, decided core.ProjectDecision) (core.ProjectDeletion, error) {
	if id == "" {
		return core.ProjectDeletion{}, fmt.Errorf("project ID cannot be empty")
	}
	var out core.ProjectDeletion
	err := s.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		out, err = store.ScheduleProjectDeletion(ctx, s.db, id, by, deleteAfter, decided)
		return err
	})
	return out, err
}

func (s *service) RestoreProject(ctx context.Context, id string, decided core.ProjectDecision) ([]string, error) {
	if id == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	var resumed []string
	err := s.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		resumed, err = store.RestoreProjectDeletion(ctx, s.db, id, decided)
		return err
	})
	return resumed, err
}

func (s *service) ClaimProjectPurgeNow(ctx context.Context, id string, decided core.ProjectDecision) (core.ProjectPurgeClaim, error) {
	if id == "" {
		return core.ProjectPurgeClaim{}, fmt.Errorf("project ID cannot be empty")
	}
	var claim core.ProjectPurgeClaim
	var claimed bool
	err := s.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		claim, claimed, err = store.ClaimProjectPurgeNow(ctx, s.db, id, decided, s.now())
		return err
	})
	if err != nil {
		return core.ProjectPurgeClaim{}, err
	}
	if !claimed {
		return core.ProjectPurgeClaim{}, core.ErrProjectNotFound
	}
	return claim, nil
}

func (s *service) PurgeClaimedProject(ctx context.Context, claim core.ProjectPurgeClaim) ([]string, error) {
	hold := store.HoldProjectPurge(claim, Lease/renewals, s.now)
	triggers, err := s.purge(ctx, claim.ProjectID, hold, s.now)
	if err == nil || errors.Is(err, core.ErrProjectPurgeClaimLost) {
		return triggers, err
	}
	return nil, errors.Join(err, s.release(ctx, hold, Lease))
}

// release gives up the claim of a purge that stopped, whether or not ctx is
// what stopped it.
func (s *service) release(ctx context.Context, hold *store.ProjectPurgeHold, lease time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
	defer cancel()
	return hold.Release(ctx, s.db, lease)
}

// releaseTimeout bounds giving up the claim of a purge that stopped.
const releaseTimeout = 15 * time.Second

func (s *service) ListDeletedProjects(ctx context.Context, userID string, org *core.OrgScope, includePurging bool) ([]*core.Project, error) {
	if userID == "" {
		return nil, errors.New("user ID cannot be empty")
	}
	return store.ListDeletedProjects(ctx, s.db, userID, org, includePurging)
}

// purgeDue purges the project if its scheduled deletion is due and no other
// purge holds it within lease: it reports whether it purged it.
func (s *service) purgeDue(ctx context.Context, id string, now func() time.Time, lease time.Duration) (bool, error) {
	claim, claimed, err := store.ClaimProjectPurge(ctx, s.db, id, now(), lease)
	if err != nil || !claimed {
		return false, err
	}
	hold := store.HoldProjectPurge(claim, lease/renewals, now)
	_, err = s.purge(ctx, id, hold, now)
	if errors.Is(err, errRunsOpen) {
		// Nothing was deleted, so the next pass may try again at once.
		return false, errors.Join(err, s.release(ctx, hold, lease))
	}
	return err == nil, err
}

func (s *service) purge(ctx context.Context, id string, hold *store.ProjectPurgeHold, now func() time.Time) ([]string, error) {
	triggers, err := store.ListProjectTriggerIDs(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	if err := s.endRuns(ctx, id, now); err != nil {
		return nil, err
	}
	// The last chance: the project's delete takes the links of the apps that
	// stay with it. Normally they moved long ago.
	if err := store.RehomeKeptApps(ctx, s.db, id); err != nil {
		logging.WarnContext(ctx, "project purge: could not move the apps the project keeps; control-plane links them again",
			"error", err, "project_id", id)
	}
	if err := store.DeleteClaimedProject(ctx, s.db, hold); err != nil {
		return nil, err
	}
	return triggers, nil
}

const (
	// endConcurrency bounds how many of a project's runs are ended at once.
	endConcurrency = 8
	// endBudget bounds ending a project's runs in one pass, so that a project
	// whose runs are slow to end does not hold up the projects after it. It is
	// well inside a lease: the claim is not renewed meanwhile.
	endBudget = 5 * time.Minute
)

// errRunsOpen is a purge that stopped before it deleted anything, because runs
// of the project had not ended.
var errRunsOpen = errors.New("the project still has open runs")

// endRuns ends the runs still open in the project, so that none is left
// working without its rows. Every run is tried. If one is not known to have
// ended, the project keeps its rows, and a later pass finds fewer runs open.
// Once the project is EndGrace past its date, a run still executing its
// completion code is terminated.
func (s *service) endRuns(ctx context.Context, projectID string, now func() time.Time) error {
	open, err := store.ListOpenProjectRuns(ctx, s.db, projectID)
	if err != nil || len(open) == 0 {
		return err
	}
	if s.runs == nil {
		return errors.New("projectpurge: Deps.Runs is required to purge a project with open runs")
	}
	project, err := store.GetProject(ctx, s.db, projectID)
	if err != nil {
		return err
	}
	var overdue time.Duration
	if project.DeleteAfter != nil {
		overdue = now().Sub(*project.DeleteAfter)
	}
	endCtx, cancel := context.WithTimeout(ctx, endBudget)
	defer cancel()
	var ended, failed atomic.Int64
	var group errgroup.Group
	group.SetLimit(endConcurrency)
	for _, run := range open {
		group.Go(func() error {
			err := endCtx.Err()
			if err == nil {
				var wasOpen bool
				wasOpen, err = s.runs.EndForDelete(endCtx, run.ChatID, run.WorkflowID)
				if errors.Is(err, core.ErrRunStillEnding) && overdue > EndGrace {
					logging.WarnContext(ctx, "project purge: terminating a run that has not ended a day after its project was due for deletion",
						"project_id", projectID, "workflow_id", run.WorkflowID, "overdue", overdue.Round(time.Minute).String())
					err = s.runs.TerminateForDelete(endCtx, run.WorkflowID)
					wasOpen = err == nil
				}
				if wasOpen {
					ended.Add(1)
				}
			}
			if err != nil {
				failed.Add(1)
			}
			return err
		})
	}
	err = group.Wait()
	logging.InfoContext(ctx, "project purge: ended a project's open runs before deleting it",
		"project_id", projectID, "open", len(open), "ended", ended.Load(), "failed", failed.Load())
	if err != nil {
		return fmt.Errorf("%w: %d of %d did not end: %w", errRunsOpen, failed.Load(), len(open), err)
	}
	return nil
}

// overdueLeases is how many leases past its date a project may still be there
// before a failed purge is an error: a failure is retried once a lease, so it
// has then failed about this many times in a row.
const overdueLeases = 3

// logFailure logs a purge that failed. One failure is a warning, since a later
// pass resumes it. A project well past its date is one whose deletion was
// promised and is not happening: that logs at ERROR, which telemetry groups
// into an issue the alerts report. (In prod, 2026-12-21, a purge failed every
// hour for a day as warnings nobody saw.)
func (s *service) logFailure(ctx context.Context, id string, now time.Time, lease time.Duration, err error) {
	ctx = context.WithoutCancel(ctx)
	project, readErr := store.GetProject(ctx, s.db, id)
	if readErr == nil && project.DeleteAfter != nil {
		if late := now.Sub(*project.DeleteAfter); late >= overdueLeases*lease {
			logging.ErrorContext(ctx, "project purge: a project is overdue for deletion and its purge keeps failing",
				"project_id", id, "delete_after", project.DeleteAfter.UTC(), "overdue", late.Round(time.Minute).String(), "error", err)
			return
		}
	}
	logging.WarnContext(ctx, "project purge: could not purge a project scheduled for deletion; a later pass resumes it",
		"project_id", id, "error", err)
}

func (s *service) PurgeDueProjects(ctx context.Context, now time.Time, lease time.Duration, limit int) (Result, error) {
	var res Result
	// The pass's clock goes on from now: a purge can take hours, and the claim
	// of the project after it must not be stamped as old as the pass.
	begun := s.now()
	clock := func() time.Time { return now.Add(s.now().Sub(begun)) }
	ids, err := store.ListDueProjectPurges(ctx, s.db, now, lease, limit)
	if err != nil {
		return res, err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		purged, err := s.purgeDue(ctx, id, clock, lease)
		switch {
		case errors.Is(err, core.ErrProjectPurgeClaimLost):
			logging.WarnContext(ctx, "project purge: stopped a purge that lost its claim; whoever holds the project now decides it",
				"project_id", id, "error", err)
		case err != nil:
			res.Failed++
			s.logFailure(ctx, id, clock(), lease, err)
		case purged:
			res.Purged++
			logging.InfoContext(ctx, "project purge: purged a project whose restore window ended", "project_id", id)
		}
	}
	n, err := store.SweepOrphanedProjectRows(ctx, s.db, limit)
	res.OrphansSwept = n
	if err != nil {
		logging.WarnContext(ctx, "project purge: could not sweep rows of deleted projects", "error", err)
	}
	return res, nil
}
