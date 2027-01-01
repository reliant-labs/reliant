// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

var roleSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// What a claim that ended without its holder saying so records.
const (
	lapsedReason    = "the lease ran out"
	runFailedReason = "the run failed"
)

func checkRole(role string) error {
	if !roleSlug.MatchString(role) {
		return invalid("role", "a slug: lower-case letters, digits and dashes")
	}
	return nil
}

// holder is how the actor holds a claim: as a person, or as their run.
func holder(actor Actor) (HolderKind, error) {
	switch {
	case actor.Person():
		return HolderPerson, nil
	case actor.Kind == ActorAgent && actor.RunID != "":
		return HolderRun, nil
	}
	return "", personOnly(actor, "claim a task outside a run")
}

// holds reports whether c is the actor's.
func holds(actor Actor, c *store.WorkClaim) bool {
	if HolderKind(c.HolderKind) == HolderPerson {
		return actor.Person() && c.UserID == actor.UserID
	}
	return actor.Kind == ActorAgent && actor.RunID != "" && c.RunID == actor.RunID
}

// activeClaim is the task's active claim for role, or nil.
func (s *service) activeClaim(ctx context.Context, orgID, taskID, role string) (*store.WorkClaim, error) {
	found, err := store.ListWorkClaim(ctx, s.deps.DB, orm.WhereEq(store.WorkClaimFieldOrgID, orgID), orm.WhereEq(store.WorkClaimFieldTaskID, taskID),
		orm.WhereEq(store.WorkClaimFieldRole, role), orm.WhereEq(store.WorkClaimFieldState, string(ClaimActive)))
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// stale is the refusal of a claim the actor no longer holds.
func (s *service) stale(ctx context.Context, t *store.WorkTask, role string, ended ClaimState) error {
	e := &StaleClaimError{TaskNumber: t.Number, Role: role, Ended: ended}
	current, err := s.activeClaim(ctx, t.OrgID, t.ID, role)
	if err != nil {
		return err
	}
	if current != nil && ended != ClaimActive {
		e.HeldBy = &ClaimHolder{Kind: HolderKind(current.HolderKind), UserID: current.UserID, WorkflowName: current.WorkflowName}
	}
	return svcerr.WithMessage(e, e.Error())
}

// checkFence refuses a run acting on a task it lost: one whose claim lapsed,
// was given back or was taken by another, or that names a fence it does not
// hold. A run that never claimed the task, or closed its claim itself, may
// act.
func (s *service) checkFence(ctx context.Context, actor Actor, t *store.WorkTask, fence int64) error {
	if actor.Person() || actor.RunID == "" {
		if fence != 0 && !actor.Person() {
			return invalid("fence", "only a run holds one")
		}
		return nil
	}
	mine, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", t.OrgID).Where("task_id = ?", t.ID).Where("holder_kind = 'run'").Where("run_id = ?", actor.RunID).OrderExpr("fence DESC")
	})
	if err != nil {
		return err
	}
	var held *store.WorkClaim
	for _, c := range mine {
		if ClaimState(c.State) == ClaimActive {
			if fence == 0 || c.Fence == fence {
				return nil
			}
			held = c
		}
	}
	switch {
	case held != nil:
		return s.stale(ctx, t, held.Role, ClaimActive)
	case len(mine) == 0:
		if fence != 0 {
			return refuse(ErrStaleClaim, fmt.Sprintf("you have no claim on T-%d; claim it first", t.Number))
		}
		return nil
	}
	last := mine[0]
	ended := ClaimState(last.State)
	current, err := s.activeClaim(ctx, t.OrgID, t.ID, last.Role)
	if err != nil {
		return err
	}
	if ended == ClaimLapsed || ended == ClaimReleased || current != nil || fence != 0 {
		return s.stale(ctx, t, last.Role, ended)
	}
	return nil
}

// needsAccepted reports whether a run must wait for the task to be accepted
// before claiming role: the roles that do the work. Sorting a proposal (any
// other role) is what triage is for, and a person is not limited.
func needsAccepted(kind HolderKind, role string) bool {
	return kind == HolderRun && (role == RoleBuild || role == RoleFix || role == RoleShip)
}

// claimLocked claims role on a task the transaction holds. The bool says the
// actor already held it.
func (s *service) claimLocked(ctx context.Context, actor Actor, t *store.WorkTask, role string) (*store.WorkClaim, bool, error) {
	kind, err := holder(actor)
	if err != nil {
		return nil, false, err
	}
	current, err := s.activeClaim(ctx, t.OrgID, t.ID, role)
	if err != nil {
		return nil, false, err
	}
	if current != nil {
		if !holds(actor, current) {
			by := "another run"
			if HolderKind(current.HolderKind) == HolderPerson {
				by = "a person"
			} else if current.WorkflowName != "" {
				by = "a run of the " + current.WorkflowName + " workflow"
			}
			return nil, false, refuse(ErrClaimed, fmt.Sprintf("%s holds the %s role on T-%d", by, role, t.Number))
		}
		return current, true, nil
	}
	// MayAccept runs too: they move the task out of triage first, so that
	// acceptance is a recorded move.
	if needsAccepted(kind, role) {
		lane, err := row[store.WorkLane](ctx, s.deps.DB, t.OrgID, t.LaneID, "lane", "")
		if err != nil {
			return nil, false, err
		}
		if Category(lane.Category) == CategoryTriage {
			return nil, false, refuse(ErrTriage, fmt.Sprintf("T-%d is still in triage: it must be accepted (moved out of triage) before a run can claim %s on it", t.Number, role))
		}
	}
	open, err := s.openWaits(ctx, t.OrgID, t.ID)
	if err != nil {
		return nil, false, err
	}
	if open > 0 {
		return nil, false, refuse(ErrWaiting, fmt.Sprintf("T-%d is waiting, so nothing new can claim it", t.Number))
	}
	if role == RoleReview && kind == HolderRun {
		built, err := s.built(ctx, t.OrgID, t.ID, actor.RunID)
		if err != nil {
			return nil, false, err
		}
		if built {
			return nil, false, ErrBuiltIt
		}
	}
	var fence int64
	if err := s.deps.DB.QueryRow(ctx, `UPDATE work_tasks SET next_fence = next_fence + 1 WHERE org_id = $1 AND id = $2 RETURNING next_fence`,
		t.OrgID, t.ID).Scan(&fence); err != nil {
		return nil, false, fmt.Errorf("work: take a fence: %w", err)
	}
	counts := true
	now := s.now()
	c := &store.WorkClaim{
		ID: newID(), OrgID: t.OrgID, TaskID: t.ID, Role: role, HolderKind: string(kind), UserID: actor.UserID, Fence: fence,
		State: string(ClaimActive), CountsAgainstLimit: &counts, CreatedAt: now,
	}
	if kind == HolderRun {
		until := now.Add(DefaultLease)
		c.RunID, c.ChatID, c.WorkflowName, c.LeaseUntil = actor.RunID, actor.ChatID, actor.WorkflowName, &until
	}
	if err := store.CreateWorkClaim(ctx, s.deps.DB, c); err != nil {
		return nil, false, fmt.Errorf("work: claim: %w", err)
	}
	return c, false, s.record(ctx, actor, onTask(t.ID), EventTaskClaimed, ClaimData{Role: role, HolderKind: kind})
}

// built reports whether the run ever held build or fix on the task.
func (s *service) built(ctx context.Context, orgID, taskID, runID string) (bool, error) {
	n, err := store.CountWorkClaim(ctx, s.deps.DB, orm.WhereEq(store.WorkClaimFieldOrgID, orgID), orm.WhereEq(store.WorkClaimFieldTaskID, taskID),
		orm.WhereEq(store.WorkClaimFieldRunID, runID), orm.WhereIn(store.WorkClaimFieldRole, []string{RoleBuild, RoleFix}))
	return n > 0, err
}

func (s *service) claimResult(ctx context.Context, actor Actor, c *store.WorkClaim, already bool, taskID string) (ClaimResult, error) {
	t, err := s.task(ctx, actor, taskID)
	if err != nil {
		return ClaimResult{}, err
	}
	return ClaimResult{Claim: s.claimsFrom(ctx, actor, []*store.WorkClaim{c})[0], Task: t, AlreadyHeld: already}, nil
}

// Claim implements Service.
func (s *service) Claim(ctx context.Context, actor Actor, in ClaimInput) (ClaimResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ClaimResult{}, err
	}
	actor = s.named(ctx, actor)
	if err := checkRole(in.Role); err != nil {
		return ClaimResult{}, err
	}
	if _, err := holder(actor); err != nil {
		return ClaimResult{}, err
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return ClaimResult{}, err
	}
	var claim *store.WorkClaim
	var already bool
	err := s.taskClaimTx(ctx, func(ctx context.Context) (*store.WorkTask, error) {
		return s.lockTask(ctx, actor.OrgID, in.TaskID)
	}, func(ctx context.Context, t *store.WorkTask) error {
		var err error
		if claim, already, err = s.claimLocked(ctx, actor, t, in.Role); err != nil {
			return err
		}
		if already && HolderKind(claim.HolderKind) == HolderRun {
			return s.extend(ctx, claim)
		}
		return nil
	})
	if err != nil {
		return ClaimResult{}, err
	}
	return s.claimResult(ctx, actor, claim, already, in.TaskID)
}

// ClaimNext implements Service.
func (s *service) ClaimNext(ctx context.Context, actor Actor, in ClaimNextInput) (*ClaimResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return nil, err
	}
	actor = s.named(ctx, actor)
	if err := checkRole(in.Role); err != nil {
		return nil, err
	}
	kind, err := holder(actor)
	if err != nil {
		return nil, err
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return nil, err
	}
	filter := in.Filter
	if len(filter.Categories) == 0 {
		filter.Categories = []Category{CategoryReady}
	}
	notWaiting := false
	filter.Waiting = &notWaiting
	var claim *store.WorkClaim
	err = s.tx(ctx, func(ctx context.Context) error {
		claim = nil
		var passed []string
		for {
			t := new(store.WorkTask)
			q := s.deps.DB.Bun().NewSelect().Model(t).Where("work_tasks.org_id = ?", actor.OrgID).
				Where("NOT EXISTS (SELECT 1 FROM work_claims c WHERE c.org_id = work_tasks.org_id AND c.task_id = work_tasks.id AND c.role = ? AND c.state = 'active' AND (c.lease_until IS NULL OR c.lease_until > ?))", in.Role, s.now())
			q, err := s.filterTasks(ctx, actor, q, filter)
			if err != nil {
				return err
			}
			if needsAccepted(kind, in.Role) {
				q = q.Where("NOT EXISTS (SELECT 1 FROM work_lanes l WHERE l.org_id = work_tasks.org_id AND l.id = work_tasks.lane_id AND l.category = ?)", string(CategoryTriage))
			}
			if in.Role == RoleReview && kind == HolderRun {
				q = q.Where("NOT EXISTS (SELECT 1 FROM work_claims c WHERE c.org_id = work_tasks.org_id AND c.task_id = work_tasks.id AND c.run_id = ? AND c.role IN ('build', 'fix'))", actor.RunID)
			}
			if len(passed) > 0 {
				q = q.Where("work_tasks.id NOT IN (?)", bun.List(passed))
			}
			// A task another claimer holds is skipped, not waited for.
			err = q.OrderExpr(taskOrder).Limit(1).For("NO KEY UPDATE OF work_tasks SKIP LOCKED").Scan(ctx)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("work: find the next task: %w", err)
			}
			// The query read claims and waits as of when it began; ask again
			// now the task is held. Refused candidates are skipped without
			// rolling back their lease accounting.
			if err := s.lapseTaskClaims(ctx, t); err != nil {
				return err
			}
			c, already, err := s.claimLocked(ctx, actor, t, in.Role)
			switch {
			case errors.Is(err, ErrClaimed), errors.Is(err, ErrWaiting), errors.Is(err, ErrBuiltIt), errors.Is(err, ErrTriage), err == nil && already:
				passed = append(passed, t.ID)
				continue
			case err != nil:
				return err
			}
			claim = c
			return nil
		}
	})
	if err != nil || claim == nil {
		return nil, err
	}
	out, err := s.claimResult(ctx, actor, claim, false, claim.TaskID)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// extend renews a run's lease.
func (s *service) extend(ctx context.Context, c *store.WorkClaim) error {
	until := s.now().Add(DefaultLease)
	c.LeaseUntil = &until
	if err := store.UpdateWorkClaimMasked(ctx, s.deps.DB, c, []string{store.WorkClaimFieldLeaseUntil}); err != nil {
		return fmt.Errorf("work: renew claim: %w", err)
	}
	return nil
}

// heldClaim reads the org's claim and locks its task.
func (s *service) heldClaim(ctx context.Context, orgID, claimID string) (*store.WorkClaim, *store.WorkTask, error) {
	c, err := row[store.WorkClaim](ctx, s.deps.DB, orgID, claimID, "claim", "")
	if err != nil {
		return nil, nil, err
	}
	t, err := s.lockTask(ctx, orgID, c.TaskID)
	if err != nil {
		return nil, nil, err
	}
	// Read again now that the task is held.
	c, err = row[store.WorkClaim](ctx, s.deps.DB, orgID, claimID, "claim", "")
	return c, t, err
}

// taskClaimTx commits lease accounting even when the requested operation is
// refused. The task stays locked between expiry and the operation. A savepoint
// ensures none of the operation's writes survive its error; database conflicts
// still abort and retry the whole transaction.
func (s *service) taskClaimTx(ctx context.Context, lock func(context.Context) (*store.WorkTask, error), fn func(context.Context, *store.WorkTask) error) error {
	var refusal error
	err := s.tx(ctx, func(ctx context.Context) error {
		refusal = nil // A transaction attempt may be retried.
		t, err := lock(ctx)
		if err != nil {
			return err
		}
		if err := s.lapseTaskClaims(ctx, t); err != nil {
			return err
		}
		if _, err := s.deps.DB.Exec(ctx, "SAVEPOINT work_operation"); err != nil {
			return err
		}
		if err := fn(ctx, t); err != nil {
			if orm.RetryOnSQLState("40001", "40P01")(err) || store.RetryTxAborted(err) {
				return err
			}
			if _, rollbackErr := s.deps.DB.Exec(ctx, "ROLLBACK TO SAVEPOINT work_operation"); rollbackErr != nil {
				return rollbackErr
			}
			refusal = err
		}
		_, err = s.deps.DB.Exec(ctx, "RELEASE SAVEPOINT work_operation")
		return err
	})
	if err != nil {
		return err
	}
	return refusal
}

// claimTx locks a claim's task and re-reads the claim after lease accounting.
// The sweeper uses heldClaim instead: it may extend a still-active expired lease.
func (s *service) claimTx(ctx context.Context, orgID, claimID string, fn func(context.Context, *store.WorkTask, *store.WorkClaim) error) error {
	return s.taskClaimTx(ctx, func(ctx context.Context) (*store.WorkTask, error) {
		_, t, err := s.heldClaim(ctx, orgID, claimID)
		return t, err
	}, func(ctx context.Context, t *store.WorkTask) error {
		c, err := row[store.WorkClaim](ctx, s.deps.DB, orgID, claimID, "claim", "")
		if err != nil {
			return err
		}
		return fn(ctx, t, c)
	})
}

// ownClaim checks that the actor holds c and names its fence.
func (s *service) ownClaim(ctx context.Context, actor Actor, t *store.WorkTask, c *store.WorkClaim, fence int64) error {
	if !holds(actor, c) {
		return refuse(ErrClaimed, fmt.Sprintf("someone else holds that claim on T-%d", t.Number))
	}
	if HolderKind(c.HolderKind) == HolderRun && fence != c.Fence {
		return s.stale(ctx, t, c.Role, ClaimActive)
	}
	return nil
}

// RenewClaim implements Service.
func (s *service) RenewClaim(ctx context.Context, actor Actor, ref ClaimRef) (Claim, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Claim{}, err
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return Claim{}, err
	}
	var claim *store.WorkClaim
	err := s.claimTx(ctx, actor.OrgID, ref.ClaimID, func(ctx context.Context, t *store.WorkTask, c *store.WorkClaim) error {
		if err := s.ownClaim(ctx, actor, t, c, ref.Fence); err != nil {
			return err
		}
		if ClaimState(c.State) != ClaimActive {
			return s.stale(ctx, t, c.Role, ClaimState(c.State))
		}
		claim = c
		if HolderKind(c.HolderKind) == HolderRun {
			return s.extend(ctx, c)
		}
		return nil
	})
	if err != nil {
		return Claim{}, err
	}
	return s.claimsFrom(ctx, actor, []*store.WorkClaim{claim})[0], nil
}

// FinishClaim implements Service.
func (s *service) FinishClaim(ctx context.Context, actor Actor, in FinishClaimInput) (Claim, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Claim{}, err
	}
	actor = s.named(ctx, actor)
	var state ClaimState
	switch in.Outcome {
	case OutcomeDone:
		state = ClaimDone
	case OutcomeFailed:
		state = ClaimFailed
	case OutcomeReleased:
		state = ClaimReleased
	default:
		return Claim{}, invalid("outcome", "done, failed or released")
	}
	reason, err := checkText("reason", in.Reason, false, maxReason)
	if err != nil {
		return Claim{}, err
	}
	if err := s.lapseExpired(ctx, actor.OrgID); err != nil {
		return Claim{}, err
	}
	var claim *store.WorkClaim
	err = s.claimTx(ctx, actor.OrgID, in.ClaimID, func(ctx context.Context, t *store.WorkTask, c *store.WorkClaim) error {
		claim = c
		// Any person may give a claim back for someone; done and failed are
		// the holder's to say.
		if !actor.Person() || state != ClaimReleased {
			if err := s.ownClaim(ctx, actor, t, c, in.Fence); err != nil {
				return err
			}
		}
		switch ClaimState(c.State) {
		case ClaimActive:
			return s.endClaim(ctx, actor, t, c, state, reason)
		case state:
			// Asked again (a retried node): the same answer.
			return nil
		}
		return s.stale(ctx, t, c.Role, ClaimState(c.State))
	})
	if err != nil {
		return Claim{}, err
	}
	return s.claimsFrom(ctx, actor, []*store.WorkClaim{claim})[0], nil
}

// endClaim closes an active claim and, when it failed or lapsed, blocks the
// role after MaxFailedAttempts in a row.
func (s *service) endClaim(ctx context.Context, actor Actor, t *store.WorkTask, c *store.WorkClaim, state ClaimState, reason string) error {
	now := s.now()
	c.State, c.Reason, c.EndedAt = string(state), reason, &now
	if err := store.UpdateWorkClaimMasked(ctx, s.deps.DB, c, []string{
		store.WorkClaimFieldState, store.WorkClaimFieldReason, store.WorkClaimFieldEndedAt,
	}); err != nil {
		return fmt.Errorf("work: close claim: %w", err)
	}
	typ := EventTaskClaimFinished
	switch state {
	case ClaimReleased:
		typ = EventTaskClaimReleased
	case ClaimFailed, ClaimLapsed:
		typ = EventTaskClaimFailed
	}
	if err := s.record(ctx, actor, onTask(t.ID), typ, ClaimData{Role: c.Role, HolderKind: HolderKind(c.HolderKind), Outcome: state, Reason: reason}); err != nil {
		return err
	}
	if typ != EventTaskClaimFailed {
		return nil
	}
	return s.blockAfterFailures(ctx, t, c.Role)
}

// blockAfterFailures sets the task waiting on a person once role has failed
// MaxFailedAttempts times in a row.
func (s *service) blockAfterFailures(ctx context.Context, t *store.WorkTask, role string) error {
	n, _, err := s.failures(ctx, t.OrgID, t.ID, role)
	if err != nil || n < MaxFailedAttempts {
		return err
	}
	open, err := store.CountWorkWait(ctx, s.deps.DB, orm.WhereEq(store.WorkWaitFieldOrgID, t.OrgID), orm.WhereEq(store.WorkWaitFieldTaskID, t.ID),
		orm.WhereEq(store.WorkWaitFieldKind, string(WaitAttempts)), orm.WhereEq(store.WorkWaitFieldRole, role),
		orm.WhereIsNull(store.WorkWaitFieldClearedAt))
	if err != nil || open > 0 {
		return err
	}
	who, err := s.whoAnswers(ctx, t)
	if err != nil {
		return err
	}
	return s.insertWait(ctx, system(t.OrgID), &store.WorkWait{
		TaskID: t.ID, Kind: string(WaitAttempts), Role: &role, OnUserID: nullable(who),
	}, 0)
}

// whoAnswers is who a blocked task asks: its assignee if a person, else its
// goal's owner, else its creator if a person, else any member (""). Someone
// who has left the org is passed over.
func (s *service) whoAnswers(ctx context.Context, t *store.WorkTask) (string, error) {
	var candidates []string
	if deref(t.AssigneeKind) == string(AssigneePerson) {
		candidates = append(candidates, deref(t.AssigneeID))
	}
	if t.GoalID != nil {
		g, err := row[store.WorkGoal](ctx, s.deps.DB, t.OrgID, *t.GoalID, "goal", "")
		if err != nil {
			return "", err
		}
		candidates = append(candidates, deref(g.OwnerUserID))
	}
	if ActorKind(t.CreatedByKind) == ActorPerson {
		candidates = append(candidates, t.CreatedByUserID)
	}
	for _, id := range candidates {
		if id != "" && s.isMember(ctx, id, t.OrgID) {
			return id, nil
		}
	}
	return "", nil
}

// lapseTaskClaims rechecks every role on the affected task, under its lock.
// The org-wide cleanup is bounded and cannot establish a task's lease validity.
func (s *service) lapseTaskClaims(ctx context.Context, t *store.WorkTask) error {
	expired, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", t.OrgID).Where("task_id = ?", t.ID).
			Where("state = 'active'").Where("lease_until <= ?", s.now()).OrderExpr("fence")
	})
	if err != nil {
		return err
	}
	for _, c := range expired {
		if err := s.endClaim(ctx, system(t.OrgID), t, c, ClaimLapsed, lapsedReason); err != nil {
			return err
		}
	}
	return nil
}

// lapseExpired ends the org's claims whose lease ran out, so what reads the
// claims next sees them as they are. It runs before the caller's own
// transaction, one task at a time.
func (s *service) lapseExpired(ctx context.Context, orgID string) error {
	expired, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("org_id = ?", orgID).Where("state = 'active'").Where("lease_until <= ?", s.now()).OrderExpr("task_id, fence").Limit(MaxPageSize)
	})
	if err != nil {
		return err
	}
	for _, e := range expired {
		if err := s.tx(ctx, func(ctx context.Context) error {
			c, t, err := s.heldClaim(ctx, orgID, e.ID)
			if err != nil {
				return err
			}
			if ClaimState(c.State) != ClaimActive || c.LeaseUntil == nil || c.LeaseUntil.After(s.now()) {
				return nil
			}
			return s.endClaim(ctx, system(orgID), t, c, ClaimLapsed, lapsedReason)
		}); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

// ListClaims implements Service.
func (s *service) ListClaims(ctx context.Context, actor Actor, in ListClaimsInput) (ClaimPage, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ClaimPage{}, err
	}
	p, err := pageOf(in.Page)
	if err != nil {
		return ClaimPage{}, err
	}
	if err := s.requireSubject(ctx, actor.OrgID, in.TaskID, ""); err != nil {
		return ClaimPage{}, err
	}
	var found []*store.WorkClaim
	q := s.deps.DB.Bun().NewSelect().Model(&found).Where("org_id = ?", actor.OrgID).Where("state = 'active'").
		Where("lease_until IS NULL OR lease_until > ?", s.now())
	if in.TaskID != "" {
		q = q.Where("task_id = ?", in.TaskID)
	}
	total, err := q.OrderExpr("created_at, id").Limit(p.limit).Offset(p.offset).ScanAndCount(ctx)
	if err != nil {
		return ClaimPage{}, fmt.Errorf("work: list claims: %w", err)
	}
	lanes, err := s.lanesByID(ctx, actor.OrgID)
	if err != nil {
		return ClaimPage{}, err
	}
	ids := make([]string, len(found))
	for i, c := range found {
		ids[i] = c.TaskID
	}
	refs, err := s.taskRefs(ctx, actor.OrgID, ids, lanes)
	if err != nil {
		return ClaimPage{}, err
	}
	out := ClaimPage{Claims: s.claimsFrom(ctx, actor, found), PageResult: p.result(len(found), total)}
	for i := range out.Claims {
		out.Claims[i].Task = refs[out.Claims[i].TaskID]
	}
	return out, nil
}

// ListRunClaims implements Service.
func (s *service) ListRunClaims(ctx context.Context, afterID string, limit int) ([]RunClaim, error) {
	if limit <= 0 || limit > MaxPageSize {
		limit = MaxPageSize
	}
	found, err := rows[store.WorkClaim](ctx, s.deps.DB, func(q *bun.SelectQuery) *bun.SelectQuery {
		return q.Where("state = 'active'").Where("holder_kind = 'run'").Where("id > ?", afterID).OrderExpr("id").Limit(int64(limit))
	})
	if err != nil {
		return nil, err
	}
	out := make([]RunClaim, len(found))
	for i, c := range found {
		out[i] = RunClaim{ID: c.ID, OrgID: c.OrgID, TaskID: c.TaskID, RunID: c.RunID, Fence: c.Fence}
		if c.LeaseUntil != nil {
			out[i].LeaseUntil = *c.LeaseUntil
		}
	}
	return out, nil
}

// SweepClaim implements Service. A claim still recorded active is renewed for
// a running run even past its lease: nothing else took it. One renewed since
// it was listed is left alone: a chat's next turn revives its run and claims
// again, and the state given may be from before that.
func (s *service) SweepClaim(ctx context.Context, claim RunClaim, state RunState) error {
	if state < RunRunning || state > RunFailed {
		return invalid("state", "not a run state")
	}
	err := s.tx(ctx, func(ctx context.Context) error {
		c, t, err := s.heldClaim(ctx, claim.OrgID, claim.ID)
		if err != nil {
			return err
		}
		if ClaimState(c.State) != ClaimActive || c.Fence != claim.Fence || HolderKind(c.HolderKind) != HolderRun {
			return nil
		}
		// Renewed since it was listed.
		if c.LeaseUntil == nil || !c.LeaseUntil.Equal(claim.LeaseUntil) {
			return nil
		}
		switch state {
		case RunRunning:
			return s.extend(ctx, c)
		case RunPaused:
			// Released, not lapsed, and before the next claim or move in the
			// org finds it past its lease and lapses it.
			if c.LeaseUntil.Sub(s.now()) > PausedReleaseMargin {
				return nil
			}
			return s.endClaim(ctx, system(c.OrgID), t, c, ClaimReleased, "the run was paused")
		case RunEnded:
			return s.endClaim(ctx, system(c.OrgID), t, c, ClaimReleased, "the run ended")
		default:
			return s.endClaim(ctx, system(c.OrgID), t, c, ClaimFailed, runFailedReason)
		}
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
