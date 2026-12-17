// Copyright (c) 2026 Reliant Labs

// Package pgcarry is the activation carry's store over the database. The
// runtime never imports it (it imports workflowcarry only): the worker wires
// it (workersetup).
package pgcarry

import (
	"context"
	"errors"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowcarry"
)

// Deps is the database the carry is stored in.
type Deps struct {
	DB orm.Context
}

// pgStore is workflowcarry.Store over internal/store's carry statements.
//
//forge:contract
type pgStore struct{ deps Deps }

// New returns the carry's store over d.DB.
func New(d Deps) Service { return &pgStore{deps: d} }

var _ workflowcarry.Store = (*pgStore)(nil)

// Get returns triggerID's stored carry; none stored is Revision 0.
func (p *pgStore) Get(ctx context.Context, triggerID string) (workflowcarry.Stored, error) {
	cur, err := store.GetActivationCarry(ctx, p.deps.DB, triggerID)
	if err != nil {
		return workflowcarry.Stored{}, err
	}
	return workflowcarry.Stored{Value: cur.Value, Revision: cur.Revision, CarryVersion: cur.CarryVersion, RunID: cur.RunID, RunStatus: cur.RunStatus, FinishedAt: cur.FinishedAt}, nil
}

// Save writes c at expected+1 while the stored revision is expected.
func (p *pgStore) Save(ctx context.Context, triggerID, runID string, c workflowcarry.Stored, expected int64) (int64, error) {
	rev, err := store.SaveActivationCarry(ctx, p.deps.DB, store.ActivationCarry{
		TriggerID: triggerID, Value: c.Value, CarryVersion: c.CarryVersion, RunID: runID, RunStatus: c.RunStatus, FinishedAt: c.FinishedAt,
	}, expected)
	if errors.Is(err, store.ErrCarryConflict) {
		return 0, workflowcarry.ErrConflict
	}
	return rev, err
}

// Record writes a run's carry record once.
func (p *pgStore) Record(ctx context.Context, r workflowcarry.RunRecord) error {
	return store.RecordCarryRun(ctx, p.deps.DB, carryRun(r))
}

// SaveAndRecord saves c and records rec (at the new revision) in one
// transaction; a conflict writes neither.
func (p *pgStore) SaveAndRecord(ctx context.Context, triggerID, runID string, c workflowcarry.Stored, expected int64, rec workflowcarry.RunRecord) (int64, error) {
	var rev int64
	err := p.deps.DB.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var err error
		rev, err = p.Save(ctx, triggerID, runID, c, expected)
		if err != nil {
			return err
		}
		rec.RevisionOut = rev
		return store.RecordCarryRun(ctx, p.deps.DB, carryRun(rec))
	})
	if err != nil {
		return 0, err
	}
	return rev, nil
}

// GetRecord returns runID's carry record; found is false when it has none.
func (p *pgStore) GetRecord(ctx context.Context, runID string) (workflowcarry.RunRecord, bool, error) {
	r, found, err := store.GetCarryRun(ctx, p.deps.DB, runID)
	if err != nil || !found {
		return workflowcarry.RunRecord{}, found, err
	}
	return workflowcarry.RunRecord{
		RunID: r.RunID, TriggerID: r.TriggerID, CarryIn: r.CarryIn, RevisionIn: r.RevisionIn,
		CarryOut: r.CarryOut, RevisionOut: r.RevisionOut, Outcome: r.Outcome, Note: r.Note,
	}, true, nil
}

func carryRun(r workflowcarry.RunRecord) store.CarryRun {
	return store.CarryRun{
		RunID: r.RunID, TriggerID: r.TriggerID, CarryIn: r.CarryIn, RevisionIn: r.RevisionIn,
		CarryOut: r.CarryOut, RevisionOut: r.RevisionOut, Outcome: r.Outcome, Note: r.Note,
	}
}
