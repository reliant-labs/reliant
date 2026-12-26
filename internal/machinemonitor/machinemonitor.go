// Copyright (c) 2026 Reliant Labs

// Package machinemonitor watches every connected machine from what its daemon
// reports. The gateway stores a sample of each a minute (machine_samples); a
// pass a minute, on one worker, judges them (Judge) and keeps what is wrong
// (machine_alerts), which the owner's Inbox and the machine's page show. It
// also deletes samples and alerts past their retention.
//
// No machine opts in and nothing is installed on one: a machine is watched
// because its daemon is connected.
//
//forge:exclude-contract: one concrete loop over the store roles it declares; the judgment is the pure function Judge, tested on its own
package machinemonitor

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// SampleRetention is how long a sample is kept, and so how far back a
	// machine's history goes.
	SampleRetention = 7 * 24 * time.Hour
	// AlertRetention is how long an alert is kept after it ended.
	AlertRetention = 30 * 24 * time.Hour

	passInterval  = time.Minute
	pruneInterval = time.Hour
	pruneBatch    = 5000
)

// Samples reads what machines reported. store.MachineSampleExtStore satisfies
// it.
type Samples interface {
	ListMachineReadings(ctx context.Context, now, since time.Time, window, silent time.Duration) ([]core.MachineReading, error)
	PruneMachineSamples(ctx context.Context, before time.Time, limit int) (int64, error)
}

// Alerts keeps what is wrong. store.MachineAlertExtStore satisfies it.
type Alerts interface {
	ListCurrentMachineAlerts(ctx context.Context, endedSince time.Time) ([]core.MachineAlert, error)
	SaveMachineAlert(ctx context.Context, a core.MachineAlert) error
	EndAlertsOfRemovedMachines(ctx context.Context, now time.Time) error
	PruneMachineAlerts(ctx context.Context, before time.Time) (int64, error)
}

// Refetch tells a person's clients to read their Inbox again.
// chatupdates.Service satisfies it.
type Refetch interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// Locks elects the one worker that runs a pass. dblock.Service satisfies it.
type Locks interface {
	TryLock(ctx context.Context, key dblock.Key) (release func(), ok bool, err error)
}

// Deps is what the monitor reads, writes and tells.
type Deps struct {
	Samples Samples
	Alerts  Alerts
	Refetch Refetch
	Locks   Locks
	// NewID names a new alert.
	NewID func() string
}

// Monitor runs the passes.
type Monitor struct {
	deps       Deps
	lastPruned time.Time
}

// New returns the monitor over deps, all of which are required.
func New(deps Deps) (*Monitor, error) {
	if deps.Samples == nil || deps.Alerts == nil || deps.Refetch == nil || deps.Locks == nil || deps.NewID == nil {
		return nil, errors.New("machinemonitor: all dependencies are required")
	}
	return &Monitor{deps: deps}, nil
}

// Run passes once a minute until ctx ends. A pass that fails is logged and
// made up for by the next.
func (m *Monitor) Run(ctx context.Context) error {
	t := time.NewTicker(passInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := m.Pass(ctx, time.Now().UTC()); err != nil && ctx.Err() == nil {
				logging.WarnContext(ctx, "machine monitor: pass failed", "error", err)
			}
		}
	}
}

// Pass judges every machine once at now, unless another worker is doing so.
func (m *Monitor) Pass(ctx context.Context, now time.Time) error {
	release, ok, err := m.deps.Locks.TryLock(ctx, dblock.MachineMonitor)
	if err != nil || !ok {
		return err
	}
	defer release()

	// First, since a machine has one open alert of a kind, whoever's it is.
	ended := m.deps.Alerts.EndAlertsOfRemovedMachines(ctx, now)
	readings, err := m.deps.Samples.ListMachineReadings(ctx, now, now.Add(-disconnectedLookback), saturatedWindow, disconnectedAfter)
	if err != nil {
		return err
	}
	current, err := m.deps.Alerts.ListCurrentMachineAlerts(ctx, now.Add(-reopenWithin))
	if err != nil {
		return err
	}
	// One alert that cannot be saved does not hold up the others.
	errs := []error{ended}
	for _, c := range Judge(readings, current, now, m.deps.NewID) {
		if err := m.deps.Alerts.SaveMachineAlert(ctx, c.Alert); err != nil {
			errs = append(errs, err)
			continue
		}
		if !c.Announce {
			continue
		}
		logging.InfoContext(ctx, "machine monitor: alert changed", "alert_id", c.Alert.ID, "daemon_id", c.Alert.DaemonID,
			"kind", string(c.Alert.Kind), "value", c.Alert.Value, "open", c.Alert.EndedAt == nil)
		if err := m.deps.Refetch.EmitUserRefetch(ctx, c.Alert.UserID, core.RefetchInbox, core.RefetchOpts{}); err != nil {
			errs = append(errs, err)
		}
	}
	errs = append(errs, m.prune(ctx, now))
	return errors.Join(errs...)
}

// prune deletes what is past its retention, once an hour, in batches.
func (m *Monitor) prune(ctx context.Context, now time.Time) error {
	if now.Sub(m.lastPruned) < pruneInterval {
		return nil
	}
	for {
		n, err := m.deps.Samples.PruneMachineSamples(ctx, now.Add(-SampleRetention), pruneBatch)
		if err != nil {
			return err
		}
		if n < pruneBatch {
			break
		}
	}
	if _, err := m.deps.Alerts.PruneMachineAlerts(ctx, now.Add(-AlertRetention)); err != nil {
		return err
	}
	m.lastPruned = now
	return nil
}
