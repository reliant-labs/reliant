package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The service_account_run_starts and org_run_limits tables: the run-start
// limits of service-account keys (dev-docs/design/reliant-engine.md §8.3).
// internal/runlimit owns the rules (who is limited, the defaults, the error a
// refusal becomes); AdmitRunStart is the decision, because it must count and
// write under one lock to hold across API replicas.

// RunStartLimit names one of the four run-start limits.
type RunStartLimit string

const (
	// RunStartLimitKeyRate: runs one key may start per window.
	RunStartLimitKeyRate RunStartLimit = "key_start_rate"
	// RunStartLimitOrgRate: runs an org's keys together may start per window.
	RunStartLimitOrgRate RunStartLimit = "org_start_rate"
	// RunStartLimitKeyActive: runs one key may have pending or active.
	RunStartLimitKeyActive RunStartLimit = "key_active_runs"
	// RunStartLimitOrgActive: runs an org's keys together may have pending
	// or active.
	RunStartLimitOrgActive RunStartLimit = "org_active_runs"
)

// RunStartWindow is the window a start rate counts starts in: the "per
// minute" of every *StartsPerMinute.
const RunStartWindow = time.Minute

// RunStartLimits is the value of each limit. Every field must be positive.
type RunStartLimits struct {
	KeyStartsPerMinute int
	KeyMaxActiveRuns   int
	OrgStartsPerMinute int
	OrgMaxActiveRuns   int
}

// OrgRunLimits is an org's row of org_run_limits: a nil field keeps that
// limit's default.
type OrgRunLimits struct {
	KeyStartsPerMinute *int
	KeyMaxActiveRuns   *int
	OrgStartsPerMinute *int
	OrgMaxActiveRuns   *int
}

// Apply returns defaults with o's overrides in place.
func (o OrgRunLimits) Apply(defaults RunStartLimits) RunStartLimits {
	pick := func(override *int, def int) int {
		if override != nil && *override > 0 {
			return *override
		}
		return def
	}
	return RunStartLimits{
		KeyStartsPerMinute: pick(o.KeyStartsPerMinute, defaults.KeyStartsPerMinute),
		KeyMaxActiveRuns:   pick(o.KeyMaxActiveRuns, defaults.KeyMaxActiveRuns),
		OrgStartsPerMinute: pick(o.OrgStartsPerMinute, defaults.OrgStartsPerMinute),
		OrgMaxActiveRuns:   pick(o.OrgMaxActiveRuns, defaults.OrgMaxActiveRuns),
	}
}

// RunStartAdmitArgs is one run start a service-account key asks to make.
type RunStartAdmitArgs struct {
	// ID names the admission's row when it is admitted.
	ID string
	// OrgID is the key's org; "" applies only the per-key limits.
	OrgID string
	// TokenID is the key.
	TokenID string
	// Now is the caller's clock; RunStartWindow and InFlight are measured
	// from it.
	Now time.Time
	// InFlight is how long an admitted start that has not bound its run
	// counts as an active run.
	InFlight time.Duration
	// Defaults are the deployment's limits; the org's org_run_limits row
	// overrides them.
	Defaults RunStartLimits
}

// RunStartAdmission is what AdmitRunStart decided.
type RunStartAdmission struct {
	// Admitted reports that the start may proceed; its row is written.
	Admitted bool
	// Exceeded is the limit that refused it (not Admitted only).
	Exceeded RunStartLimit
	// Limit is that limit's value.
	Limit int
	// RetryAt is when a rate limit next admits a start: the moment the
	// oldest start it must forget leaves the window. Zero for an active-run
	// limit, which frees a slot when a run ends.
	RetryAt time.Time
}

// pruneRunStartsBatch bounds how many of an org's dead rows one admission
// deletes.
const pruneRunStartsBatch = 100

// liveRunStates are the workflow states an admitted run counts as active in.
var liveRunStates = []int32{
	int32(reliantv1.WorkflowState_WORKFLOW_STATE_PENDING),
	int32(reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE),
}

// AdmitRunStart decides whether a service-account key may start one more run,
// in one READ COMMITTED transaction (it opens one, or joins the one ctx
// carries):
//
//  1. Take the transaction-scoped advisory lock of the key's org (of the key,
//     when it has no org), so every API replica's admissions for one org
//     count and write one at a time.
//  2. Read the org's overrides and apply them to a.Defaults.
//  3. Check, in order, the key's start rate, the org's, the key's active
//     runs, the org's. The first one already at its limit refuses the start.
//  4. Otherwise write the admission's row (run_id NULL), and prune the org's
//     rows that count towards no limit any more.
//
// A row counts towards a start rate while its created_at is within
// RunStartWindow of Now, and towards an active-run limit while its run's
// workflow is pending (and has not failed to start) or active, or, unbound,
// while its start is within InFlight of Now.
func AdmitRunStart(ctx context.Context, db orm.Context, a RunStartAdmitArgs) (RunStartAdmission, error) {
	if a.ID == "" || a.TokenID == "" || a.InFlight <= 0 {
		return RunStartAdmission{}, errors.New("admit run start: id, token and in-flight are required")
	}
	now := a.Now.UTC()
	windowStart := now.Add(-RunStartWindow)
	inFlightStart := now.Add(-a.InFlight)
	var out RunStartAdmission
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		lockKey := "service-account-run-starts:token:" + a.TokenID
		if a.OrgID != "" {
			lockKey = "service-account-run-starts:org:" + a.OrgID
		}
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return fmt.Errorf("lock run starts: %w", err)
		}

		limits := a.Defaults
		if a.OrgID != "" {
			o, err := GetOrgRunLimits(ctx, db, a.OrgID)
			if err != nil {
				return err
			}
			limits = o.Apply(a.Defaults)
		}

		type check struct {
			limit RunStartLimit
			value int
			col   string
			id    string
			rate  bool
		}
		checks := []check{
			{RunStartLimitKeyRate, limits.KeyStartsPerMinute, "token_id", a.TokenID, true},
			{RunStartLimitOrgRate, limits.OrgStartsPerMinute, "org_id", a.OrgID, true},
			{RunStartLimitKeyActive, limits.KeyMaxActiveRuns, "token_id", a.TokenID, false},
			{RunStartLimitOrgActive, limits.OrgMaxActiveRuns, "org_id", a.OrgID, false},
		}
		for _, c := range checks {
			if c.id == "" || c.value <= 0 {
				continue
			}
			if c.rate {
				retryAt, over, err := runStartRateExceeded(ctx, db, c.col, c.id, windowStart, c.value)
				if err != nil {
					return err
				}
				if over {
					out = RunStartAdmission{Exceeded: c.limit, Limit: c.value, RetryAt: retryAt}
					return nil
				}
				continue
			}
			active, err := countActiveRunStarts(ctx, db, c.col, c.id, inFlightStart)
			if err != nil {
				return err
			}
			if active >= c.value {
				out = RunStartAdmission{Exceeded: c.limit, Limit: c.value}
				return nil
			}
		}

		if _, err := db.Exec(ctx, `INSERT INTO service_account_run_starts (id, org_id, token_id, created_at)
VALUES ($1, NULLIF($2, ''), $3, $4)`, a.ID, a.OrgID, a.TokenID, now); err != nil {
			return fmt.Errorf("insert run start: %w", err)
		}
		if err := pruneRunStarts(ctx, db, a, windowStart, inFlightStart); err != nil {
			return err
		}
		out = RunStartAdmission{Admitted: true}
		return nil
	})
	if err != nil {
		return RunStartAdmission{}, err
	}
	return out, nil
}

// runStartRateExceeded reports whether the rows of col = id within the window
// already number limit or more, and if so when enough of them leave it for
// one more start.
func runStartRateExceeded(ctx context.Context, db orm.Context, col, id string, windowStart time.Time, limit int) (time.Time, bool, error) {
	// col is one of two constants (AdmitRunStart's checks), never input.
	var n int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM service_account_run_starts
WHERE `+col+` = $1 AND created_at > $2`, id, windowStart).Scan(&n); err != nil {
		return time.Time{}, false, fmt.Errorf("count run starts: %w", err)
	}
	if n < limit {
		return time.Time{}, false, nil
	}
	// One more start fits once the (n-limit+1) oldest have left the window:
	// the newest of them, at offset n-limit, is the one to wait for.
	var at time.Time
	if err := db.QueryRow(ctx, `SELECT created_at FROM service_account_run_starts
WHERE `+col+` = $1 AND created_at > $2
ORDER BY created_at OFFSET $3 LIMIT 1`, id, windowStart, n-limit).Scan(&at); err != nil {
		return time.Time{}, false, fmt.Errorf("read run starts: %w", err)
	}
	return at.Add(RunStartWindow).UTC(), true, nil
}

// countActiveRunStarts counts the distinct runs of col = id that are still
// active: bound to a workflow that is pending (and has not failed to start)
// or active, or unbound and admitted after inFlightStart.
func countActiveRunStarts(ctx context.Context, db orm.Context, col, id string, inFlightStart time.Time) (int, error) {
	var n int
	// col is one of two constants (AdmitRunStart's checks), never input.
	if err := db.QueryRow(ctx, `SELECT count(DISTINCT COALESCE(s.run_id, s.id))
FROM service_account_run_starts s
LEFT JOIN workflows w ON w.id = s.run_id
WHERE s.`+col+` = $1 AND (
    (s.run_id IS NULL AND s.created_at > $2)
    OR (w.state = $3 AND w.start_failed_at IS NULL)
    OR w.state = $4)`, id, inFlightStart, liveRunStates[0], liveRunStates[1]).Scan(&n); err != nil {
		return 0, fmt.Errorf("count active run starts: %w", err)
	}
	return n, nil
}

// pruneRunStarts deletes up to pruneRunStartsBatch rows of a's org (of a's
// key, when it has no org) that count towards no limit: out of the window,
// and neither in flight nor bound to a live run. The caller holds the lock
// the admissions of those rows take.
func pruneRunStarts(ctx context.Context, db orm.Context, a RunStartAdmitArgs, windowStart, inFlightStart time.Time) error {
	col, id := "token_id", a.TokenID
	if a.OrgID != "" {
		col, id = "org_id", a.OrgID
	}
	if _, err := db.Exec(ctx, `DELETE FROM service_account_run_starts WHERE id IN (
    SELECT s.id FROM service_account_run_starts s
    LEFT JOIN workflows w ON w.id = s.run_id
    WHERE s.`+col+` = $1 AND s.created_at <= $2
      AND NOT (s.run_id IS NULL AND s.created_at > $3)
      AND NOT COALESCE((w.state = $4 AND w.start_failed_at IS NULL) OR w.state = $5, false)
    ORDER BY s.created_at
    LIMIT $6)`, id, windowStart, inFlightStart, liveRunStates[0], liveRunStates[1], pruneRunStartsBatch); err != nil {
		return fmt.Errorf("prune run starts: %w", err)
	}
	return nil
}

// BindRunStart records the run an admitted start made, so the row counts
// towards the active-run limits for as long as that run is live.
func BindRunStart(ctx context.Context, db orm.Context, id, runID string) error {
	if id == "" || runID == "" {
		return errors.New("bind run start: id and run id are required")
	}
	if _, err := db.Exec(ctx, `UPDATE service_account_run_starts SET run_id = $2 WHERE id = $1`, id, runID); err != nil {
		return fmt.Errorf("bind run start: %w", err)
	}
	return nil
}

// ReleaseRunStart deletes the row of an admitted start that failed before it
// could start a run, giving its slot of every limit back.
func ReleaseRunStart(ctx context.Context, db orm.Context, id string) error {
	if _, err := db.Exec(ctx, `DELETE FROM service_account_run_starts WHERE id = $1 AND run_id IS NULL`, id); err != nil {
		return fmt.Errorf("release run start: %w", err)
	}
	return nil
}

// GetOrgRunLimits reads an org's overrides; an org with no row has none.
func GetOrgRunLimits(ctx context.Context, db orm.Context, orgID string) (OrgRunLimits, error) {
	var keyRate, keyActive, orgRate, orgActive sql.NullInt64
	err := db.QueryRow(ctx, `SELECT key_starts_per_minute, key_max_active_runs, org_starts_per_minute, org_max_active_runs
FROM org_run_limits WHERE org_id = $1`, orgID).Scan(&keyRate, &keyActive, &orgRate, &orgActive)
	if isNoRows(err) {
		return OrgRunLimits{}, nil
	}
	if err != nil {
		return OrgRunLimits{}, fmt.Errorf("read org run limits: %w", err)
	}
	ptr := func(v sql.NullInt64) *int {
		if !v.Valid {
			return nil
		}
		n := int(v.Int64)
		return &n
	}
	return OrgRunLimits{
		KeyStartsPerMinute: ptr(keyRate),
		KeyMaxActiveRuns:   ptr(keyActive),
		OrgStartsPerMinute: ptr(orgRate),
		OrgMaxActiveRuns:   ptr(orgActive),
	}, nil
}

// SetOrgRunLimits writes an org's overrides, replacing any it had; a nil
// field restores that limit's default.
func SetOrgRunLimits(ctx context.Context, db orm.Context, orgID string, o OrgRunLimits) error {
	if orgID == "" {
		return errors.New("set org run limits: org id is required")
	}
	if _, err := db.Exec(ctx, `INSERT INTO org_run_limits
    (org_id, key_starts_per_minute, key_max_active_runs, org_starts_per_minute, org_max_active_runs, updated_at)
VALUES ($1, $2, $3, $4, $5, now())
ON CONFLICT (org_id) DO UPDATE SET
    key_starts_per_minute = EXCLUDED.key_starts_per_minute,
    key_max_active_runs = EXCLUDED.key_max_active_runs,
    org_starts_per_minute = EXCLUDED.org_starts_per_minute,
    org_max_active_runs = EXCLUDED.org_max_active_runs,
    updated_at = now()`, orgID, o.KeyStartsPerMinute, o.KeyMaxActiveRuns, o.OrgStartsPerMinute, o.OrgMaxActiveRuns); err != nil {
		return fmt.Errorf("set org run limits: %w", err)
	}
	return nil
}
