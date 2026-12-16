// Copyright (c) 2026 Reliant Labs

// Package scanner checks open waits (wait_for) and delivers the results of
// the ones decided: the worker's due scan over the waits table, a clone of
// recorddue's (design: wait_for §6.3). "Edge-triggered wakeups,
// level-triggered decisions": an event only makes a wait due now
// (waits.Consumer); every decision is a read of the conditions as the
// wait's owner (internal/waits/conditions), so a missed or replayed webhook
// changes when a wait resolves, never whether.
//
// Every interval a scan
//
//  1. claims the due open waits, FOR UPDATE SKIP LOCKED in one transaction,
//     so the workers' scans split them, a crashed scan's rows come due again,
//     and a nudge of a claimed row waits for the claim instead of being lost;
//  2. evaluates them, a few at a time, with identical GitHub reads of one
//     scan coalesced (Deps.WithScan: thirty waits on one pull request cost
//     one call);
//  3. resolves each decided one (met; at its deadline, after one last
//     evaluation, timed out; after repeated reads no retry can fix, failed)
//     by compare-and-set, or records its progress and next check: the
//     15-minute backstop for conditions GitHub sends events for, a backoff
//     for failing reads, the deadline at the latest (waits.Schedule);
//  4. pushes back, after the claim commits, every open wait of an owner
//     GitHub rate-limited, to the limit's reset;
//  5. delivers the resolved waits' results into their chats (Deliverer),
//     outside the claim, and reschedules a failed delivery with backoff. A
//     resolved wait is never lost and never resolved again.
//
// It starts nothing when nothing is due: one indexed query (waits_due_idx)
// and one over waits_undelivered.
//
// Built by hand by internal/app's NewWaitScanner, on the worker only.
//
//forge:provided
package scanner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mergequeue/ghport"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

const (
	// scanInterval is how often a worker scans.
	scanInterval = 15 * time.Second
	// BatchSize bounds the waits one scan checks, and the results it
	// delivers.
	BatchSize = 100
	// evalWorkers is how many waits one scan evaluates at once.
	evalWorkers = 8
	// evalTimeout bounds one wait's evaluation; running out of it is a
	// failed read, retried.
	evalTimeout = 30 * time.Second
	// evalBudget bounds a scan's evaluations, the time its claim holds the
	// rows. A wait not evaluated within it is left due for the next scan.
	evalBudget = 2 * time.Minute
	// deliverTimeout bounds one delivery.
	deliverTimeout = time.Minute
	// maxHardErrors is how many evaluations in a row a condition may fail
	// with an error no retry fixes (the repository or pull request is gone,
	// or its owner's access is) before the wait resolves failed: the agent
	// is told, rather than finding out at the deadline.
	maxHardErrors = 3
	// gaugeEvery is how many scans apart the open-waits gauge is counted.
	gaugeEvery = 4
)

var tracer = otel.Tracer("github.com/reliant-labs/reliant/internal/waits/scanner")

// Deps is what a scanner needs.
type Deps struct {
	// Store holds the waits.
	Store Store
	// GitHub is every condition's read, as the wait's owner.
	GitHub conditions.GitHubReader
	// Releases reads an environment's current release in the wait's org
	// (release.contains); nil in a deployment with no hosted control plane,
	// where such a condition fails as unsupported.
	// forge:optional-dep
	Releases conditions.ReleaseReader
	// Deliverer brings a resolved wait's result into its chat.
	Deliverer Deliverer
	// WithScan, when set, decorates the context of one scan's evaluations
	// so identical reads share one call (ghread.WithScan).
	// forge:optional-dep
	WithScan func(context.Context) context.Context
	// Scope, when set, decorates the context each scan runs in (membership
	// and org policy, as the inbox relay's): a delivery may start a run.
	// forge:optional-dep
	Scope func(context.Context) context.Context
	// Now is the clock of delivery retries; nil is time.Now. A scan's
	// checks run on the database's clock.
	// forge:optional-dep
	Now func() time.Time
	// Rand is the scheduling jitter's source, in [0, 1); nil is
	// math/rand/v2.
	// forge:optional-dep
	Rand func() float64
}

// Result is what one scan did.
type Result struct {
	// Checked is the due waits evaluated (or, rate-limited, rescheduled).
	Checked int
	// Resolved is the waits it decided.
	Resolved int
	// Delivered is the results it brought into their chats.
	Delivered int
	// DeliveryFailures is the deliveries that failed, each rescheduled.
	DeliveryFailures int
}

// scanner is the due scan. It is safe for one Run at a time; Scan may run
// concurrently with another scanner's.
//
//forge:contract
type scanner struct {
	// mu serializes Scan, which advances scans (the gauge's cadence).
	mu        sync.Mutex
	scans     int
	store     Store
	github    conditions.GitHubReader
	releases  conditions.ReleaseReader
	deliverer Deliverer
	withScan  func(context.Context) context.Context
	scope     func(context.Context) context.Context
	schedule  waits.Schedule
	now       func() time.Time
	rand      func() float64
	interval  time.Duration
}

// New builds a scanner. It schedules on waits.DefaultSchedule(), as
// registration does.
func New(deps Deps) Service {
	sched := waits.DefaultSchedule()
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &scanner{store: deps.Store, github: deps.GitHub, releases: deps.Releases, deliverer: deps.Deliverer, withScan: deps.WithScan,
		scope: deps.Scope, schedule: sched, now: now, rand: deps.Rand, interval: scanInterval}
}

// Run scans every interval until ctx ends. A failed scan is logged and the
// next one retries.
func (s *scanner) Run(ctx context.Context) error {
	if s.scope != nil {
		ctx = s.scope(ctx)
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		if _, err := s.Scan(ctx); err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "[waits] due scan failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Scan checks the waits due now, resolves the decided ones, pushes back the
// waits of owners GitHub rate-limited, and delivers the resolved waits'
// results. The error is a step that could not run (the claim, or listing
// the undelivered); one delivery's failure is rescheduled and counted in
// the Result, not returned.
func (s *scanner) Scan(ctx context.Context) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, span := tracer.Start(ctx, "waits.scan")
	defer span.End()

	var res Result
	limited := newOwnerLimits()
	claimErr := s.store.WithDueWaits(ctx, BatchSize, func(ctx context.Context, now time.Time, due []*core.Wait) error {
		checks := s.evaluate(ctx, now, due, limited)
		for _, c := range checks {
			resolved, err := s.settle(ctx, now, c)
			if err != nil {
				return fmt.Errorf("settle wait %s: %w", c.wait.ID, err)
			}
			if !c.skipped {
				res.Checked++
			}
			if resolved {
				res.Resolved++
			}
		}
		return nil
	})
	if claimErr != nil {
		// Rolled back: nothing it resolved stands, and every claimed wait is
		// due again.
		res.Checked, res.Resolved = 0, 0
	}
	s.deferLimitedOwners(ctx, limited)
	delivered, failures, deliverErr := s.deliver(ctx)
	res.Delivered, res.DeliveryFailures = delivered, failures
	s.scans++
	if s.scans%gaugeEvery == 1 {
		s.countOpen(ctx)
	}
	span.SetAttributes(attribute.Int("waits.checked", res.Checked), attribute.Int("waits.resolved", res.Resolved),
		attribute.Int("waits.delivered", res.Delivered))
	err := errors.Join(claimErr, deliverErr)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "scan failed")
	}
	return res, err
}

// check is one claimed wait's evaluation, decided on by settle.
type check struct {
	wait   *core.Wait
	leaves []*reliantv1.WaitCondition
	result conditions.Result
	// skipped: not evaluated before the scan's budget ran out; left due.
	skipped bool
	// limitedUntil: not evaluated, its owner rate-limited until then.
	limitedUntil time.Time
	// unreadable: its stored conditions cannot be read.
	unreadable error
}

// evaluate evaluates the claimed waits, evalWorkers at a time, the reads of
// one scan coalesced. It writes nothing.
func (s *scanner) evaluate(ctx context.Context, now time.Time, due []*core.Wait, limited *ownerLimits) []*check {
	budget, cancel := context.WithTimeout(ctx, evalBudget)
	defer cancel()
	if s.withScan != nil {
		budget = s.withScan(budget)
	}
	checks := make([]*check, len(due))
	sem := make(chan struct{}, evalWorkers)
	var wg sync.WaitGroup
	for i, w := range due {
		checks[i] = &check{wait: w}
		wg.Add(1)
		go func(c *check) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			s.evaluateOne(budget, now, c, limited)
		}(checks[i])
	}
	wg.Wait()
	return checks
}

func (s *scanner) evaluateOne(budget context.Context, now time.Time, c *check, limited *ownerLimits) {
	w := c.wait
	leaves, err := conditions.UnmarshalConditions(w.Conditions)
	var states []conditions.LeafState
	if err == nil {
		states, err = conditions.UnmarshalStates(w.LeafState, len(leaves))
	}
	if err != nil {
		c.unreadable = err
		return
	}
	c.leaves = leaves
	if budget.Err() != nil {
		c.skipped = true
		return
	}
	if until, ok := limited.until(w.UserID, now); ok {
		c.limitedUntil = until
		c.result = conditions.Result{States: states, ErrIndex: -1}
		return
	}
	ctx, span := tracer.Start(budget, "waits.evaluate", trace.WithAttributes(
		attribute.String("wait.id", w.ID), attribute.String("chat.id", w.ChatID),
		attribute.StringSlice("wait.kinds", kindsOf(leaves)), attribute.String("wait.mode", string(w.Mode))))
	defer span.End()
	ctx, cancel := context.WithTimeout(ctx, evalTimeout)
	defer cancel()
	c.result = conditions.Evaluate(ctx, conditions.Env{Reader: s.github, Owner: w.UserID, Now: now,
		OrgID: w.OrgID, Releases: s.releases}, w.Mode, leaves, states)
	if budget.Err() != nil && !c.result.Met {
		// Cut off by the scan's budget, not decided: the next scan takes it.
		c.skipped = true
		return
	}
	var rl *ghport.RateLimitError
	if errors.As(c.result.Err, &rl) {
		limited.record(w.UserID, rl.Reset)
	}
	span.SetAttributes(attribute.Bool("wait.met", c.result.Met))
	if c.result.Err != nil {
		span.SetAttributes(attribute.String("wait.error", c.result.Err.Error()))
	}
}

// settle writes one evaluation in the claim's transaction: resolves the
// wait, or records its progress and next check. It reports whether it
// resolved it.
func (s *scanner) settle(ctx context.Context, now time.Time, c *check) (bool, error) {
	w := c.wait
	if c.skipped {
		return false, nil
	}
	if c.unreadable != nil {
		return s.resolve(ctx, now, c, core.WaitOutcomeFailed, failureDetail("its stored conditions cannot be read: "+c.unreadable.Error()), waits.SourcePoll)
	}
	states := c.result.States
	stateJSON, err := conditions.MarshalStates(states)
	if err != nil {
		return false, err
	}
	record := core.WaitCheck{LeafState: stateJSON, NextCheckAt: now}
	if c.result.Err != nil {
		record.LastError = c.result.Err.Error()
		record.Degraded = conditions.DegradedReason(c.result.Err)
	} else if !c.limitedUntil.IsZero() {
		// Not read: keep what the last read recorded.
		record.LastError, record.Degraded = w.LastError, w.Degraded
	}

	switch {
	case c.result.Met:
		return s.recordAndResolve(ctx, now, c, record, core.WaitOutcomeMet, metDetail(states), s.metSource(c))
	case !now.Before(w.Deadline):
		// The deadline: the evaluation above was its last chance.
		return s.recordAndResolve(ctx, now, c, record, core.WaitOutcomeTimedOut, metDetail(states), waits.SourceTime)
	case c.result.Err != nil && conditions.IsHard(c.result.Err) && hardErrors(states, c.result.ErrIndex) >= maxHardErrors:
		return s.recordAndResolve(ctx, now, c, record, core.WaitOutcomeFailed,
			failureDetail(fmt.Sprintf("conditions[%d] (%s) could not be read %d times in a row: %s",
				c.result.ErrIndex, waits.KindOf(c.leaves[c.result.ErrIndex]), maxHardErrors, c.result.Err.Error())),
			waits.SourcePoll)
	}

	plan := waits.CheckPlan{Now: now, Deadline: w.Deadline, Conditions: c.leaves, States: states, Rand: s.rand}
	if !c.limitedUntil.IsZero() {
		plan.NotBefore = c.limitedUntil
	}
	var rl *ghport.RateLimitError
	if errors.As(c.result.Err, &rl) {
		plan.NotBefore = rl.Reset
	}
	record.NextCheckAt = s.schedule.NextCheck(plan)
	_, err = s.store.RecordWaitCheck(ctx, w.ID, record)
	return false, err
}

// recordAndResolve records the deciding check, so the wait keeps its last
// evidence, then resolves it by compare-and-set. A wait no longer open (a
// cancel won) is left as it is.
func (s *scanner) recordAndResolve(ctx context.Context, now time.Time, c *check, record core.WaitCheck, outcome core.WaitOutcome, detail json.RawMessage, source string) (bool, error) {
	if ok, err := s.store.RecordWaitCheck(ctx, c.wait.ID, record); err != nil || !ok {
		return false, err
	}
	return s.resolve(ctx, now, c, outcome, detail, source)
}

func (s *scanner) resolve(ctx context.Context, now time.Time, c *check, outcome core.WaitOutcome, detail json.RawMessage, source string) (bool, error) {
	resolved, err := s.store.ResolveWait(ctx, c.wait.ID, outcome, detail)
	if err != nil || resolved == nil {
		return false, err
	}
	observability.WaitsResolved.WithLabelValues(string(outcome), source).Inc()
	if outcome == core.WaitOutcomeMet {
		if at, ok := becameTrueAt(c.result.States, now); ok {
			observability.WaitDetectLatency.WithLabelValues(source).Observe(now.Sub(at).Seconds())
		}
	}
	logging.InfoContext(ctx, "[waits] Resolved a wait", "waitID", c.wait.ID, "chatID", c.wait.ChatID,
		"outcome", string(outcome), "source", source)
	return true, nil
}

// metSource is what decided a met wait: a time condition, an event's
// nudge, or a scheduled poll. A nudge is told from a poll by how soon after
// the last check it came: a poll of a condition GitHub sends events for is
// never sooner than the backstop less its jitter, unless reads were
// failing. Approximate by design: the row does not record nudges.
func (s *scanner) metSource(c *check) string {
	byTime := true
	for _, st := range c.result.States {
		if st.Met && c.leaves[st.Index].GetReleaseContains() != nil {
			// Poll-only: no event brings its check forward.
			return waits.SourcePoll
		}
		if st.Met && c.leaves[st.Index].GetTimeAt() == nil {
			byTime = false
		}
		if st.Errors > 0 {
			return waits.SourcePoll
		}
	}
	if byTime {
		return waits.SourceTime
	}
	w := c.wait
	last := w.CreatedAt
	if w.LastCheckedAt != nil {
		last = *w.LastCheckedAt
	}
	floor := time.Duration(float64(s.schedule.Backstop) * (1 - s.schedule.Jitter))
	if w.NextCheckAt != nil && w.NextCheckAt.Sub(last) < floor && w.NextCheckAt.Before(w.Deadline) {
		return waits.SourceEvent
	}
	return waits.SourcePoll
}

// deferLimitedOwners pushes back every open wait of each owner GitHub
// rate-limited this scan to the limit's reset. Outside the claim, skipping
// the rows other scans hold, so two scans never wait on each other's rows.
func (s *scanner) deferLimitedOwners(ctx context.Context, limited *ownerLimits) {
	for owner, reset := range limited.all() {
		observability.WaitRateLimited.WithLabelValues().Inc()
		n, err := s.store.DeferOwnerWaits(ctx, owner, reset)
		if err != nil {
			logging.WarnContext(ctx, "[waits] Could not push back a rate-limited owner's waits", "userID", owner, "error", err)
			continue
		}
		logging.InfoContext(ctx, "[waits] GitHub rate-limited a wait owner; pushed back their waits",
			"userID", owner, "until", reset, "waits", n)
	}
}

// deliver brings the resolved waits' results into their chats, and
// reschedules each failed delivery with backoff.
func (s *scanner) deliver(ctx context.Context) (delivered, failures int, err error) {
	if s.deliverer == nil {
		return 0, 0, nil
	}
	due, err := s.store.ListUndeliveredWaits(ctx, BatchSize)
	if err != nil {
		return 0, 0, fmt.Errorf("list undelivered waits: %w", err)
	}
	for _, w := range due {
		if ctx.Err() != nil {
			return delivered, failures, nil
		}
		ok, derr := s.deliverOne(ctx, w)
		switch {
		case derr != nil:
			failures++
		case ok:
			delivered++
		}
	}
	return delivered, failures, nil
}

func (s *scanner) deliverOne(ctx context.Context, w *core.Wait) (bool, error) {
	ctx, span := tracer.Start(ctx, "waits.deliver", trace.WithAttributes(
		attribute.String("wait.id", w.ID), attribute.String("chat.id", w.ChatID),
		attribute.String("wait.outcome", string(w.Outcome)), attribute.Int("wait.deliver_attempts", w.DeliverAttempts)))
	defer span.End()
	dctx, cancel := context.WithTimeout(ctx, deliverTimeout)
	ok, err := s.deliverer.DeliverWaitResult(dctx, w.ID)
	cancel()
	if err == nil {
		if ok && w.ResolvedAt != nil {
			observability.WaitDeliverLatency.WithLabelValues(string(w.Outcome)).Observe(s.now().Sub(*w.ResolvedAt).Seconds())
		}
		return ok, nil
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, "delivery failed")
	if ctx.Err() != nil {
		return false, err
	}
	observability.WaitDeliveryRetries.WithLabelValues().Inc()
	retryAt := s.schedule.DeliveryRetryAt(s.now(), w.DeliverAttempts+1, s.rand)
	if _, derr := s.store.DeferWaitDelivery(ctx, w.ID, retryAt, err.Error()); derr != nil {
		logging.WarnContext(ctx, "[waits] Could not reschedule a failed delivery; it is retried next scan",
			"waitID", w.ID, "chatID", w.ChatID, "error", derr)
	}
	logging.WarnContext(ctx, "[waits] Could not deliver a wait's result; will retry",
		"waitID", w.ID, "chatID", w.ChatID, "attempt", w.DeliverAttempts+1, "retryAt", retryAt, "error", err)
	return false, err
}

// countOpen sets the open-waits gauge per kind.
func (s *scanner) countOpen(ctx context.Context) {
	counts, err := s.store.CountOpenWaitsByKind(ctx)
	if err != nil {
		if ctx.Err() == nil {
			logging.WarnContext(ctx, "[waits] Could not count the open waits", "error", err)
		}
		return
	}
	byKind := map[string]int{}
	for field, n := range counts {
		byKind[waits.KindOfField(field)] += n
	}
	for _, k := range waits.Kinds() {
		observability.WaitsOpen.WithLabelValues(k).Set(float64(byKind[k]))
	}
}

// metDetail is a resolved wait's outcome_detail: the conditions met, with
// their evidence (all of them in mode all; on a timeout, the ones that were).
func metDetail(states []conditions.LeafState) json.RawMessage {
	type met struct {
		Index    int               `json:"index"`
		Evidence map[string]string `json:"evidence,omitempty"`
	}
	out := struct {
		Met []met `json:"met"`
	}{Met: []met{}}
	for _, st := range states {
		if st.Met {
			out.Met = append(out.Met, met{Index: st.Index, Evidence: st.Evidence})
		}
	}
	raw, _ := json.Marshal(out)
	return raw
}

// failureDetail is a failed wait's outcome_detail.
func failureDetail(reason string) json.RawMessage {
	raw, _ := json.Marshal(struct {
		Reason string `json:"reason"`
		Met    []any  `json:"met"`
	}{Reason: reason, Met: []any{}})
	return raw
}

// hardErrors is how many evaluations in a row condition i has failed.
func hardErrors(states []conditions.LeafState, i int) int {
	if i < 0 || i >= len(states) {
		return 0
	}
	return states[i].Errors
}

// becameTrueAt is when the met conditions became true, as their evidence
// dates it (a merge, a close, a review, a time); false when none does.
func becameTrueAt(states []conditions.LeafState, now time.Time) (time.Time, bool) {
	var latest time.Time
	for _, st := range states {
		if !st.Met {
			continue
		}
		for _, key := range []string{"merged_at", "closed_at", "submitted_at", "at"} {
			t, err := time.Parse(time.RFC3339, st.Evidence[key])
			if err == nil && !t.After(now) && t.After(latest) {
				latest = t
			}
		}
	}
	return latest, !latest.IsZero()
}

func kindsOf(leaves []*reliantv1.WaitCondition) []string {
	out := make([]string, len(leaves))
	for i, l := range leaves {
		out[i] = waits.KindOf(l)
	}
	return out
}

// ownerLimits is the owners GitHub rate-limited this scan, and until when.
type ownerLimits struct {
	mu     sync.Mutex
	resets map[string]time.Time
}

func newOwnerLimits() *ownerLimits { return &ownerLimits{resets: map[string]time.Time{}} }

func (l *ownerLimits) record(owner string, reset time.Time) {
	if reset.IsZero() {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if reset.After(l.resets[owner]) {
		l.resets[owner] = reset
	}
}

// until is owner's limit, when it is still in force at now.
func (l *ownerLimits) until(owner string, now time.Time) (time.Time, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t, ok := l.resets[owner]
	return t, ok && t.After(now)
}

func (l *ownerLimits) all() map[string]time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make(map[string]time.Time, len(l.resets))
	for k, v := range l.resets {
		out[k] = v
	}
	return out
}
