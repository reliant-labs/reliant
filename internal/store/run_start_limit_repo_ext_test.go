package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const limitInFlight = 2 * time.Minute

// limitT0 is the fixtures' clock: data, not the wall clock.
var limitT0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// roomy leaves every limit out of the way but the one a test sets.
var roomy = store.RunStartLimits{KeyStartsPerMinute: 1000, KeyMaxActiveRuns: 1000, OrgStartsPerMinute: 1000, OrgMaxActiveRuns: 1000}

type admitter struct {
	t   *testing.T
	env *storetest.Env
	n   int
}

func (a *admitter) admit(org, token string, now time.Time, limits store.RunStartLimits) (string, store.RunStartAdmission) {
	a.t.Helper()
	a.n++
	id := fmt.Sprintf("adm-%d", a.n)
	got, err := store.AdmitRunStart(context.Background(), a.env.ORM, store.RunStartAdmitArgs{
		ID: id, OrgID: org, TokenID: token, Now: now, InFlight: limitInFlight, Defaults: limits,
	})
	if err != nil {
		a.t.Fatalf("AdmitRunStart: %v", err)
	}
	return id, got
}

func (a *admitter) mustAdmit(org, token string, now time.Time, limits store.RunStartLimits) string {
	a.t.Helper()
	id, got := a.admit(org, token, now, limits)
	if !got.Admitted {
		a.t.Fatalf("admit %s/%s at %s refused: %+v", org, token, now, got)
	}
	return id
}

func (a *admitter) mustRefuse(org, token string, now time.Time, limits store.RunStartLimits, want store.RunStartLimit) store.RunStartAdmission {
	a.t.Helper()
	_, got := a.admit(org, token, now, limits)
	if got.Admitted || got.Exceeded != want {
		a.t.Fatalf("admit %s/%s at %s = %+v, want refused by %s", org, token, now, got, want)
	}
	return got
}

// seedLimitRun is a workflow in state, bound to the admission id.
func seedLimitRun(t *testing.T, env *storetest.Env, admissionID, runID string, state reliantv1.WorkflowState) {
	t.Helper()
	chatID := "chat-" + runID
	newLimitChat(t, env, chatID)
	if _, err := env.SQL.ExecContext(context.Background(), `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
VALUES ($1, $2, 'wf', $1, NOW(), $3, 0)`, runID, chatID, int32(state)); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}
	if err := store.BindRunStart(context.Background(), env.ORM, admissionID, runID); err != nil {
		t.Fatalf("BindRunStart: %v", err)
	}
}

func setRunState(t *testing.T, env *storetest.Env, runID string, state reliantv1.WorkflowState) {
	t.Helper()
	if _, err := env.SQL.ExecContext(context.Background(), `UPDATE workflows SET state = $2 WHERE id = $1`, runID, int32(state)); err != nil {
		t.Fatalf("set workflow state: %v", err)
	}
}

// newLimitChat is a committed chat a seeded workflow belongs to.
func newLimitChat(t *testing.T, env *storetest.Env, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.CreateChat(context.Background(), env.ORM, &store.Chat{
		ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("seed chat %s: %v", id, err)
	}
}

func TestAdmitRunStart_KeyStartRate(t *testing.T) {
	t.Parallel()
	a := &admitter{t: t, env: storetest.New(t)}
	limits := roomy
	limits.KeyStartsPerMinute = 3

	for i := range 3 {
		a.mustAdmit("org-a", "key-1", limitT0.Add(time.Duration(i)*10*time.Second), limits)
	}
	// The fourth inside the minute is refused, until the first leaves it.
	got := a.mustRefuse("org-a", "key-1", limitT0.Add(30*time.Second), limits, store.RunStartLimitKeyRate)
	if got.Limit != 3 {
		t.Fatalf("Limit = %d, want 3", got.Limit)
	}
	if want := limitT0.Add(store.RunStartWindow); !got.RetryAt.Equal(want) {
		t.Fatalf("RetryAt = %s, want %s (the oldest start leaving the window)", got.RetryAt, want)
	}
	// Another key of the same org has its own budget.
	a.mustAdmit("org-a", "key-2", limitT0.Add(30*time.Second), limits)
	// Once the oldest start is a minute old, one more fits.
	a.mustAdmit("org-a", "key-1", limitT0.Add(store.RunStartWindow+time.Second), limits)
}

func TestAdmitRunStart_OrgStartRateIsSharedByItsKeys(t *testing.T) {
	t.Parallel()
	a := &admitter{t: t, env: storetest.New(t)}
	limits := roomy
	limits.OrgStartsPerMinute = 2

	a.mustAdmit("org-a", "key-1", limitT0, limits)
	a.mustAdmit("org-a", "key-2", limitT0.Add(time.Second), limits)
	a.mustRefuse("org-a", "key-3", limitT0.Add(2*time.Second), limits, store.RunStartLimitOrgRate)
	// Another org is untouched.
	a.mustAdmit("org-b", "key-4", limitT0.Add(2*time.Second), limits)
}

func TestAdmitRunStart_ActiveRunsCountUntilTheRunStops(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	a := &admitter{t: t, env: env}
	limits := roomy
	limits.KeyMaxActiveRuns = 2

	first := a.mustAdmit("org-a", "key-1", limitT0, limits)
	seedLimitRun(t, env, first, "run-1", reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE)
	second := a.mustAdmit("org-a", "key-1", limitT0.Add(time.Second), limits)
	seedLimitRun(t, env, second, "run-2", reliantv1.WorkflowState_WORKFLOW_STATE_PENDING)

	// Well past the start-rate window, both runs are still live.
	later := limitT0.Add(10 * time.Minute)
	got := a.mustRefuse("org-a", "key-1", later, limits, store.RunStartLimitKeyActive)
	if !got.RetryAt.IsZero() {
		t.Fatalf("RetryAt = %s, want zero for an active-run limit", got.RetryAt)
	}
	// Another key of the org is not held by this key's runs.
	a.mustAdmit("org-a", "key-2", later, limits)

	setRunState(t, env, "run-1", reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED)
	a.mustAdmit("org-a", "key-1", later.Add(time.Second), limits)
}

func TestAdmitRunStart_OrgActiveRunsAreSharedByItsKeys(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	a := &admitter{t: t, env: env}
	limits := roomy
	limits.OrgMaxActiveRuns = 2

	seedLimitRun(t, env, a.mustAdmit("org-a", "key-1", limitT0, limits), "run-1", reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE)
	seedLimitRun(t, env, a.mustAdmit("org-a", "key-2", limitT0, limits), "run-2", reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE)
	a.mustRefuse("org-a", "key-3", limitT0.Add(5*time.Minute), limits, store.RunStartLimitOrgActive)
	a.mustAdmit("org-b", "key-4", limitT0.Add(5*time.Minute), limits)
}

// An admitted start that has not bound its run holds a slot while it is in
// flight, and gives it up after InFlight (its replica died mid-start).
func TestAdmitRunStart_AnUnboundStartCountsWhileInFlight(t *testing.T) {
	t.Parallel()
	a := &admitter{t: t, env: storetest.New(t)}
	limits := roomy
	limits.KeyMaxActiveRuns = 1

	a.mustAdmit("org-a", "key-1", limitT0, limits)
	a.mustRefuse("org-a", "key-1", limitT0.Add(time.Minute), limits, store.RunStartLimitKeyActive)
	a.mustAdmit("org-a", "key-1", limitT0.Add(limitInFlight+time.Second), limits)
}

func TestReleaseRunStart_GivesTheSlotBack(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	a := &admitter{t: t, env: env}
	limits := roomy
	limits.KeyStartsPerMinute = 1

	id := a.mustAdmit("org-a", "key-1", limitT0, limits)
	a.mustRefuse("org-a", "key-1", limitT0.Add(time.Second), limits, store.RunStartLimitKeyRate)
	if err := store.ReleaseRunStart(context.Background(), env.ORM, id); err != nil {
		t.Fatalf("ReleaseRunStart: %v", err)
	}
	a.mustAdmit("org-a", "key-1", limitT0.Add(2*time.Second), limits)
}

func TestAdmitRunStart_OrgOverrideWins(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	a := &admitter{t: t, env: env}
	limits := roomy
	limits.KeyStartsPerMinute = 1
	two := 2
	if err := store.SetOrgRunLimits(context.Background(), env.ORM, "org-big", store.OrgRunLimits{KeyStartsPerMinute: &two}); err != nil {
		t.Fatalf("SetOrgRunLimits: %v", err)
	}

	a.mustAdmit("org-big", "key-1", limitT0, limits)
	a.mustAdmit("org-big", "key-1", limitT0.Add(time.Second), limits)
	got := a.mustRefuse("org-big", "key-1", limitT0.Add(2*time.Second), limits, store.RunStartLimitKeyRate)
	if got.Limit != 2 {
		t.Fatalf("Limit = %d, want the override 2", got.Limit)
	}
	// An org with no row keeps the default.
	a.mustAdmit("org-small", "key-2", limitT0, limits)
	a.mustRefuse("org-small", "key-2", limitT0.Add(time.Second), limits, store.RunStartLimitKeyRate)

	// Clearing the override restores the default.
	if err := store.SetOrgRunLimits(context.Background(), env.ORM, "org-big", store.OrgRunLimits{}); err != nil {
		t.Fatalf("SetOrgRunLimits: %v", err)
	}
	got = a.mustRefuse("org-big", "key-1", limitT0.Add(3*time.Second), limits, store.RunStartLimitKeyRate)
	if got.Limit != 1 {
		t.Fatalf("Limit = %d, want the default 1", got.Limit)
	}
}

// A key with no org is limited per key only.
func TestAdmitRunStart_KeyWithoutOrg(t *testing.T) {
	t.Parallel()
	a := &admitter{t: t, env: storetest.New(t)}
	limits := roomy
	limits.KeyStartsPerMinute = 1
	limits.OrgStartsPerMinute = 1

	a.mustAdmit("", "key-1", limitT0, limits)
	a.mustAdmit("", "key-2", limitT0, limits)
	a.mustRefuse("", "key-1", limitT0.Add(time.Second), limits, store.RunStartLimitKeyRate)
}

// Admissions of one org racing from several replicas never overshoot: the
// org's advisory lock serializes the count and the write.
func TestAdmitRunStart_ConcurrentAdmissionsHoldTheLimit(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	limits := roomy
	limits.OrgStartsPerMinute = 5

	const callers = 20
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		admitted int
	)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := store.AdmitRunStart(context.Background(), env.ORM, store.RunStartAdmitArgs{
				ID: fmt.Sprintf("race-%d", i), OrgID: "org-a", TokenID: fmt.Sprintf("key-%d", i%4),
				Now: limitT0, InFlight: limitInFlight, Defaults: limits,
			})
			if err != nil {
				t.Errorf("AdmitRunStart: %v", err)
				return
			}
			if got.Admitted {
				mu.Lock()
				admitted++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if admitted != 5 {
		t.Fatalf("admitted %d of %d racing starts, want exactly the limit 5", admitted, callers)
	}
}

// An admission prunes its org's rows that count towards no limit, and keeps
// the ones that still do.
func TestAdmitRunStart_PrunesDeadRows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	a := &admitter{t: t, env: env}

	live := a.mustAdmit("org-a", "key-1", limitT0, roomy)
	seedLimitRun(t, env, live, "run-live", reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE)
	done := a.mustAdmit("org-a", "key-1", limitT0, roomy)
	seedLimitRun(t, env, done, "run-done", reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED)
	a.mustAdmit("org-a", "key-1", limitT0, roomy) // unbound, never completes

	latest := a.mustAdmit("org-a", "key-1", limitT0.Add(time.Hour), roomy)

	rows, err := env.SQL.QueryContext(context.Background(), `SELECT id FROM service_account_run_starts ORDER BY id`)
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan: %v", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list rows: %v", err)
	}
	want := []string{live, latest}
	if fmt.Sprint(ids) != fmt.Sprint(want) {
		t.Fatalf("rows = %v, want %v (the live run's and the newest)", ids, want)
	}
}
