// Copyright (c) 2026 Reliant Labs

// Package workflowcarry owns an activation's carry (reliantv1.Workflow.carry):
// what a workflow's runs remember from one run of an activation to the next.
//
// A run reads the stored carry once, before its first node (Snapshot), and
// saves what its carry templates evaluated to once, when it ends however it
// ends (Save), compared and set on the revision it read. The runtime
// (runtime/activation_carry.go) evaluates the templates; this package
// checks the caps, writes, and records each run's read and save. Nothing
// else writes a carry but a person's Reset (the trigger service).
package workflowcarry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The Temporal activities a run reads and saves its carry through.
// Registered by the worker (workersetup), executed by the run.
const (
	SnapshotActivityName = "ActivationCarrySnapshot"
	SaveActivityName     = "ActivationCarrySave"
)

// The caps on a saved carry (owner decision, design-workflow-state.md §3.5).
const (
	MaxKeys  = 50
	MaxBytes = 64 << 10
)

// Save outcomes (workflow_carry_runs.outcome).
const (
	OutcomeSaved    = "saved"
	OutcomeConflict = "conflict"
	OutcomeError    = "error"
)

// SnapshotInput names the activation and the carry_version the run's
// workflow declares.
type SnapshotInput struct {
	TriggerID    string `json:"trigger_id"`
	CarryVersion string `json:"carry_version"`
}

// Snapshot is what a run reads. Present is false when there is nothing to
// read: nothing stored, a reset, or a carry saved under another
// carry_version. Revision is the stored revision either way: the run's save
// compares and sets against it.
type Snapshot struct {
	Present    bool           `json:"present"`
	Carry      map[string]any `json:"carry,omitempty"`
	RunID      string         `json:"run_id,omitempty"`
	Status     string         `json:"status,omitempty"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	Revision   int64          `json:"revision"`
}

// SaveInput is one run's save.
type SaveInput struct {
	TriggerID        string         `json:"trigger_id"`
	RunID            string         `json:"run_id"`
	Status           string         `json:"status"`
	FinishedAt       time.Time      `json:"finished_at"`
	CarryVersion     string         `json:"carry_version"`
	ExpectedRevision int64          `json:"expected_revision"`
	CarryIn          map[string]any `json:"carry_in,omitempty"`
	Carry            map[string]any `json:"carry,omitempty"`
	// EvalError is why the run's templates did not evaluate: nothing is
	// saved, and the run's record says why.
	EvalError string `json:"eval_error,omitempty"`
}

// SaveResult is what came of a save.
type SaveResult struct {
	Outcome  string `json:"outcome"`
	Revision int64  `json:"revision,omitempty"`
	Note     string `json:"note,omitempty"`
}

// ErrConflict is a save at a revision that is no longer the stored one.
var ErrConflict = errors.New("activation carry: the revision moved")

// ErrNoStore is an activity on a worker built without the carry's Store.
var ErrNoStore = errors.New("activation carry: this worker has no carry store")

// Stored is an activation's stored carry; Revision 0 is none.
type Stored struct {
	Value        map[string]any
	Revision     int64
	CarryVersion string
	RunID        string
	RunStatus    string
	FinishedAt   *time.Time
}

// RunRecord is one run's record of its carry (workflow_carry_runs).
type RunRecord struct {
	RunID       string
	TriggerID   string
	CarryIn     map[string]any
	RevisionIn  int64
	CarryOut    map[string]any
	RevisionOut int64
	Outcome     string
	Note        string
}

// Store is the carry's persistence (internal/store/workflow_carry_repo_ext.go,
// adapted in workersetup).
type Store interface {
	// Get returns triggerID's carry; none stored is Revision 0.
	Get(ctx context.Context, triggerID string) (Stored, error)
	// Save writes c at expected+1 while the stored revision is expected,
	// and returns the new revision; another revision is ErrConflict.
	Save(ctx context.Context, triggerID, runID string, c Stored, expected int64) (int64, error)
	// Record writes a run's record once; a retry changes nothing.
	Record(ctx context.Context, r RunRecord) error
	// SaveAndRecord is Save and the Record of its success in one
	// transaction: the carry and the run's record are written together or
	// not at all. rec's RevisionOut is set to the new revision. A conflict
	// writes neither and is ErrConflict.
	SaveAndRecord(ctx context.Context, triggerID, runID string, c Stored, expected int64, rec RunRecord) (int64, error)
	// GetRecord returns runID's record; found is false when it has none.
	GetRecord(ctx context.Context, runID string) (r RunRecord, found bool, err error)
}

// Deps is what the activities read and write through.
type Deps struct {
	// Store is the carry's persistence (pgcarry over the database). Nil
	// fails each activity with ErrNoStore; the worker always sets it.
	// forge:optional-dep
	Store Store
}

// activities are the run's read and save.
//
//forge:contract
type activities struct{ deps Deps }

// New returns the run's carry activities over d.
func New(d Deps) Service { return &activities{deps: d} }

// Snapshot is the ActivationCarrySnapshot activity: what the run of
// in.CarryVersion reads from the activation's stored carry.
func (a *activities) Snapshot(ctx context.Context, in SnapshotInput) (Snapshot, error) {
	if a.deps.Store == nil {
		return Snapshot{}, ErrNoStore
	}
	cur, err := a.deps.Store.Get(ctx, in.TriggerID)
	if err != nil {
		return Snapshot{}, err
	}
	return SnapshotOf(cur, in.CarryVersion), nil
}

// SnapshotOf is what a run of carry_version reads from cur.
func SnapshotOf(cur Stored, carryVersion string) Snapshot {
	out := Snapshot{Revision: cur.Revision}
	if cur.Revision == 0 || cur.RunID == "" || cur.CarryVersion != carryVersion {
		return out
	}
	out.Present, out.Carry, out.RunID, out.Status, out.FinishedAt = true, cur.Value, cur.RunID, cur.RunStatus, cur.FinishedAt
	return out
}

// Save is the ActivationCarrySave activity. A carry over the caps or one
// that did not evaluate is not saved; a revision that moved since the run
// read it is a conflict. Each is recorded on the run, never an error: the
// run's own outcome does not depend on its carry.
//
// It is idempotent by run: a successful save and its record commit together
// (SaveAndRecord), and a retry of the activity (a lost completion, a failed
// record) returns the outcome the run's record already holds, or, when the
// stored carry is the one this run saved, that save; it never reports its
// own earlier write as a conflict.
func (a *activities) Save(ctx context.Context, in SaveInput) (SaveResult, error) {
	if a.deps.Store == nil {
		return SaveResult{}, ErrNoStore
	}
	if prior, found, err := a.deps.Store.GetRecord(ctx, in.RunID); err != nil {
		return SaveResult{}, err
	} else if found {
		return SaveResult{Outcome: prior.Outcome, Revision: prior.RevisionOut, Note: prior.Note}, nil
	}
	res := Check(in)
	rec := RunRecord{RunID: in.RunID, TriggerID: in.TriggerID, CarryIn: in.CarryIn, RevisionIn: in.ExpectedRevision, CarryOut: in.Carry}
	if res.Outcome == "" {
		finished := in.FinishedAt
		saved := rec
		saved.Outcome = OutcomeSaved
		rev, err := a.deps.Store.SaveAndRecord(ctx, in.TriggerID, in.RunID, Stored{
			Value: in.Carry, CarryVersion: in.CarryVersion, RunID: in.RunID, RunStatus: in.Status, FinishedAt: &finished,
		}, in.ExpectedRevision, saved)
		switch {
		case errors.Is(err, ErrConflict):
			// The stored carry may be this run's own, saved by an earlier
			// try whose record did not land (a run with no workflows row
			// records nothing).
			cur, gerr := a.deps.Store.Get(ctx, in.TriggerID)
			if gerr != nil {
				return SaveResult{}, gerr
			}
			if cur.RunID == in.RunID && cur.Revision > in.ExpectedRevision {
				return SaveResult{Outcome: OutcomeSaved, Revision: cur.Revision}, nil
			}
			res = SaveResult{Outcome: OutcomeConflict, Note: "not saved: another run of this activation saved its carry first, or a person reset it, after this run read it"}
		case err != nil:
			return SaveResult{}, err
		default:
			return SaveResult{Outcome: OutcomeSaved, Revision: rev}, nil
		}
	}
	rec.RevisionOut, rec.Outcome, rec.Note = res.Revision, res.Outcome, res.Note
	if res.Outcome == OutcomeError {
		rec.CarryOut = nil
	}
	if err := a.deps.Store.Record(ctx, rec); err != nil {
		return SaveResult{}, err
	}
	return res, nil
}

// Check is a save's refusal before it writes: a template that failed, or a
// carry over MaxKeys keys or MaxBytes of JSON. The zero result passes.
func Check(in SaveInput) SaveResult {
	if in.EvalError != "" {
		return SaveResult{Outcome: OutcomeError, Note: truncate("not saved, the stored carry kept: " + in.EvalError)}
	}
	if len(in.Carry) > MaxKeys {
		return SaveResult{Outcome: OutcomeError, Note: fmt.Sprintf("not saved, the stored carry kept: %d keys, at most %d", len(in.Carry), MaxKeys)}
	}
	b, err := json.Marshal(in.Carry)
	if err != nil {
		return SaveResult{Outcome: OutcomeError, Note: truncate("not saved, the stored carry kept: " + err.Error())}
	}
	if len(b) > MaxBytes {
		return SaveResult{Outcome: OutcomeError, Note: fmt.Sprintf("not saved, the stored carry kept: %d bytes of JSON, at most %d", len(b), MaxBytes)}
	}
	return SaveResult{}
}

func truncate(s string) string {
	if r := []rune(s); len(r) > 1000 {
		return string(r[:1000])
	}
	return s
}
