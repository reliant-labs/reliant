// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/worksweep"
)

// WorkClaimSweep renews the claims live runs hold on tasks and ends the rest
// (internal/worksweep). Every worker runs it; one at a time passes.
type WorkClaimSweep struct{ sweeper *worksweep.Sweeper }

// WorkClaimSweepDeps is the claims, where a run's state is read, and the lock
// a pass runs under.
type WorkClaimSweepDeps struct {
	DB    orm.Context
	Work  *WorkDomain
	Locks dblock.Service
}

// NewWorkClaimSweep builds the loop.
//
//forge:root-only worker
func NewWorkClaimSweep(d WorkClaimSweepDeps) (*WorkClaimSweep, error) {
	sweeper, err := worksweep.New(worksweep.Deps{Claims: d.Work, Runs: store.NewWorkflowExtStore(d.DB), Locks: d.Locks})
	if err != nil {
		return nil, err
	}
	return &WorkClaimSweep{sweeper: sweeper}, nil
}

// Run passes until ctx ends.
func (s *WorkClaimSweep) Run(ctx context.Context) error { return s.sweeper.Run(ctx) }
