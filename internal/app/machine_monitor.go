// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"

	ulid "github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/machinemonitor"
	"github.com/reliant-labs/reliant/internal/store"
)

// MachineMonitor judges every connected machine's alerts once a minute
// (internal/machinemonitor). Every worker runs it; one at a time passes.
type MachineMonitor struct{ monitor *machinemonitor.Monitor }

// MachineMonitorDeps is where samples and alerts are kept, how a person's
// clients are told, and the lock a pass runs under.
type MachineMonitorDeps struct {
	DB      orm.Context
	Updates core.UpdatePublisher
	Locks   dblock.Service
}

// NewMachineMonitor builds the loop.
//
//forge:root-only worker
func NewMachineMonitor(d MachineMonitorDeps) (*MachineMonitor, error) {
	monitor, err := machinemonitor.New(machinemonitor.Deps{
		Samples: store.NewMachineSampleExtStore(d.DB),
		Alerts:  store.NewMachineAlertExtStore(d.DB),
		Refetch: chatupdates.NewFromORM(d.DB, d.DB, d.Updates),
		Locks:   d.Locks,
		NewID:   func() string { return ulid.Make().String() },
	})
	if err != nil {
		return nil, err
	}
	return &MachineMonitor{monitor: monitor}, nil
}

// Run passes until ctx ends.
func (m *MachineMonitor) Run(ctx context.Context) error { return m.monitor.Run(ctx) }
