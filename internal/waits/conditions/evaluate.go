// Copyright (c) 2026 Reliant Labs

// Package conditions evaluates a wait's conditions: pure functions of the
// condition, its last state, a read-only GitHubReader and the time. They
// keep no state of their own and write nothing anywhere; the caller (the
// registration service, the scanner) stores the LeafState they return.
//
// Evaluation is level-triggered: every check reads the current truth as the
// wait's owner, so a missed or duplicated webhook can only change when a
// condition is noticed, never whether.
package conditions

import (
	"context"
	"errors"
	"maps"
	"strconv"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ErrUnsupported is a condition this deployment cannot evaluate: a
// release.contains with no control plane to read releases from.
var ErrUnsupported = errors.New("waits: condition kind not supported yet")

// ErrInvalid is a stored condition the evaluator cannot read: no kind, no
// repository id. Registration never stores one.
var ErrInvalid = errors.New("waits: invalid condition")

// Env is what an evaluation reads through.
type Env struct {
	// Reader is GitHub, read as Owner.
	Reader GitHubReader
	// Owner is the wait's owner (waits.user_id): every read is theirs.
	Owner string
	// Now is the evaluation's time.
	Now time.Time
	// LocalOnly preserves remote states without attempting GitHub reads.
	LocalOnly bool
	// OrgID is the wait's organization (waits.org_id): the only one whose
	// releases release.contains reads.
	OrgID string
	// Releases reads an environment's current release (release.contains);
	// nil in a deployment with no hosted control plane.
	Releases ReleaseReader
}

// LeafState is one condition's progress as last evaluated: one element of
// waits.leaf_state, a JSON array in condition order. Index, Met, Evidence,
// LastError and CheckedAt are what reliant.v1.WaitLeafStatus shows; the rest
// is the evaluator's own memory between checks.
type LeafState struct {
	Index int  `json:"index"`
	Met   bool `json:"met"`
	// Evidence is what was observed, formatted here (a merge commit, a tag,
	// a conclusion, a time). Never pull request titles or bodies.
	Evidence  map[string]string `json:"evidence,omitempty"`
	LastError string            `json:"last_error,omitempty"`
	CheckedAt time.Time         `json:"checked_at,omitzero"`
	// Errors counts the evaluations in a row that failed.
	Errors int `json:"errors,omitempty"`
	// ETags are the last ETag of each read the condition made, keyed by
	// the read; a 304 for one means nothing it decided on changed.
	ETags map[string]string `json:"etags,omitempty"`
	// Memo keeps what a later check needs from a read a 304 does not
	// repeat: a pull request's head, its merge commit.
	Memo map[string]string `json:"memo,omitempty"`
	// Since is when an "any review" condition started counting reviews:
	// its first evaluation (registration).
	Since time.Time `json:"since,omitzero"`
	// Baseline is github.push's snapshot of the matching refs at its first
	// evaluation (refDigest); HasBaseline tells an empty snapshot from none.
	Baseline    string `json:"baseline,omitempty"`
	HasBaseline bool   `json:"has_baseline,omitempty"`
	// Quiet counts release.contains' checks in a row that changed nothing;
	// it slows the condition's poll (Schedule.NextCheck).
	Quiet int `json:"quiet,omitempty"`
}

// Result is a whole wait's evaluation.
type Result struct {
	// Met is the conditions holding, combined by the wait's mode.
	Met bool
	// States is every condition's state after this evaluation, in condition
	// order. A condition not evaluated (mode any stops at the first one
	// met) keeps its last state.
	States []LeafState
	// Err joins all evaluation errors. The wait can still be Met in mode any.
	Err error
	// ErrIndex is the first failed condition's index; -1 without Err.
	ErrIndex int
	// Errors holds each condition's failure at its index (nil on success).
	Errors []error
}

// Evaluate evaluates a wait's conditions. prior is their last states (nil,
// or shorter, at registration). In mode any it evaluates time conditions
// first and stops at the first condition met, so a passed time never costs
// a GitHub read; in mode all every condition is read, each time, because
// one that held may not hold now (a label removed).
func Evaluate(ctx context.Context, env Env, mode core.WaitMode, leaves []*reliantv1.WaitCondition, prior []LeafState) Result {
	states := make([]LeafState, len(leaves))
	for i := range leaves {
		if i < len(prior) {
			states[i] = prior[i]
		}
		states[i].Index = i
	}
	order := make([]int, 0, len(leaves))
	for i, l := range leaves {
		if l.GetTimeAt() != nil {
			order = append(order, i)
		}
	}
	for i, l := range leaves {
		if l.GetTimeAt() == nil {
			order = append(order, i)
		}
	}
	res := Result{States: states, ErrIndex: -1, Errors: make([]error, len(leaves))}
	remoteSkipped := false
	for _, i := range order {
		if env.LocalOnly && leaves[i].GetTimeAt() == nil {
			remoteSkipped = true
			continue
		}
		st, err := EvaluateLeaf(ctx, env, leaves[i], states[i])
		states[i] = st
		if err != nil {
			if res.Err == nil {
				res.ErrIndex = i
			}
			res.Errors[i] = err
			res.Err = errors.Join(res.Err, err)
		}
		if mode != core.WaitModeAll && st.Met && err == nil {
			res.Met = true
			return res
		}
	}
	if mode == core.WaitModeAll && len(leaves) > 0 {
		res.Met = res.Err == nil && !remoteSkipped
		for _, st := range states {
			res.Met = res.Met && st.Met
		}
	}
	return res
}

// EvaluateLeaf evaluates one condition from its last state. It succeeds
// whole or not at all: on an error the condition keeps its last result,
// ETags and memory, with the error recorded, so a 304 is never trusted for
// a check that did not finish.
func EvaluateLeaf(ctx context.Context, env Env, leaf *reliantv1.WaitCondition, prior LeafState) (LeafState, error) {
	next := prior
	next.CheckedAt = env.Now
	next.Evidence = maps.Clone(prior.Evidence)
	next.Memo = maps.Clone(prior.Memo)
	if next.Memo == nil {
		next.Memo = map[string]string{}
	}
	r := &reads{prior: prior.ETags, next: map[string]string{}}
	var err error
	switch k := leaf.GetKind().(type) {
	case *reliantv1.WaitCondition_TimeAt:
		err = evalTimeAt(env, k.TimeAt, &next)
	case *reliantv1.WaitCondition_GithubPullRequest:
		err = evalPull(ctx, env, r, k.GithubPullRequest, &next)
	case *reliantv1.WaitCondition_GithubPush:
		err = evalPush(ctx, env, r, k.GithubPush, &next)
	case *reliantv1.WaitCondition_GithubChecks:
		err = evalChecks(ctx, env, r, k.GithubChecks, &next)
	case *reliantv1.WaitCondition_GithubTagContains:
		err = evalTagContains(ctx, env, r, k.GithubTagContains, &next)
	case *reliantv1.WaitCondition_ReleaseContains:
		err = evalReleaseContains(ctx, env, r, k.ReleaseContains, &next)
	default:
		err = ErrInvalid
	}
	if err != nil {
		failed := prior
		// When counting started is not a read's result: keep it, so an
		// "any review" whose first read failed still counts from then.
		failed.Since = next.Since
		failed.CheckedAt = env.Now
		failed.LastError = err.Error()
		failed.Errors = prior.Errors + 1
		return failed, err
	}
	next.LastError = ""
	next.Errors = 0
	next.ETags = r.next
	if len(next.ETags) == 0 {
		next.ETags = nil
	}
	if len(next.Memo) == 0 {
		next.Memo = nil
	}
	return next, nil
}

// IsHard reports whether err is one no retry fixes: the owner cannot read
// the repository or pull request (it is gone, or their access is), the
// environment is not the org's, or the condition cannot be evaluated at
// all. A missing GitHub connection is not hard: the owner can reconnect;
// nor is a release whose commit is unknowable: the next one may not be.
func IsHard(err error) bool {
	return errors.Is(err, ErrNoAccess) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrInvalid) ||
		errors.Is(err, ErrEnvNotFound)
}

// reads hands out a condition's last ETags and collects the ones to keep.
type reads struct {
	prior, next map[string]string
}

func (r *reads) etag(key string) string { return r.prior[key] }

func (r *reads) keep(key string, m Meta) {
	if m.ETag != "" {
		r.next[key] = m.ETag
	}
}

func evalTimeAt(env Env, c *reliantv1.TimeAtCondition, st *LeafState) error {
	if c.GetAt() == nil {
		return ErrInvalid
	}
	at := c.GetAt().AsTime()
	st.Met = !env.Now.Before(at)
	st.Evidence = map[string]string{"at": formatTime(at)}
	return nil
}

// repoID parses a condition's stored repository id.
func repoID(s string) (int64, error) {
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrInvalid
	}
	return id, nil
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
