// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// The work ledger (gtm_work_attempts; research/gtm/phase5/
// design-workflow-state.md §3.2): which subjects a GTM workflow has worked
// on, how many times, and whether it may again. It replaces memory a model
// parsed out of free text (the "## Teardown <date>" notes stamp), so a
// subject a run failed on is not picked forever.
//
// A run claims its subjects when it picks them (ClaimWork, claim_gtm_work):
// the service, not the model, skips one another run holds, one BLOCKED and
// one not eligible again yet, and counts an attempt on each it claims. The
// run closes them however it ends (FinishWork, finish_gtm_work, from its
// finally): DONE resets the count, FAILED keeps it, and a failure at the
// run's attempt limit is BLOCKED, which only a person lifts
// (ResetWorkAttempt). A claim whose run died without closing it lapses at
// its lease, and the next claim counts it as a failed attempt.

// WorkState is where a subject stands in a workflow's ledger.
type WorkState string

// WorkState values.
const (
	WorkClaimed WorkState = "GTM_WORK_STATE_CLAIMED"
	WorkDone    WorkState = "GTM_WORK_STATE_DONE"
	WorkFailed  WorkState = "GTM_WORK_STATE_FAILED"
	WorkBlocked WorkState = "GTM_WORK_STATE_BLOCKED"
)

// WorkSubjectKind is what a ledger row is about.
type WorkSubjectKind string

// WorkSubjectKind values.
const (
	WorkSubjectContact WorkSubjectKind = "GTM_WORK_SUBJECT_KIND_CONTACT"
	WorkSubjectItem    WorkSubjectKind = "GTM_WORK_SUBJECT_KIND_ITEM"
)

// WorkOutcome is how a run closes one subject.
type WorkOutcome string

// WorkOutcome values.
const (
	WorkOutcomeDone   WorkOutcome = "done"
	WorkOutcomeFailed WorkOutcome = "failed"
)

// Why ClaimWork skipped a subject.
const (
	WorkSkipLeased      = "leased"
	WorkSkipBlocked     = "blocked"
	WorkSkipNotEligible = "not_eligible"
	WorkSkipOverMax     = "over_max"
	WorkSkipNotFound    = "not_found"
)

const (
	// MaxWorkSubjects caps the subjects one claim or finish names.
	MaxWorkSubjects = 100
	// DefaultWorkLease and MaxWorkLease bound how long a claim holds.
	DefaultWorkLease = 6 * time.Hour
	MaxWorkLease     = 7 * 24 * time.Hour
	// DefaultWorkMaxAttempts and MaxWorkMaxAttempts bound the failures
	// before a subject is BLOCKED.
	DefaultWorkMaxAttempts = 3
	MaxWorkMaxAttempts     = 10
	// MaxWorkRetryAfter caps a retry delay.
	MaxWorkRetryAfter = 366 * 24 * time.Hour
	maxWorkErrorLen   = 500
	// workLapsedError is the last_error of a claim whose run never closed it.
	workLapsedError = "the run that claimed it ended without closing it"
)

var workflowKeySlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// WorkAttempt is one subject in one workflow's ledger.
type WorkAttempt struct {
	WorkflowKey    string
	SubjectKind    WorkSubjectKind
	SubjectID      string
	State          WorkState
	Attempts       int32
	LeaseUntil     *time.Time
	NextEligibleAt *time.Time
	LastError      string
	LastRunID      string
	UpdatedAt      time.Time
}

// ClaimWorkInput is the input to Service.ClaimWork.
type ClaimWorkInput struct {
	// WorkflowKey names the ledger: the GTM workflow template's key.
	WorkflowKey string
	SubjectKind WorkSubjectKind
	// SubjectIDs are the candidates, in the order the run prefers them.
	SubjectIDs []string
	// RunID is the claiming run (set by the caller, never by a model).
	RunID string
	// Max caps the subjects claimed (0 claims every eligible one).
	Max int
	// Lease is how long the claim holds (0 is DefaultWorkLease).
	Lease time.Duration
	// MaxAttempts is the run's attempt limit (0 is DefaultWorkMaxAttempts):
	// a lapsed claim at it is BLOCKED rather than claimed again.
	MaxAttempts int
}

// WorkSkip is a subject a claim left, and why (a WorkSkip* reason).
type WorkSkip struct {
	SubjectID string
	Reason    string
	// Until is when a not_eligible or leased subject may be claimed again.
	Until *time.Time
}

// ClaimWorkResult is what a claim took and left, in the input's order.
type ClaimWorkResult struct {
	Claimed []string
	Skipped []WorkSkip
}

// WorkResult closes one subject.
type WorkResult struct {
	SubjectID string
	Outcome   WorkOutcome
	// Error is the short reason for a failure (no personal data).
	Error string
	// RetryAfter keeps the subject from being claimed for this long.
	RetryAfter time.Duration
}

// FinishWorkInput is the input to Service.FinishWork.
type FinishWorkInput struct {
	WorkflowKey string
	SubjectKind WorkSubjectKind
	RunID       string
	MaxAttempts int
	Results     []WorkResult
}

// FinishWorkResult is each closed subject as stored, and the subjects this
// run did not hold (not claimed, or claimed since by another run).
type FinishWorkResult struct {
	Closed     []WorkAttempt
	NotClaimed []string
}

// ResetWorkAttemptInput names the ledger row a person clears.
type ResetWorkAttemptInput struct {
	WorkflowKey string
	SubjectKind WorkSubjectKind
	SubjectID   string
}

// checkWorkLedger checks what names a ledger.
func checkWorkLedger(key string, kind WorkSubjectKind) error {
	if !workflowKeySlug.MatchString(key) {
		return invalid("workflow_key", "a GTM workflow key: lower-case letters, digits and dashes")
	}
	if kind != WorkSubjectContact && kind != WorkSubjectItem {
		return invalid("subject_kind", "contact or item")
	}
	return nil
}

// checkWorkMaxAttempts is the attempt limit n names.
func checkWorkMaxAttempts(n int) (int32, error) {
	switch {
	case n == 0:
		return DefaultWorkMaxAttempts, nil
	case n < 1 || n > MaxWorkMaxAttempts:
		return 0, invalid("max_attempts", fmt.Sprintf("1 to %d", MaxWorkMaxAttempts))
	}
	return int32(n), nil
}

// ClaimWork claims in's subjects for a run, in order, up to in.Max.
func (s *service) ClaimWork(ctx context.Context, actor Actor, in ClaimWorkInput) (ClaimWorkResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ClaimWorkResult{}, err
	}
	if err := checkWorkLedger(in.WorkflowKey, in.SubjectKind); err != nil {
		return ClaimWorkResult{}, err
	}
	if strings.TrimSpace(in.RunID) == "" {
		return ClaimWorkResult{}, invalid("run_id", "a claim is a run's")
	}
	ids, err := workSubjectIDs(in.SubjectIDs)
	if err != nil {
		return ClaimWorkResult{}, err
	}
	if in.Max < 0 {
		return ClaimWorkResult{}, invalid("max", "0 or more")
	}
	lease := in.Lease
	switch {
	case lease == 0:
		lease = DefaultWorkLease
	case lease < time.Minute || lease > MaxWorkLease:
		return ClaimWorkResult{}, invalid("lease", "1 minute to 7 days")
	}
	maxAttempts, err := checkWorkMaxAttempts(in.MaxAttempts)
	if err != nil {
		return ClaimWorkResult{}, err
	}
	var out ClaimWorkResult
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		out = ClaimWorkResult{Claimed: []string{}, Skipped: []WorkSkip{}}
		known, err := s.workSubjectsExist(ctx, actor.OrgID, in.SubjectKind, ids)
		if err != nil {
			return err
		}
		rows, err := s.store.GetWorkAttempts(ctx, actor.OrgID, in.WorkflowKey, in.SubjectKind, ids)
		if err != nil {
			return err
		}
		byID := map[string]*store.GtmWorkAttempt{}
		for _, r := range rows {
			byID[r.SubjectID] = r
		}
		now := s.now()
		until := now.Add(lease)
		for _, id := range ids {
			if !known[id] {
				out.Skipped = append(out.Skipped, WorkSkip{SubjectID: id, Reason: WorkSkipNotFound})
				continue
			}
			if in.Max > 0 && len(out.Claimed) >= in.Max {
				out.Skipped = append(out.Skipped, WorkSkip{SubjectID: id, Reason: WorkSkipOverMax})
				continue
			}
			row := byID[id]
			if row == nil {
				row = &store.GtmWorkAttempt{
					OrgID: actor.OrgID, WorkflowKey: in.WorkflowKey, SubjectKind: string(in.SubjectKind), SubjectID: id,
					CreatedAt: now,
				}
			}
			switch skip, ok := workClaimable(row, in.RunID, now, maxAttempts); {
			case ok && WorkState(row.State) == WorkClaimed && row.LastRunID == in.RunID:
				// This run's own claim, asked again (a retried node):
				// the same claim, no second attempt.
				out.Claimed = append(out.Claimed, id)
				continue
			case !ok:
				if skip.Reason == WorkSkipBlocked && WorkState(row.State) == WorkClaimed {
					// A lapsed claim at the limit: record the block.
					row.State, row.LeaseUntil, row.LastError, row.UpdatedAt = string(WorkBlocked), nil, workLapsedError, now
					if err := s.store.PutWorkAttempt(ctx, row); err != nil {
						return err
					}
				}
				out.Skipped = append(out.Skipped, skip)
				continue
			}
			if WorkState(row.State) == WorkClaimed {
				row.LastError = workLapsedError
			}
			row.State, row.Attempts, row.LeaseUntil = string(WorkClaimed), row.Attempts+1, &until
			row.LastRunID, row.UpdatedAt = in.RunID, now
			if err := s.store.PutWorkAttempt(ctx, row); err != nil {
				return err
			}
			out.Claimed = append(out.Claimed, id)
		}
		return nil
	})
	if err != nil {
		return ClaimWorkResult{}, err
	}
	return out, nil
}

// workClaimable is whether runID may claim row now, or why not.
func workClaimable(row *store.GtmWorkAttempt, runID string, now time.Time, maxAttempts int32) (WorkSkip, bool) {
	switch WorkState(row.State) {
	case WorkBlocked:
		return WorkSkip{SubjectID: row.SubjectID, Reason: WorkSkipBlocked}, false
	case WorkClaimed:
		if row.LastRunID == runID {
			return WorkSkip{}, true
		}
		if row.LeaseUntil != nil && row.LeaseUntil.After(now) {
			return WorkSkip{SubjectID: row.SubjectID, Reason: WorkSkipLeased, Until: row.LeaseUntil}, false
		}
		// Lapsed: its run counted an attempt and never closed it.
		if row.Attempts >= maxAttempts {
			return WorkSkip{SubjectID: row.SubjectID, Reason: WorkSkipBlocked}, false
		}
		return WorkSkip{}, true
	}
	if row.NextEligibleAt != nil && row.NextEligibleAt.After(now) {
		return WorkSkip{SubjectID: row.SubjectID, Reason: WorkSkipNotEligible, Until: row.NextEligibleAt}, false
	}
	return WorkSkip{}, true
}

// FinishWork closes the subjects a run claimed.
func (s *service) FinishWork(ctx context.Context, actor Actor, in FinishWorkInput) (FinishWorkResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return FinishWorkResult{}, err
	}
	if err := checkWorkLedger(in.WorkflowKey, in.SubjectKind); err != nil {
		return FinishWorkResult{}, err
	}
	if strings.TrimSpace(in.RunID) == "" {
		return FinishWorkResult{}, invalid("run_id", "a claim is a run's")
	}
	maxAttempts, err := checkWorkMaxAttempts(in.MaxAttempts)
	if err != nil {
		return FinishWorkResult{}, err
	}
	if len(in.Results) > MaxWorkSubjects {
		return FinishWorkResult{}, invalid("results", fmt.Sprintf("at most %d", MaxWorkSubjects))
	}
	ids := make([]string, 0, len(in.Results))
	for _, r := range in.Results {
		if err := checkID("results.subject_id", r.SubjectID); err != nil {
			return FinishWorkResult{}, err
		}
		if slices.Contains(ids, r.SubjectID) {
			return FinishWorkResult{}, invalid("results", "each subject once")
		}
		if r.Outcome != WorkOutcomeDone && r.Outcome != WorkOutcomeFailed {
			return FinishWorkResult{}, invalid("results.outcome", "done or failed")
		}
		if r.RetryAfter < 0 || r.RetryAfter > MaxWorkRetryAfter {
			return FinishWorkResult{}, invalid("results.retry_after", "0 to 366 days")
		}
		ids = append(ids, r.SubjectID)
	}
	out := FinishWorkResult{Closed: []WorkAttempt{}, NotClaimed: []string{}}
	if len(ids) == 0 {
		return out, nil
	}
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		out = FinishWorkResult{Closed: []WorkAttempt{}, NotClaimed: []string{}}
		rows, err := s.store.GetWorkAttempts(ctx, actor.OrgID, in.WorkflowKey, in.SubjectKind, ids)
		if err != nil {
			return err
		}
		byID := map[string]*store.GtmWorkAttempt{}
		for _, r := range rows {
			byID[r.SubjectID] = r
		}
		now := s.now()
		for _, r := range in.Results {
			row := byID[r.SubjectID]
			if row == nil || WorkState(row.State) != WorkClaimed || row.LastRunID != in.RunID {
				out.NotClaimed = append(out.NotClaimed, r.SubjectID)
				continue
			}
			row.LeaseUntil, row.UpdatedAt = nil, now
			row.NextEligibleAt = nil
			if r.RetryAfter > 0 {
				at := now.Add(r.RetryAfter)
				row.NextEligibleAt = &at
			}
			if r.Outcome == WorkOutcomeDone {
				row.State, row.Attempts, row.LastError = string(WorkDone), 0, ""
			} else {
				row.State, row.LastError = string(WorkFailed), truncateRunes(strings.TrimSpace(r.Error), maxWorkErrorLen)
				if row.LastError == "" {
					row.LastError = "failed"
				}
				if row.Attempts >= maxAttempts {
					row.State, row.NextEligibleAt = string(WorkBlocked), nil
				}
			}
			if err := s.store.PutWorkAttempt(ctx, row); err != nil {
				return err
			}
			out.Closed = append(out.Closed, workAttemptFromRow(row))
		}
		return nil
	})
	if err != nil {
		return FinishWorkResult{}, err
	}
	return out, nil
}

// ResetWorkAttempt clears a subject's row in a workflow's ledger, so the
// workflow may claim it again from nothing: a person's act (an agent never
// unblocks what its own runs blocked).
func (s *service) ResetWorkAttempt(ctx context.Context, actor Actor, in ResetWorkAttemptInput) error {
	if err := s.requirePerson(ctx, actor, "reset a workflow's attempts on a subject"); err != nil {
		return err
	}
	if err := firstErr(checkWorkLedger(in.WorkflowKey, in.SubjectKind), checkID("subject_id", in.SubjectID)); err != nil {
		return err
	}
	return s.notFound(ctx, s.store.DeleteWorkAttempt(ctx, actor.OrgID, in.WorkflowKey, in.SubjectKind, in.SubjectID), "work attempt", in.SubjectID)
}

// workSubjectIDs checks a claim's candidates: 1 to MaxWorkSubjects ids,
// each once.
func workSubjectIDs(in []string) ([]string, error) {
	if len(in) == 0 || len(in) > MaxWorkSubjects {
		return nil, invalid("subject_ids", fmt.Sprintf("1 to %d", MaxWorkSubjects))
	}
	out := make([]string, 0, len(in))
	for _, id := range in {
		id = strings.TrimSpace(id)
		if err := checkID("subject_ids", id); err != nil {
			return nil, err
		}
		if slices.Contains(out, id) {
			return nil, invalid("subject_ids", "each subject once")
		}
		out = append(out, id)
	}
	return out, nil
}

// workSubjectsExist is which of ids are the org's subjects of kind.
func (s *service) workSubjectsExist(ctx context.Context, orgID string, kind WorkSubjectKind, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	if kind == WorkSubjectContact {
		rows, err := s.store.GetContactsByID(ctx, orgID, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.ID] = true
		}
		return out, nil
	}
	for _, id := range ids {
		if _, err := s.store.GetItem(ctx, orgID, id); err == nil {
			out[id] = true
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	return out, nil
}

func workAttemptFromRow(r *store.GtmWorkAttempt) WorkAttempt {
	return WorkAttempt{
		WorkflowKey: r.WorkflowKey, SubjectKind: WorkSubjectKind(r.SubjectKind), SubjectID: r.SubjectID,
		State: WorkState(r.State), Attempts: r.Attempts, LeaseUntil: r.LeaseUntil, NextEligibleAt: r.NextEligibleAt,
		LastError: r.LastError, LastRunID: r.LastRunID, UpdatedAt: r.UpdatedAt,
	}
}

// truncateRunes is s cut to at most n runes.
func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
