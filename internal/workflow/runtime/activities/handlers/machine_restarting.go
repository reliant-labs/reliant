// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"time"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A machine draining for a restart refuses work that starts something, for up
// to ten minutes (daemonruntime's drain). The step's own ladder is seconds
// apart, so all five attempts landed in one drain, and an unattended run died
// of it after its self-resumes landed in the next ones (prod 2026-12-19..21).
// Nothing ran, so the attempt ends at once, freeing its worker slot, and
// Temporal starts the next one when the drain is over.

const (
	// machineRestartMargin is how long after the drain's end the retry runs:
	// time for the daemon to install and reconnect, and well inside the five
	// minutes a daemon that gave up on the install serves before it drains
	// again (daemonruntime.selfOverdueRetry).
	machineRestartMargin = 30 * time.Second
	// machineRestartDefaultDelay is the delay when the drain's end is not
	// known, or has passed with the machine still refusing. The ladder's four
	// retries then span longer than a drain.
	machineRestartDefaultDelay = 3 * time.Minute
	// machineRestartMaxDelay bounds the delay whatever deadline was reported:
	// a drain lasts at most ten minutes.
	machineRestartMaxDelay = 10*time.Minute + machineRestartMargin
)

// machineRestartingErrType is the Temporal failure type of a step whose
// machine was restarting.
const machineRestartingErrType = "MachineRestarting"

// machineRestartingError is a step failure that retries once the machine's
// drain is over. The activity boundary reads RetryAfter (runtime's
// selfSchedulingRetry).
type machineRestartingError struct {
	cause error
	delay time.Duration
}

func (e *machineRestartingError) Error() string                     { return e.cause.Error() }
func (e *machineRestartingError) Unwrap() error                     { return e.cause }
func (e *machineRestartingError) RetryAfter() (time.Duration, bool) { return e.delay, true }
func (e *machineRestartingError) TemporalErrorType() string         { return machineRestartingErrType }

// retryAfterMachineRestart schedules the step's retry for when the machine is
// back, when err is a machine refusing work because it is restarting. Any
// other error is returned unchanged.
func retryAfterMachineRestart(err error) error {
	if !toolexec.IsDaemonUpdating(err) {
		return err
	}
	return &machineRestartingError{cause: err, delay: machineRestartDelay(toolexec.DaemonUpdatingUntil(err), time.Now())}
}

func machineRestartDelay(until, now time.Time) time.Duration {
	if !until.After(now) { // unknown (zero), or passed
		return machineRestartDefaultDelay
	}
	return min(until.Sub(now)+machineRestartMargin, machineRestartMaxDelay)
}
