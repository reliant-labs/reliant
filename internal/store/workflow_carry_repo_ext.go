package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// The workflow_carries and workflow_carry_runs tables: an activation's carry
// (Workflow.carry), compared and set by revision, and each run's record of
// what it read and saved. internal/workflowcarry owns the rules; these are
// its statements.

// ErrCarryConflict is a save or reset at a revision that is no longer the
// stored one: another run (or a person) wrote first.
var ErrCarryConflict = errors.New("activation carry: the revision moved")

// ActivationCarry is an activation's stored carry. Revision 0 is "never
// stored" (no row).
type ActivationCarry struct {
	TriggerID    string
	Value        map[string]any
	Revision     int64
	CarryVersion string
	RunID        string
	RunStatus    string
	FinishedAt   *time.Time
	ResetBy      string
	ResetAt      *time.Time
	UpdatedAt    time.Time
}

// CarryRun is one run's record of its carry.
type CarryRun struct {
	RunID       string
	TriggerID   string
	CarryIn     map[string]any
	RevisionIn  int64
	CarryOut    map[string]any
	RevisionOut int64
	// Outcome is saved, unchanged, conflict or error.
	Outcome   string
	Note      string
	CreatedAt time.Time
}

// GetActivationCarry reads triggerID's carry; a trigger with none is the
// zero carry (Revision 0).
func GetActivationCarry(ctx context.Context, db orm.Context, triggerID string) (ActivationCarry, error) {
	out := ActivationCarry{TriggerID: triggerID, Value: map[string]any{}}
	var value []byte
	var finished, resetAt sql.NullTime
	err := db.QueryRow(ctx, `SELECT value, revision, carry_version, run_id, run_status, finished_at, reset_by, reset_at, updated_at
FROM workflow_carries WHERE trigger_id = $1 AND key = 'carry'`, triggerID).
		Scan(&value, &out.Revision, &out.CarryVersion, &out.RunID, &out.RunStatus, &finished, &out.ResetBy, &resetAt, &out.UpdatedAt)
	if isNoRows(err) {
		return out, nil
	}
	if err != nil {
		return ActivationCarry{}, fmt.Errorf("get activation carry: %w", err)
	}
	if err := json.Unmarshal(value, &out.Value); err != nil {
		return ActivationCarry{}, fmt.Errorf("get activation carry: decode: %w", err)
	}
	if finished.Valid {
		t := finished.Time
		out.FinishedAt = &t
	}
	if resetAt.Valid {
		t := resetAt.Time
		out.ResetAt = &t
	}
	return out, nil
}

// SaveActivationCarry writes c as triggerID's carry at revision expected+1,
// only while the stored revision is expected (0: none stored yet), and
// returns the new revision. Another revision is ErrCarryConflict.
func SaveActivationCarry(ctx context.Context, db orm.Context, c ActivationCarry, expected int64) (int64, error) {
	value, err := json.Marshal(nonNilAny(c.Value))
	if err != nil {
		return 0, fmt.Errorf("save activation carry: encode: %w", err)
	}
	var finished any
	if c.FinishedAt != nil {
		finished = c.FinishedAt.UTC()
	}
	var rev int64
	if expected == 0 {
		err = db.QueryRow(ctx, `INSERT INTO workflow_carries (trigger_id, key, revision, value, carry_version, run_id, run_status, finished_at, updated_at)
VALUES ($1, 'carry', 1, $2::jsonb, $3, $4, $5, $6, now())
ON CONFLICT (trigger_id, key) DO NOTHING
RETURNING revision`, c.TriggerID, string(value), c.CarryVersion, c.RunID, c.RunStatus, finished).Scan(&rev)
	} else {
		err = db.QueryRow(ctx, `UPDATE workflow_carries
SET revision = revision + 1, value = $3::jsonb, carry_version = $4, run_id = $5, run_status = $6, finished_at = $7,
    reset_by = '', reset_at = NULL, updated_at = now()
WHERE trigger_id = $1 AND key = 'carry' AND revision = $2
RETURNING revision`, c.TriggerID, expected, string(value), c.CarryVersion, c.RunID, c.RunStatus, finished).Scan(&rev)
	}
	if isNoRows(err) {
		return 0, ErrCarryConflict
	}
	if err != nil {
		return 0, fmt.Errorf("save activation carry: %w", err)
	}
	return rev, nil
}

// ResetActivationCarry empties triggerID's carry at revision expected+1,
// recording who reset it, and records the reset in the trigger's
// configuration history (trigger_changes, operation reset_carry) in the same
// transaction; nothing stored (expected 0 with no row) is a no-op that
// returns the zero carry and records nothing. Another revision is
// ErrCarryConflict.
func ResetActivationCarry(ctx context.Context, db orm.Context, triggerID string, expected int64, by string) (ActivationCarry, error) {
	if expected == 0 {
		cur, err := GetActivationCarry(ctx, db, triggerID)
		if err != nil {
			return ActivationCarry{}, err
		}
		if cur.Revision != 0 {
			return ActivationCarry{}, ErrCarryConflict
		}
		return cur, nil
	}
	var out ActivationCarry
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		res, err := db.Exec(ctx, `UPDATE workflow_carries
SET revision = revision + 1, value = '{}'::jsonb, carry_version = '', run_id = '', run_status = '', finished_at = NULL,
    reset_by = $3, reset_at = now(), updated_at = now()
WHERE trigger_id = $1 AND key = 'carry' AND revision = $2`, triggerID, expected, by)
		if err != nil {
			return fmt.Errorf("reset activation carry: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrCarryConflict
		}
		trigger, err := GetTrigger(ctx, db, triggerID)
		if err != nil {
			return fmt.Errorf("reset activation carry: %w", err)
		}
		if err := RecordTriggerChange(ctx, db, "reset_carry", trigger, trigger); err != nil {
			return err
		}
		out, err = GetActivationCarry(ctx, db, triggerID)
		return err
	})
	if err != nil {
		return ActivationCarry{}, err
	}
	return out, nil
}

// RecordCarryRun inserts r, or leaves the row an earlier record of the same
// run wrote (a retried activity records again). A run whose workflows row
// does not exist records nothing.
func RecordCarryRun(ctx context.Context, db orm.Context, r CarryRun) error {
	in, err := jsonOrNull(r.CarryIn)
	if err != nil {
		return fmt.Errorf("record carry run: %w", err)
	}
	out, err := jsonOrNull(r.CarryOut)
	if err != nil {
		return fmt.Errorf("record carry run: %w", err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO workflow_carry_runs (run_id, trigger_id, carry_in, revision_in, carry_out, revision_out, outcome, note, created_at)
SELECT $1, $2, $3::jsonb, $4, $5::jsonb, $6, $7, $8, now()
WHERE EXISTS (SELECT 1 FROM workflows WHERE id = $1)
ON CONFLICT (run_id) DO NOTHING`, r.RunID, r.TriggerID, in, r.RevisionIn, out, r.RevisionOut, r.Outcome, r.Note); err != nil {
		return fmt.Errorf("record carry run: %w", err)
	}
	return nil
}

// GetCarryRun reads runID's carry record; found is false when it has none.
func GetCarryRun(ctx context.Context, db orm.Context, runID string) (r CarryRun, found bool, err error) {
	var in, out []byte
	err = db.QueryRow(ctx, `SELECT run_id, trigger_id, carry_in, revision_in, carry_out, revision_out, outcome, note, created_at
FROM workflow_carry_runs WHERE run_id = $1`, runID).
		Scan(&r.RunID, &r.TriggerID, &in, &r.RevisionIn, &out, &r.RevisionOut, &r.Outcome, &r.Note, &r.CreatedAt)
	if isNoRows(err) {
		return CarryRun{}, false, nil
	}
	if err != nil {
		return CarryRun{}, false, fmt.Errorf("get carry run: %w", err)
	}
	if r.CarryIn, err = decodeObject(in); err != nil {
		return CarryRun{}, false, fmt.Errorf("get carry run: %w", err)
	}
	if r.CarryOut, err = decodeObject(out); err != nil {
		return CarryRun{}, false, fmt.Errorf("get carry run: %w", err)
	}
	return r, true, nil
}

func nonNilAny(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func jsonOrNull(m map[string]any) (any, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

func decodeObject(b []byte) (map[string]any, error) {
	if b == nil {
		return nil, nil
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}
