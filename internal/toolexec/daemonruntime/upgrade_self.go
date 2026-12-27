// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/selfupdate"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cliupdate"
	"github.com/reliant-labs/reliant/internal/daemonactivity"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Self-update: a daemon on a person's machine whose owner opted in
// (`reliant daemon start --auto-update`, owner decision D7) and whose install
// nothing else owns (internal/cliupdate) installs new releases by itself.
// Phase E2 of forge docs/proposals/self-upgrade.md. It prefers a moment when
// nothing is going on, and it never cuts work off; but a machine that is never
// quiet (a shared build box) still installs within a bound (step 3). That
// bound departs from D6 ("never blocks the machine") for daemons whose owner
// opted in: owner decision, 2026-12-09, a 30-minute default for every daemon
// started with --auto-update (dev-docs/self-update.md).
//
// Without the opt-in nothing here runs: a person's daemon reports
// AWAITING_OWNER on a RestartRequested and keeps serving (upgrade_drain.go),
// and its notice names `reliant update` when the install could take it.
//
// With it, from the moment the daemon starts:
//
//  1. Stage: download the channel's newest release, verify its signature and
//     probe it, while serving as usual; at start and every stageEvery after.
//     STAGED once one is ready. Nothing newer: nothing to report.
//  2. Wait for a quiet moment: no tool call running, no background process
//     alive that the swap would stop, and no tool or terminal activity for
//     quietIdle (10 minutes). A background process survives the swap: it is
//     handed to the new image, which takes it over (R5,
//     shell/background_survive.go), so it never holds an update back. One
//     that cannot survive it — on Windows, where there is no exec in place,
//     every one; a credentials-none command whose sandbox cannot cross
//     (hotswap.CanHandOver) — is never killed by an update,
//     with one exception: a RestartRequested of security or emergency
//     urgency whose deadline has passed installs even while such processes
//     run (they are stopped, as at any restart) and without waiting out the
//     idle time. A RestartRequested of any other urgency changes nothing:
//     the daemon was going to install anyway.
//  3. Or install while busy, as soon as everything running crosses the swap
//     (ready): every tool call and background process goes on in the new
//     image, and no open terminal the swap would end was typed in for
//     quietIdle. A terminal survives the swap (terminal_survive.go), except
//     on macOS. Not before the gateway accepted this daemon.
//  4. Or, when neither moment came within Host.AutoUpdateWithin (30 minutes
//     by default) of the release becoming installable (staged, and past its
//     soak), drain with work running that does not cross: an overdue install.
//     It needs only that no background process the swap would stop is running
//     and the same of terminals. It drains for up to selfOverdueDrain
//     instead. 0 turns this and step 3 off.
//  5. Drain (UPDATING): new tool calls and daemon commands are refused with
//     the code their senders re-send on after the restart, and running ones
//     that cannot cross the swap (blockingWork) may finish: until
//     selfQuietDrain (only a request that arrived as the moment was seen can
//     be running), selfOverdueDrain for an overdue install. If work is still
//     running then, the update is declined, nothing is swapped, and the daemon
//     goes back to STAGED and serves. Typing declines it at once
//     while a terminal is open that the swap would end. After a declined drain on a
//     busy machine the next comes no sooner than selfOverdueRetry later, twice
//     that after the next decline, and so on up to selfOverdueRetryMax. Only a
//     forced one interrupts work. A drain that ends without the files to hand
//     the running commands' output over in is declined too, and waits as long
//     whatever the moment (errNoStashes). Just before the drain the daemon stages
//     again, so it installs the channel's newest release, not the one it
//     staged hours ago.
//  6. DRAINED: the new binary is copied into place while the daemon stays
//     connected and serves what a drain admits, then the runtime stops (an
//     upgrade exit) and `daemon start` lets the exec happen in this same
//     process (cliupdate.Daemon.ExecPending). The new binary confirms itself
//     once the gateway accepts it, or forge puts the previous one back.
//
// Every wait reads the clock through upgradeDrain.now, so tests drive the
// idle time without waiting it out.

// SelfUpdate is a person's daemon's own updater (cmd wires *cliupdate.Daemon).
type SelfUpdate interface {
	// AutoUpdate reports whether the daemon installs releases itself.
	AutoUpdate() bool
	// SelfOwned reports whether `reliant update` could replace this install.
	SelfOwned() bool
	// Advice is how the owner updates this install by hand.
	Advice() string
	// Stage downloads, verifies and probes the newest release, unless it is
	// staged already, and returns its version (cliupdate.ErrNoUpdate: none).
	Stage(ctx context.Context) (string, error)
	// Apply drains through req.Drain, then calls req.Shutdown.
	Apply(ctx context.Context, req cliupdate.ApplyRequest) error
	// AwaitsRestart is the release that is in place on disk, but that the
	// daemon did not exec so as to keep a running command, and why. "" is none.
	AwaitsRestart() (version string, why error)
	// Confirm marks a just-swapped binary healthy.
	Confirm()
}

const (
	// selfQuietIdle is how long the machine must see no tool or terminal
	// activity before a staged release is installed.
	selfQuietIdle = 10 * time.Minute
	// selfQuietDrain bounds the drain of an update: only a request that
	// arrived as the quiet moment was seen can be running, or, when forced,
	// what is cut off after it.
	selfQuietDrain = time.Minute
	// selfOverdueDrain bounds the drain of an overdue install, which starts
	// with work running: as long as a managed daemon's drain (D5). An agent's
	// foreground command (the shell tool's 10-minute ceiling) finishes inside
	// it; a workflow run step, bounded by its node's own timeout, may run for
	// hours and does not. It ends as soon as nothing is running.
	selfOverdueDrain = upgradeMaxDrain
	// selfOverdueRetry is how long a daemon whose overdue drain was declined
	// serves before it drains again. It doubles with each further decline, up
	// to selfOverdueRetryMax: a drain refuses new work for selfOverdueDrain,
	// and a machine whose commands outlast that is not made installable by
	// asking more often. At a fixed 5 minutes one shared build box declined
	// 288 full drains in six days, about 48 hours of refusing work (prod,
	// 2026-12-22). This limits what declined drains cost. It does not make the
	// install likelier: about 1 drain in 75 there found a gap and installed,
	// and fewer attempts find one later. Hence a cap of 30 minutes and not
	// hours: a refused call waits for the machine, an outdated daemon stays.
	selfOverdueRetry    = 5 * time.Minute
	selfOverdueRetryMax = 30 * time.Minute
	// selfRetryWait is how long a daemon whose release could not be staged
	// or installed waits before it tries again.
	selfRetryWait = 30 * time.Minute
)

// What the selfupdate_e2e build changes in the runtime (selfupdate_e2e.go, the
// build e2e/selfupdate runs): shorter self-update waits, and no per-command
// cgroups. Unset in every other build
// (TestNormalBuildHasNoSelfUpdateTestHook).
var (
	selfUpdateTestWaits func(*upgradeDrain)
	testCgroupRoot      string
)

// errSelfDrainDeclined is the drain's refusal to cut work off.
var errSelfDrainDeclined = errors.New("the drain declined the install")

// errNoStashes declines a drain that ended without the files the handoff to the
// next image needs (reserveStashes). A quiet moment is still quiet after it, so
// an install at one waits out the backoff of a declined overdue drain as well.
var errNoStashes = fmt.Errorf("%w: the files that carry running commands across it could not be made", errSelfDrainDeclined)

// selfRequest is the RestartRequested the self-update has been sent: a
// repeat can raise its urgency and bring its deadline forward, never the
// reverse.
type selfRequest struct {
	urgency    reliantv1.RestartUrgency
	deadlineMs int64
	rolloutID  string
}

func (r *selfRequest) raise(req *reliantv1.RestartRequested) {
	if req.GetUrgency() > r.urgency {
		r.urgency = req.GetUrgency()
	}
	if d := req.GetDeadlineUnixMs(); d > 0 && (r.deadlineMs == 0 || d < r.deadlineMs) {
		r.deadlineMs = d
	}
	if id := req.GetRolloutId(); id != "" {
		r.rolloutID = id
	}
}

// forced reports whether the request may install without a quiet moment:
// security or emergency urgency, past its deadline.
func (r selfRequest) forced(now time.Time) bool {
	return r.urgency >= reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY &&
		r.deadlineMs > 0 && !now.Before(time.UnixMilli(r.deadlineMs))
}

func selfUrgency(u reliantv1.RestartUrgency) selfupdate.Urgency {
	switch u {
	case reliantv1.RestartUrgency_RESTART_URGENCY_NORMAL:
		return selfupdate.Normal
	case reliantv1.RestartUrgency_RESTART_URGENCY_SECURITY:
		return selfupdate.Security
	case reliantv1.RestartUrgency_RESTART_URGENCY_EMERGENCY:
		return selfupdate.Emergency
	}
	return selfupdate.Routine
}

// clock is the time every self-update wait reads.
func (u *upgradeDrain) clock() time.Time {
	if u.now != nil {
		return u.now()
	}
	return time.Now()
}

// markActivity records tool or terminal activity: a quiet moment is
// selfQuietIdle after the last one.
func (u *upgradeDrain) markActivity() {
	u.lastActivity.Store(u.clock().UnixNano())
}

// markTerminalActivity records terminal use, which an overdue install still
// waits out (it is activity for a quiet moment too: markActivity).
func (u *upgradeDrain) markTerminalActivity() {
	u.terminalActivity.Store(u.clock().UnixNano())
}

// idleFor is how long it has been since the last activity.
func (u *upgradeDrain) idleFor() time.Duration {
	return u.since(u.lastActivity.Load())
}

// selfUpdateExit is upgradeExit for the swap of a self-update.
func (u *upgradeDrain) selfUpdateExit() {
	u.selfExit.Store(true)
	u.upgradeExit()
}

// selfExiting reports whether the runtime stops for a self-update's swap.
func (u *upgradeDrain) selfExiting() bool { return u.selfExit.Load() }

// terminalIdleFor is how long it has been since the last terminal use.
func (u *upgradeDrain) terminalIdleFor() time.Duration {
	return u.since(u.terminalActivity.Load())
}

// since is how long ago the unix-nanosecond instant last was on the clock;
// never (0) is forever.
func (u *upgradeDrain) since(last int64) time.Duration {
	if last == 0 {
		return time.Duration(1<<63 - 1)
	}
	return u.clock().Sub(time.Unix(0, last))
}

// isActivity reports whether msg is a tool call or terminal use: what a
// person or an agent is doing on the machine right now.
func isActivity(msg *reliantv1.ServerMessage) bool {
	switch m := msg.GetMessage().(type) {
	case *reliantv1.ServerMessage_ToolRequest:
		return true
	case *reliantv1.ServerMessage_DaemonCommand:
		return isActivityCommand(m.DaemonCommand.GetCommandType())
	}
	return isTerminalActivity(msg)
}

// isActivityCommand reports whether a daemon command is activity, when it
// arrives and when it ends.
func isActivityCommand(commandType string) bool {
	return strings.HasPrefix(commandType, "exec.") || commandType == "mcp.call_tool"
}

// isTerminalActivity reports whether msg is terminal use: somebody typing.
// Creating, attaching to and resizing a session are not: an open tab sends
// all three by itself on every page load, wake and reconnect. Nor are
// xterm's own answers to the shell's queries, which arrive as input
// (daemonactivity.IsTerminalReport; the same rule keeps a cloud machine
// from staying awake for an open tab).
func isTerminalActivity(msg *reliantv1.ServerMessage) bool {
	data := msg.GetTerminalInput().GetData()
	return len(data) > 0 && !daemonactivity.IsTerminalReport(data)
}

// beginCommand atomically admits a daemon command against an upgrade drain.
// A drain refuses the commands that start work (drain_commands.go) and admits
// the rest, until it completes and seals admission: from then on, until the
// exit, nothing is admitted.
func (u *upgradeDrain) beginCommand(commandType string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sealed || u.exited {
		return false
	}
	if u.draining && drainHoldsCommand(commandType) {
		return false
	}
	u.commands++
	return true
}

// seal closes command admission for the rest of the drain, and reports
// whether it did: only while no daemon command is running, or regardless
// when force (the drain's deadline passed). Taken under the same lock as
// admission, so a drain that saw nothing running cannot exit on a command
// admitted after it looked.
func (u *upgradeDrain) seal(force bool) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.commands > 0 && !force {
		return false
	}
	u.sealed = true
	return true
}

func (u *upgradeDrain) endCommand(commandType string) {
	u.mu.Lock()
	u.commands--
	if isActivityCommand(commandType) {
		u.markActivity()
	}
	u.mu.Unlock()
}

func (d *daemonClient) runningWork() int {
	d.upgrade.mu.Lock()
	commands := d.upgrade.commands
	d.upgrade.mu.Unlock()
	return commands + d.results.runningCount()
}

// backgroundRunning counts the background processes still alive that an
// install would stop: one that survives the exec (SurvivesSelfUpdate) does
// not count.
func (d *daemonClient) backgroundRunning() int {
	if d.upgrade.backgroundCount != nil {
		return d.upgrade.backgroundCount()
	}
	n := 0
	for _, p := range shell.GetBackgroundManager().GetAllProcesses() {
		if p.StatusSafe() == "running" && !p.SurvivesSelfUpdate() {
			n++
		}
	}
	return n
}

// autoUpdating reports whether this daemon installs releases itself.
func (d *daemonClient) autoUpdating() bool {
	return !d.host.Managed() && d.selfUpdate != nil && d.selfUpdate.AutoUpdate()
}

// startSelfUpdate runs the self-update for the runtime's lifetime, when this
// daemon installs releases itself.
func (d *daemonClient) startSelfUpdate(ctx context.Context) {
	if !d.autoUpdating() {
		if version, detail := d.awaitsRestart(); version != "" {
			d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_FAILED, version, detail, 0)
		}
		return
	}
	d.upgrade.markActivity() // a start is the first activity: never install right after one
	go d.runSelfUpdate(ctx)
}

// awaitsRestart is the release only a restart of this daemon still installs, and
// what its owner is told about it; "" when there is none.
func (d *daemonClient) awaitsRestart() (version, detail string) {
	if d.host.Managed() || d.selfUpdate == nil {
		return "", ""
	}
	version, why := d.selfUpdate.AwaitsRestart()
	if version == "" {
		return "", ""
	}
	return version, fmt.Sprintf("%s is on disk and runs once this daemon is restarted; until then auto-update is off. It was not started, to keep a running command (%v)", version, why)
}

// selfRestartRequested takes a RestartRequested on a daemon that installs
// releases itself: it can only make the install sooner.
func (d *daemonClient) selfRestartRequested(ctx context.Context, req *reliantv1.RestartRequested) {
	u := &d.upgrade
	u.mu.Lock()
	if u.self == nil {
		u.self = &selfRequest{}
	}
	u.self.raise(req)
	if u.selfWake == nil {
		u.selfWake = make(chan struct{}, 1)
	}
	wake := u.selfWake
	u.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
	logging.InfoContext(ctx, logPrefix+" Auto-update: the platform asked this daemon to restart; it installs the newest release as soon as nothing it would interrupt is running",
		"target_version", req.GetTargetVersion(), "urgency", req.GetUrgency().String())
}

func (d *daemonClient) selfReq() selfRequest {
	u := &d.upgrade
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.self == nil {
		return selfRequest{}
	}
	return *u.self
}

func (u *upgradeDrain) wakeCh() chan struct{} {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.selfWake == nil {
		u.selfWake = make(chan struct{}, 1)
	}
	return u.selfWake
}

func (d *daemonClient) publishSelf(state reliantv1.DaemonUpgradeState, version, detail string, deadlineMs int64) {
	d.upgrade.publishStatus(&reliantv1.DaemonUpgradeStatus{
		State:          state,
		DeadlineUnixMs: deadlineMs,
		RolloutId:      d.selfReq().rolloutID,
		TargetVersion:  version,
		Detail:         detail,
	}, true)
}

func (u *upgradeDrain) selfDurations() (stageEvery, retry, idle, drain time.Duration) {
	stageEvery, retry, idle, drain = u.stageEvery, u.selfRetry, u.quietIdle, u.quietDrain
	if stageEvery <= 0 {
		stageEvery = cliupdate.DefaultStageEvery
	}
	if retry <= 0 {
		retry = selfRetryWait
	}
	if idle <= 0 {
		idle = selfQuietIdle
	}
	if drain <= 0 {
		drain = selfQuietDrain
	}
	return stageEvery, retry, idle, drain
}

func (u *upgradeDrain) overdueDurations() (drain, retry time.Duration) {
	drain, retry = u.overdueDrain, u.overdueRetry
	if drain <= 0 {
		drain = selfOverdueDrain
	}
	if retry <= 0 {
		retry = selfOverdueRetry
	}
	return drain, retry
}

// overdueBackoff is how long to serve after an overdue drain is declined,
// having been declined declines times before.
func overdueBackoff(first time.Duration, declines int) time.Duration {
	wait := first
	for ; declines > 0 && wait < selfOverdueRetryMax; declines-- {
		wait *= 2
	}
	return min(wait, selfOverdueRetryMax)
}

// installKind is why the self-update installs now.
type installKind int

const (
	// installQuiet: a quiet moment.
	installQuiet installKind = iota
	// installReady: the machine is busy, and everything running crosses the
	// swap.
	installReady
	// installOverdue: no such moment came within Host.AutoUpdateWithin; it
	// drains with work running and never cuts it off.
	installOverdue
	// installForced: a security or emergency request past its deadline.
	installForced
)

// markPending records that a release is staged and not installed; the bound
// counts from the first time it is.
func (u *upgradeDrain) markPending() {
	u.mu.Lock()
	if u.pendingSince.IsZero() {
		u.pendingSince = u.clock()
	}
	u.mu.Unlock()
}

// clearPending forgets the pending release, its bound and its planned soak:
// the channel no longer offers anything newer than the running build, so the
// next release starts a sequence of its own.
func (u *upgradeDrain) clearPending() {
	u.mu.Lock()
	u.pendingSince, u.overdueRetryAt, u.overdueDeclines = time.Time{}, time.Time{}, 0
	u.quietRetryAt = time.Time{}
	u.soakEnd, u.soakLogged = time.Time{}, ""
	u.mu.Unlock()
}

// installDue is when an install no longer waits for a quiet moment: within
// after the staged release became installable (first staged, or its soak's
// end if later). ok is false when there is no bound.
func (d *daemonClient) installDue() (due time.Time, ok bool) {
	within := d.host.AutoUpdateWithin
	u := &d.upgrade
	u.mu.Lock()
	defer u.mu.Unlock()
	if within <= 0 || u.pendingSince.IsZero() {
		return time.Time{}, false
	}
	from := u.pendingSince
	if u.soakEnd.After(from) {
		from = u.soakEnd
	}
	return from.Add(within), true
}

// ready reports whether the staged release installs now although the machine
// is busy, because nothing running would notice: every tool call and
// background process crosses the swap, and no terminal it would end is in use.
// Not while this daemon has yet to reach the gateway: a binary that was just
// swapped in is unproven until then, and a quiet moment is soon enough for one
// that never does. AutoUpdateWithin 0 asks for a quiet moment only.
func (d *daemonClient) ready(idle time.Duration) bool {
	select {
	case <-d.registered.wait():
	default:
		return false
	}
	return d.host.AutoUpdateWithin > 0 && d.upgrade.mayDrainBusy() && !d.upgrade.soaking() &&
		d.blockingWork() == 0 && d.backgroundRunning() == 0 && !d.terminalsHoldInstall(idle)
}

// mayDrainBusy reports whether the wait after a declined busy drain is over.
func (u *upgradeDrain) mayDrainBusy() bool {
	now := u.clock()
	u.mu.Lock()
	defer u.mu.Unlock()
	return !now.Before(u.overdueRetryAt)
}

// overdue reports whether the staged release installs now although the
// machine is busy: past its bound and its soak, past the wait after a
// declined overdue drain, with no background process the swap would stop
// and no terminal it would end in use. Running tool calls do not count: the drain lets
// them finish.
func (d *daemonClient) overdue(idle time.Duration) bool {
	due, ok := d.installDue()
	if !ok {
		return false
	}
	u := &d.upgrade
	return !u.clock().Before(due) && u.mayDrainBusy() && !u.soaking() &&
		d.backgroundRunning() == 0 && !d.terminalsHoldInstall(idle)
}

// runSelfUpdate stages, waits for a quiet moment (or its bound) and installs,
// until the runtime stops (see the top of this file).
func (d *daemonClient) runSelfUpdate(ctx context.Context) {
	u := &d.upgrade
	if u.onReturn != nil {
		defer u.onReturn()
	}
	stageEvery, retry, _, _ := u.selfDurations()
	for ctx.Err() == nil {
		version, err := d.selfUpdate.Stage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			wait := stageEvery
			if errors.Is(err, cliupdate.ErrNoUpdate) {
				u.clearPending()
				logging.DebugContext(ctx, logPrefix+" Auto-update: nothing to install", "reason", err.Error())
			} else {
				wait = retry
				why := fmt.Sprintf("auto-update could not download and verify the newest release (%v); this daemon keeps serving and tries again in %s", err, retry)
				logging.WarnContext(ctx, logPrefix+" "+why)
				d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_FAILED, "", why, 0)
			}
			if !d.selfSleep(ctx, wait) {
				return
			}
			continue
		}
		u.markPending()
		if done := d.installWhenQuiet(ctx, version); done {
			return
		}
	}
}

// selfSleep waits for wait, a RestartRequested, or the runtime to stop
// (false).
func (d *daemonClient) selfSleep(ctx context.Context, wait time.Duration) bool {
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
	case <-d.upgrade.wakeCh():
	}
	return true
}

// installWhenQuiet waits for each quiet moment (or the install's bound) and
// installs version there, until it is installed (true) or fails for a reason
// another moment will not fix (false: the caller stages again later).
func (d *daemonClient) installWhenQuiet(ctx context.Context, version string) bool {
	u := &d.upgrade
	stageEvery, retry, idle, quietDrain := u.selfDurations()
	overdueDrain, overdueRetry := u.overdueDurations()
	refresh := time.NewTimer(stageEvery)
	defer refresh.Stop()
	for {
		d.planSoak(version)
		d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_STAGED, version, d.stagedDetail(version, idle), 0)
		kind, ok := d.waitForQuiet(ctx, idle, refresh.C)
		if !ok {
			return ctx.Err() != nil // otherwise refresh before considering installation
		}
		// Install the channel's newest release, not one staged hours ago.
		newest, ok := d.restage(ctx, version)
		if !ok {
			return ctx.Err() != nil
		}
		if newest != version {
			logging.InfoContext(ctx, logPrefix+" Auto-update staged a newer release in place of the one it was about to install",
				"staged", version, "newest", newest)
			version = newest
			continue
		}
		drainFor, detail := quietDrain, "installing "+version+": new tool calls are refused and sent again after the restart"
		switch kind {
		case installOverdue:
			drainFor = overdueDrain
			detail = fmt.Sprintf("installing %s: no moment to install came within %s, so new tool calls are refused and sent again after the restart while the running ones finish (up to %s; none is interrupted)",
				version, d.host.AutoUpdateWithin, drainFor)
			logging.InfoContext(ctx, logPrefix+" Auto-update: no quiet moment within the bound; installing while busy, letting running tool calls finish",
				"version", version, "within", d.host.AutoUpdateWithin.String(), "running", d.runningWork(), "drain", drainFor.String())
		case installReady:
			logging.InfoContext(ctx, logPrefix+" Auto-update: installing now; everything running goes on across it",
				"version", version, "running", d.runningWork())
		}
		u.restartMu.Lock()
		u.mu.Lock()
		if u.ownerDraining || u.exited {
			u.mu.Unlock()
			u.restartMu.Unlock()
			return true // the accepted restart owns the deadline, status and exit
		}
		deadline := u.clock().Add(drainFor)
		u.draining, u.deadline = true, deadline
		u.mu.Unlock()
		d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING, version, detail, deadline.UnixMilli())

		err := d.selfUpdate.Apply(ctx, cliupdate.ApplyRequest{
			Urgency:  selfUrgency(d.selfReq().urgency),
			Deadline: deadline,
			Drain: func(ctx context.Context, deadline time.Time) (int, error) {
				return d.selfDrain(ctx, deadline, kind == installForced, version)
			},
			Shutdown: func() { d.exitForSwap(ctx) },
		})
		if err == nil {
			u.restartMu.Unlock()
			return true // the runtime is stopping for the swap
		}
		hotswap.ReleaseStashes() // the drain's; the binary could not be put in place
		u.mu.Lock()
		u.draining, u.sealed = false, false
		u.mu.Unlock()
		u.restartMu.Unlock()
		if ctx.Err() != nil {
			return true
		}
		if !errors.Is(err, errSelfDrainDeclined) {
			why := fmt.Sprintf("auto-update could not install %s (%v); this daemon keeps serving and tries again later", version, err)
			logging.WarnContext(ctx, logPrefix+" "+why)
			d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_FAILED, version, why, 0)
			return !d.selfSleep(ctx, retry)
		}
		noStashes := errors.Is(err, errNoStashes)
		if kind == installOverdue || kind == installReady || noStashes {
			u.mu.Lock()
			u.overdueRetryAt = u.clock().Add(overdueBackoff(overdueRetry, u.overdueDeclines))
			u.overdueDeclines++
			if noStashes {
				u.quietRetryAt = u.overdueRetryAt
			}
			u.mu.Unlock()
		}
		logging.InfoContext(ctx, logPrefix+" Auto-update waits for the next moment to install", "version", version, "reason", err.Error())
	}
}

// stagedDetail is the STAGED status's detail: when version installs.
func (d *daemonClient) stagedDetail(version string, idle time.Duration) string {
	detail := fmt.Sprintf("%s is downloaded and verified; this daemon keeps serving and installs it at its next quiet moment (no tool call running, no background process the restart would stop, and no activity for %s)", version, idle)
	if d.upgrade.soaking() {
		d.upgrade.mu.Lock()
		until := d.upgrade.soakEnd
		d.upgrade.mu.Unlock()
		detail += "; not before its soak ends at " + until.Format(time.RFC3339)
	}
	if due, ok := d.installDue(); ok {
		detail += ", or sooner, once everything running can go on across the restart; if neither comes by " + due.Format(time.RFC3339) + ", it installs while busy, letting running tool calls finish"
	}
	return detail
}

// restage asks the channel again just before a drain. It returns version, or
// the newer release it staged in its place. ok is false when the runtime
// stopped, or the channel no longer offers anything newer than the running
// build (the caller stages again later). A channel it cannot reach keeps
// version, which is already verified.
func (d *daemonClient) restage(ctx context.Context, version string) (string, bool) {
	newest, err := d.selfUpdate.Stage(ctx)
	switch {
	case err == nil:
		return newest, true
	case ctx.Err() != nil:
		return "", false
	case errors.Is(err, cliupdate.ErrNoUpdate):
		logging.InfoContext(ctx, logPrefix+" Auto-update: the channel no longer offers the staged release; it is not installed",
			"version", version, "reason", err.Error())
		return "", false
	}
	logging.WarnContext(ctx, logPrefix+" Auto-update could not look for a newer release before installing; it installs the staged one",
		"version", version, "error", err)
	return version, true
}

// quiet reports whether nothing is going on: no tool call, no background
// process, and no activity for idle.
func (d *daemonClient) quiet(idle time.Duration) bool {
	return d.runningWork() == 0 && d.backgroundRunning() == 0 && d.upgrade.idleFor() >= idle
}

// mayDrainQuiet reports whether the wait after errNoStashes is over.
func (u *upgradeDrain) mayDrainQuiet() bool {
	now := u.clock()
	u.mu.Lock()
	defer u.mu.Unlock()
	return !now.Before(u.quietRetryAt)
}

// waitForQuiet returns at a quiet moment, when the install is overdue, or
// when a security request's deadline passed first; ok is false on stop or
// when staging must refresh.
func (d *daemonClient) waitForQuiet(ctx context.Context, idle time.Duration, refresh <-chan time.Time) (kind installKind, ok bool) {
	_, _, poll, _ := d.upgrade.durations()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		if d.upgrade.onPoll != nil {
			d.upgrade.onPoll()
		}
		// Refresh wins over quiet/forced: a restart must not install an old
		// staged candidate when a newer security release is available.
		select {
		case <-refresh:
			return installQuiet, false
		case <-d.upgrade.wakeCh():
			return installQuiet, false
		default:
		}
		if d.quiet(idle) && !d.upgrade.soaking() && d.upgrade.mayDrainQuiet() {
			return installQuiet, true
		}
		if d.selfReq().forced(d.upgrade.clock()) {
			return installForced, true
		}
		if d.ready(idle) {
			return installReady, true
		}
		if d.overdue(idle) {
			return installOverdue, true
		}
		select {
		case <-ctx.Done():
			return installQuiet, false
		case <-refresh:
			return installQuiet, false
		case <-d.upgrade.wakeCh():
			return installQuiet, false
		case <-ticker.C:
		}
	}
}

// selfDrain is the Drainer of an update: it lets the running work that cannot
// cross the exec (blockingWork) finish until deadline, then reports DRAINED,
// or declines when work is left and the update may not cut it off. A forced
// update does not wait for background processes. Terminals are still served while it drains, so it declines an
// update that is not forced as soon as somebody has typed in one within the
// quiet idle time and one is open that the swap would end
// (terminalsHoldInstall).
func (d *daemonClient) selfDrain(ctx context.Context, deadline time.Time, forced bool, version string) (int, error) {
	_, _, poll, _ := d.upgrade.durations()
	_, _, idle, _ := d.upgrade.selfDurations()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for {
		if d.upgrade.onPoll != nil {
			d.upgrade.onPoll()
		}
		running, bg := d.blockingWork(), d.backgroundRunning()
		if !forced && d.terminalsHoldInstall(idle) {
			return running, fmt.Errorf("%w: a terminal was used while it drained", errSelfDrainDeclined)
		}
		done := running == 0 && (bg == 0 || forced)
		if done || !d.upgrade.clock().Before(deadline) {
			if !done && !forced {
				return running, fmt.Errorf("%w: work was still running at the drain deadline (%d tool call(s), %d background process(es))", errSelfDrainDeclined, running, bg)
			}
			// Before DRAINED is published: a decline never follows it.
			if err := d.reserveStashes(); err != nil {
				if !forced {
					hotswap.ReleaseStashes()
					return running, fmt.Errorf("%w: %w", errNoStashes, err)
				}
				logging.WarnContext(ctx, logPrefix+" Auto-update: the forced install goes on without all the files its handoff needs; if they cannot be made then either, it is not made", "error", err)
			}
			if err := ctx.Err(); err != nil { // the runtime stops, and swaps nothing
				hotswap.ReleaseStashes()
				return running, err
			}
			detail := "drained: installing " + version + " and restarting in place"
			if running > 0 || bg > 0 {
				detail = fmt.Sprintf("installing %s past the platform's deadline: %d tool call(s) and %d background process(es) are interrupted", version, running, bg)
			}
			d.publishSelf(reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED, version, detail, deadline.UnixMilli())
			return running, nil
		}
		select {
		case <-ctx.Done():
			return running, ctx.Err()
		case <-ticker.C:
		}
	}
}

// swapCommandWait bounds how long the exit for a swap waits for the daemon
// commands still running: short ones (drain_commands.go).
const swapCommandWait = 5 * time.Second

// exitForSwap stops the runtime for the exec, with the new binary in place.
// Until here the daemon served what a drain admits: reading a file, terminals.
// A runtime somebody stopped meanwhile stays stopped; the next start runs the
// new binary.
func (d *daemonClient) exitForSwap(ctx context.Context) {
	u := &d.upgrade
	_, _, poll, _ := u.durations()
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	for limit := u.clock().Add(swapCommandWait); !u.seal(!u.clock().Before(limit)); {
		if u.onPoll != nil {
			u.onPoll()
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	if ctx.Err() != nil {
		return
	}
	// The terminals go on in the next image from where their output was sent.
	d.finishSessions(cmp.Or(u.outputWait, lastOutputWait))
	if ctx.Err() != nil {
		return
	}
	u.selfUpdateExit()
}

// selfUpdateConfirm is called whenever the gateway accepts this daemon: a
// binary that was just swapped in is healthy.
func (d *daemonClient) selfUpdateConfirm() {
	if d.selfUpdate != nil {
		d.selfUpdate.Confirm()
	}
}
