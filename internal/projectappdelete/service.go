// Copyright (c) 2026 Reliant Labs
package projectappdelete

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	// inlineBudget bounds the attempts a request makes before it answers:
	// what is not answered by then is pending, for the worker.
	inlineBudget = 10 * time.Second
	// attemptLease is how long a claimed row waits before it is due again,
	// should its attempt never write an answer (a crashed replica).
	attemptLease = 2 * time.Minute
	// inlineParallel bounds the calls one request makes at once.
	inlineParallel = 4
	// maxBackoff caps the wait between retries of an unanswered row.
	maxBackoff = 6 * time.Hour
	// settledRetention is how long an answered row is kept (what a later
	// restore or purge of the project reads), and pruneBatch how many a pass
	// prunes.
	settledRetention = 30 * 24 * time.Hour
	pruneBatch       = 500
)

type service struct {
	db  orm.Context
	cp  ControlPlane
	now func() time.Time
}

func (s *service) Delete(ctx context.Context, r Request) ([]AppResult, error) {
	if s.cp == nil || r.OrgID == "" || r.ProjectID == "" {
		return nil, nil
	}
	apps, held, err := s.notHeldElsewhere(ctx, r)
	if err != nil {
		return nil, err
	}
	r.Apps = apps
	if err := store.WantAppsDeleted(ctx, s.db, s.request(r)); err != nil {
		return nil, err
	}
	return s.attemptAndReport(ctx, r.ProjectID, held, "")
}

func (s *service) Restore(ctx context.Context, projectID, actorUserID string) ([]AppResult, error) {
	if s.cp == nil || projectID == "" {
		return nil, nil
	}
	if err := store.WantAppsRestored(ctx, s.db, projectID, actorUserID); err != nil {
		return nil, err
	}
	// Only what the restore cancels: an app the delete never deleted is
	// not the restore's to report.
	return s.attemptAndReport(ctx, projectID, nil, store.AppDeletionWantRestored)
}

func (s *service) PurgeNow(ctx context.Context, r Request) ([]AppResult, error) {
	if s.cp == nil || r.OrgID == "" || r.ProjectID == "" {
		return nil, nil
	}
	apps, held, err := s.notHeldElsewhere(ctx, r)
	if err != nil {
		return nil, err
	}
	r.Apps = apps
	if err := store.WantAppsPurgedNow(ctx, s.db, s.request(r)); err != nil {
		return nil, err
	}
	return s.attemptAndReport(ctx, r.ProjectID, held, "")
}

func (s *service) Converge(ctx context.Context, now time.Time, limit int) (Pass, error) {
	var pass Pass
	if s.cp != nil {
		rows, err := store.ClaimAppDeletions(ctx, s.db, "", now, attemptLease, limit)
		if err != nil {
			return pass, err
		}
		pass.Attempted = len(rows)
		for _, row := range rows {
			if ctx.Err() != nil {
				break
			}
			if s.attempt(ctx, row) == store.AppDeletionStatePending {
				pass.StillPending++
			}
		}
	}
	if err := s.convergeKeptApps(ctx, limit); err != nil {
		return pass, err
	}
	pruned, err := store.PruneSettledAppDeletions(ctx, s.db, now.Add(-settledRetention), pruneBatch)
	pass.Pruned = pruned
	return pass, err
}

// convergeKeptApps makes the moves a delete or a restore did not get to: an
// app a deleted project keeps gets its home, and a restored project gets back
// the apps moved out of it. One that fails is logged and tried next pass.
func (s *service) convergeKeptApps(ctx context.Context, limit int) error {
	deleted, err := store.ProjectsWithKeptAppsToMove(ctx, s.db, limit)
	if err != nil {
		return err
	}
	for _, id := range deleted {
		if err := store.RehomeKeptApps(ctx, s.db, id); err != nil {
			logging.WarnContext(ctx, "project app deletion: could not move a deleted project's kept apps; the next pass retries",
				"error", err, "project_id", id)
		}
	}
	restored, err := store.ProjectsWithKeptAppsToReturn(ctx, s.db, limit)
	if err != nil {
		return err
	}
	for _, id := range restored {
		if _, err := store.ReturnKeptApps(ctx, s.db, id); err != nil {
			logging.WarnContext(ctx, "project app deletion: could not bring a restored project's apps back; the next pass retries",
				"error", err, "project_id", id)
		}
	}
	return nil
}

// notHeldElsewhere is r.Apps (each once) split into the ones to delete and
// the ones another live project of the org holds.
func (s *service) notHeldElsewhere(ctx context.Context, r Request) ([]string, []string, error) {
	seen := map[string]bool{}
	var names []string
	for _, a := range r.Apps {
		if a != "" && !seen[a] {
			seen[a] = true
			names = append(names, a)
		}
	}
	sort.Strings(names)
	held, err := store.AppsHeldByOtherLiveProjects(ctx, s.db, r.OrgID, r.ProjectID, names)
	if err != nil {
		return nil, nil, err
	}
	isHeld := map[string]bool{}
	for _, h := range held {
		isHeld[h] = true
	}
	var apps []string
	for _, n := range names {
		if !isHeld[n] {
			apps = append(apps, n)
		}
	}
	return apps, held, nil
}

func (s *service) request(r Request) store.AppDeletionRequest {
	return store.AppDeletionRequest{
		ProjectID: r.ProjectID, OrgID: r.OrgID, ProjectName: r.ProjectName,
		RequestKey: r.RequestKey, ActorUserID: r.ActorUserID, Apps: r.Apps,
	}
}

// attemptAndReport tries the project's due rows once, within inlineBudget,
// and answers every row of the project (only those wanted onlyWant, when it is
// set), with held reported as kept. Each app is reported once: a held app that
// has this delete's row (a repeated delete, once the app moved to its home) is
// reported from the row.
func (s *service) attemptAndReport(ctx context.Context, projectID string, held []string, onlyWant string) ([]AppResult, error) {
	rows, err := store.ClaimAppDeletions(ctx, s.db, projectID, s.now(), attemptLease, 200)
	if err != nil {
		// Recorded, so the worker tries them; the request reports them pending.
		logging.WarnContext(ctx, "project app deletion: could not claim the project's apps; the worker will", "error", err, "project_id", projectID)
	}
	attemptCtx, cancel := context.WithTimeout(ctx, inlineBudget)
	defer cancel()
	var wg sync.WaitGroup
	sem := make(chan struct{}, inlineParallel)
	for _, row := range rows {
		wg.Add(1)
		sem <- struct{}{}
		go func(row store.AppDeletionRow) {
			defer wg.Done()
			defer func() { <-sem }()
			s.attempt(attemptCtx, row)
		}(row)
	}
	wg.Wait()

	all, err := store.ListAppDeletions(context.WithoutCancel(ctx), s.db, projectID)
	if err != nil {
		return nil, err
	}
	isHeld := map[string]bool{}
	for _, h := range held {
		isHeld[h] = true
	}
	var out []AppResult
	reported := map[string]bool{}
	for _, row := range all {
		if onlyWant != "" && row.Want != onlyWant {
			continue
		}
		// An earlier restore's row says nothing about a hold there is now.
		if isHeld[row.App] && row.Want == store.AppDeletionWantRestored {
			continue
		}
		r := resultOf(row)
		if r.Status == StatusNotHosted {
			continue
		}
		reported[row.App] = true
		out = append(out, r)
	}
	for _, h := range held {
		if !reported[h] {
			out = append(out, AppResult{App: h, Status: StatusHeldElsewhere, Message: "another project of the organization still holds this app"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].App < out[j].App })
	return out, nil
}

// resultOf is a row as its app's result.
func resultOf(row store.AppDeletionRow) AppResult {
	r := AppResult{App: row.App, Status: Status(row.Outcome), Message: row.Message, PurgeAfter: row.PurgeAfter}
	if row.State == store.AppDeletionStatePending || r.Status == "" {
		r.Status = StatusPending
		if r.Message == "" {
			r.Message = "the control plane has not answered yet; Reliant keeps trying"
		}
	}
	if r.Status != StatusScheduled && r.Status != StatusPurging && r.Status != StatusAlreadyScheduled {
		r.PurgeAfter = nil
	}
	return r
}

// attempt makes row's call and writes its answer, answering the row's state.
func (s *service) attempt(ctx context.Context, row store.AppDeletionRow) string {
	state := store.AppDeletionStatePending
	// The row lock spans the remote call and its answer. Inline requests and
	// worker replicas must not cancel while an earlier schedule is in flight.
	err := s.db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var current []store.AppDeletionRow
		if err := s.db.Bun().NewRaw(`SELECT project_id, app, org_id, request_key, actor_user_id, project_name, want, state,
			outcome, message, purge_after, version, attempts FROM project_app_deletions WHERE project_id = ?0 AND app = ?1 FOR UPDATE`,
			row.ProjectID, row.App).Scan(ctx, &current); err != nil {
			return err
		}
		if len(current) == 0 || current[0].Version != row.Version || current[0].State != store.AppDeletionStatePending {
			return nil
		}
		a := s.answer(ctx, current[0])
		if a.NextAttemptAt.IsZero() {
			a.NextAttemptAt = s.now()
		}
		state = a.State
		return store.AnswerAppDeletion(ctx, s.db, row.ProjectID, row.App, row.Version, a)
	})
	if err != nil {
		logging.WarnContext(ctx, "project app deletion: could not record the control plane's answer; retried after the lease",
			"error", err, "project_id", row.ProjectID, "app", row.App)
	}
	return state
}

func (s *service) answer(ctx context.Context, row store.AppDeletionRow) store.AppDeletionAnswer {
	call := controlplane.ProjectAppDeletionCall{
		OrgID: row.OrgID, App: row.App, ProjectID: row.ProjectID, RequestKey: row.RequestKey,
		ActorUserID: row.ActorUserID, ProjectName: row.ProjectName,
	}
	switch row.Want {
	case store.AppDeletionWantDeleted:
		res, err := s.cp.ScheduleAppDeletionForProjectDelete(ctx, call)
		if err != nil {
			return s.refusalOr(ctx, row, err)
		}
		if res.Outcome == controlplane.AppDeletionAlreadyScheduled {
			return done(StatusAlreadyScheduled, "", res.PurgeAfter)
		}
		return done(StatusScheduled, "", res.PurgeAfter)
	case store.AppDeletionWantRestored:
		res, err := s.cp.CancelAppDeletionForProjectRestore(ctx, call)
		if err != nil {
			return s.refusalOr(ctx, row, err)
		}
		if res.Outcome == controlplane.AppDeletionCancelled {
			return done(StatusCancelled, "", nil)
		}
		return done(StatusNotScheduled, "", nil)
	case store.AppDeletionWantPurgeNow:
		res, err := s.cp.ScheduleAppDeletionForProjectDelete(ctx, call)
		if err != nil {
			return s.refusalOr(ctx, row, err)
		}
		if res.Outcome == controlplane.AppDeletionAlreadyScheduled {
			return done(StatusAlreadyScheduled, "", res.PurgeAfter)
		}
		adv, err := s.cp.AdvanceAppPurgeForProjectPurge(ctx, call)
		if err != nil {
			return s.refusalOr(ctx, row, err)
		}
		if adv.Outcome == controlplane.AppDeletionPurgeAdvanced {
			return done(StatusPurging, "", adv.PurgeAfter)
		}
		return done(StatusScheduled, "", res.PurgeAfter)
	}
	return store.AppDeletionAnswer{State: store.AppDeletionStateRefused, Outcome: string(StatusFailed),
		Message: fmt.Sprintf("unknown want %q", row.Want), NextAttemptAt: s.now()}
}

// refusalOr is a call's error as the row's answer: a refusal retrying cannot
// change is recorded; anything else (the control plane unreachable, failing,
// or predating the service) leaves the row pending, retried with backoff.
func (s *service) refusalOr(ctx context.Context, row store.AppDeletionRow, err error) store.AppDeletionAnswer {
	var refused *controlplane.ProjectOrgMoveError
	if errors.As(err, &refused) && refused.Permanent() {
		switch refused.Reason {
		case controlplane.ReasonAppDeletionAppNotFound:
			return done(StatusNotHosted, "", nil)
		case controlplane.ReasonAppDeletionAdminRequired, controlplane.ReasonAppDeletionActorNotLive:
			return refusedAs(StatusNeedsAdmin, "deleting an app needs an organization owner or admin; ask one to delete it from the app's page")
		case controlplane.ReasonAppDeletionProtectedEnvironment:
			return refusedAs(StatusNeedsStepUp, "the app has a protected environment; delete it from the app's page, which confirms with a code")
		case controlplane.ReasonAppDeletionDisabled:
			return refusedAs(StatusNotEnabled, "deleting apps is not enabled on this control plane yet")
		case controlplane.ReasonAppDeletionPurgeStarted:
			return refusedAs(StatusPurgeStarted, "the app's purge has begun; it cannot be brought back")
		}
		return refusedAs(StatusFailed, refused.Error())
	}
	wait := backoff(row.Attempts)
	logging.WarnContext(ctx, "project app deletion: the control plane did not answer; retrying",
		"error", err, "project_id", row.ProjectID, "app", row.App, "want", row.Want, "attempts", row.Attempts, "retry_in", wait)
	return store.AppDeletionAnswer{State: store.AppDeletionStatePending, Outcome: string(StatusPending),
		Message: "the control plane could not be reached; Reliant keeps trying", NextAttemptAt: s.now().Add(wait)}
}

func done(st Status, msg string, purgeAfter *time.Time) store.AppDeletionAnswer {
	return store.AppDeletionAnswer{State: store.AppDeletionStateDone, Outcome: string(st), Message: msg, PurgeAfter: purgeAfter}
}

func refusedAs(st Status, msg string) store.AppDeletionAnswer {
	return store.AppDeletionAnswer{State: store.AppDeletionStateRefused, Outcome: string(st), Message: msg}
}

// backoff is the wait before attempt n+1: a minute, doubling, at most
// maxBackoff.
func backoff(attempts int) time.Duration {
	wait := time.Minute
	for i := 1; i < attempts && wait < maxBackoff; i++ {
		wait *= 2
	}
	if wait > maxBackoff {
		wait = maxBackoff
	}
	return wait
}
