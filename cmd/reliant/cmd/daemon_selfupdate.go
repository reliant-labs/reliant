// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"context"
	"errors"
	"log/slog"

	"github.com/reliant-labs/forge/pkg/selfupdate"

	"github.com/reliant-labs/reliant/internal/cliupdate"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// swappedDaemon is a start of the binary this very process just updated to.
// The zero value is any other start.
type swappedDaemon struct {
	pending *selfupdate.Pending
}

// bootSwappedDaemon arms the revert watchdog before anything can fail, when
// this start is a self-update's.
func bootSwappedDaemon() *swappedDaemon {
	if !hotswap.Swapped() {
		return &swappedDaemon{}
	}
	return &swappedDaemon{pending: cliupdate.Boot("", slog.Default())}
}

// revertOn puts the previous binary back when the updated one stops with
// startErr before the gateway accepted it, with the commands it was handed.
// Exiting would end them, and leave an unsupervised machine with no daemon.
// Not on a stop somebody asked for, nor on an exit that asks for a restart
// (ErrUpgradeExit). It returns when there is nothing to revert, or the revert
// failed (logged).
//
// Only in the process that swapped: a second `daemon start` that is refused
// because the updated daemon runs must not revert that daemon's binary.
func (s *swappedDaemon) revertOn(startErr error) {
	if s.pending == nil || startErr == nil || errors.Is(startErr, daemonruntime.ErrUpgradeExit) || hotswap.StopAsked() {
		return
	}
	_ = s.pending.Revert("it did not start: " + startErr.Error())
}

// daemonSelfUpdater is a person's daemon's updater (internal/cliupdate): it
// confirms or reverts a swap that `reliant update` or an auto-update made,
// and, with autoUpdate, installs new releases by itself
// (daemonruntime/upgrade_self.go). Nil on a managed machine. Nothing here
// stops the daemon from starting: an updater that cannot be built is logged
// and the daemon runs without one. pending is what bootSwappedDaemon found, nil
// when this process did not swap itself.
func daemonSelfUpdater(ctx context.Context, managed, autoUpdate bool, pending *selfupdate.Pending) *cliupdate.Daemon {
	if managed {
		return nil
	}
	log := slog.Default()
	if pending == nil {
		pending = cliupdate.Boot("", log)
	}
	if v, why := pending.Reverted, pending.RevertReason; v != "" {
		logging.WarnContext(ctx, "A self-update was put back: the new release did not start", "version", v, "reason", why)
	}
	opts := cliupdate.DaemonOptions{AutoUpdate: autoUpdate, Pending: pending}
	opts.Managed = cliupdate.ManagedHost(false)
	opts.Logger = log
	su, err := cliupdate.NewDaemon(opts)
	if err != nil && autoUpdate {
		logging.WarnContext(ctx, "Auto-update is off: it could not be set up", "error", err)
		opts.AutoUpdate = false
		su, err = cliupdate.NewDaemon(opts)
	}
	if err != nil {
		logging.WarnContext(ctx, "This daemon cannot tell who installed it, so it does not update itself", "error", err)
		return nil
	}
	switch {
	case su.AutoUpdate():
		logging.InfoContext(ctx, "Auto-update is on: this daemon installs new releases itself", "path", su.Install().Path)
	case autoUpdate:
		logging.WarnContext(ctx, "Auto-update was asked for but is off", "reason", su.WhyNotAuto(), "update", su.Advice())
	}
	return su
}

// selfUpdateExec is the swap a stopped runtime hands to `daemon start`.
type selfUpdateExec interface {
	Armed() bool
	ExecPending() error
	Settle()
	Disable(error)
}

// runSelfUpdating runs start until it returns for good. When the runtime
// stopped for a self-update (ErrUpgradeExit with a swap armed), the new binary
// is in place already and only waits for the runtime's teardown: ExecPending
// replaces this process with it and does not return. If that fails, the old
// binary is put back, so the runtime is started again on it, with auto-update
// off for the rest of this process, rather than leaving a person's machine
// with no daemon (D6).
//
// The running commands are handed over inside that exec, and taken back when
// it fails or is not made (hotswap.SwapExec): when a command's output cannot be
// kept, the runtime starts again too, but the new binary stays for the next
// start. A daemon told to stop meanwhile stops: its
// record in dataDir no longer says it comes back.
func runSelfUpdating(dataDir string, start func() error, su selfUpdateExec) error {
	for {
		err := start()
		if su == nil {
			return err
		}
		if !errors.Is(err, daemonruntime.ErrUpgradeExit) || !su.Armed() {
			su.Settle()
			return err
		}
		execErr := su.ExecPending()
		if execErr == nil {
			return err // only a stand-in exec returns
		}
		hotswap.ReleaseStashes() // the drain's; the exec may not have been reached
		if errors.Is(execErr, hotswap.ErrStopping) {
			logging.Info("Told to stop during an update: the next start runs the new version")
			daemonruntime.EndCommands() // the calls', which the swap did not take or gave back
			if err := daemonstate.Clear(dataDir); err != nil {
				logging.Warn("Could not clear the daemon's runtime state", "error", err)
			}
			return nil
		}
		if errors.Is(execErr, hotswap.ErrNotHandedOver) {
			logging.Error("The update was not made, to keep a running command; the daemon runs on, with auto-update off, and its next start runs the new version", "error", execErr)
		} else {
			logging.Error("The update could not be installed; the daemon keeps running the version it has", "error", execErr)
		}
		su.Disable(execErr)
	}
}
