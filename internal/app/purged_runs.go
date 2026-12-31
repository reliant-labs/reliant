// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/purgedruns"
	"github.com/reliant-labs/reliant/internal/store"
)

// PurgedRuns ends the executions that Temporal still has open for deleted runs
// (internal/purgedruns). It is a loop of its own, not a step of the
// reconciler's pass: a slow list must not take that pass's time.
type PurgedRuns struct{ sweeper *purgedruns.Sweeper }

// PurgedRunsDeps is Temporal and the database that holds the record.
type PurgedRunsDeps struct {
	DB       orm.Context
	Temporal *TemporalClient
}

// NewPurgedRuns builds the loop.
//
//forge:root-only worker
func NewPurgedRuns(d PurgedRunsDeps) (*PurgedRuns, error) {
	sweeper, err := purgedruns.New(purgedruns.Deps{Temporal: d.Temporal.Client, Records: store.NewWorkflowExtStore(d.DB)})
	if err != nil {
		return nil, err
	}
	return &PurgedRuns{sweeper: sweeper}, nil
}

// Run works until ctx ends.
func (p *PurgedRuns) Run(ctx context.Context) error {
	p.sweeper.Run(ctx)
	return nil
}
