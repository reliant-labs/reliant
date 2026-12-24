// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/terminal"
)

// Terminal sessions across a self-update, from the runtime's side
// (internal/terminal/handoff.go has the handoff itself). The runtime that
// stops for the swap leaves its sessions running (keepsTerminals), the exec
// hands them over, and the next runtime has them before it registers with the
// gateway: a subscribe can follow the registration at once.
//
// Only a daemon that dials the gateway does this. In server mode the gateway
// dials in, and the sessions end with every stream, as they always have.

// terminalClaimWait is how long a session that crossed a swap waits for a
// subscribe, once a stream is registered. A browser that closed meanwhile said
// so with a terminal.close that found no daemon.
const terminalClaimWait = 3 * time.Minute

// keptTerminals is the manager of a runtime that stopped with its sessions
// running, for the next runtime of this process if the exec fails.
var keptTerminals atomic.Pointer[terminal.Manager]

// installTerminals makes the runtime's terminal manager, with the sessions of
// the previous image or runtime. Nothing between it and run may fail: until it
// runs, a start that fails leaves them for a revert to pass on.
func installTerminals(serverMode bool) {
	if serverMode {
		SetTerminalManager(terminal.NewManager())
		return
	}
	tm := keptTerminals.Swap(nil)
	if tm == nil {
		tm = terminal.NewManager()
	}
	tm.Resume()
	hotswap.SetOwner(hotswap.KindTerminal, tm) // before it takes any
	tm.AdoptInherited()
	SetTerminalManager(tm)
}

// keepsTerminals reports whether the sessions outlive this runtime: it stops
// for a self-update, or it is an updated binary no gateway ever accepted, and
// the previous one is put back with them (cmd's swappedDaemon.revertOn). When
// neither exec happens the process exits, and the sessions end with it.
func (d *daemonClient) keepsTerminals(stopped bool) bool {
	if d.bootCfg.ServerMode {
		return false
	}
	return d.upgrade.selfExiting() || !stopped && hotswap.Swapped() && !d.registered.hasFired()
}

// endTerminals closes the sessions, or leaves them running for the next image
// or runtime. stopped: the runtime was told to stop.
func (d *daemonClient) endTerminals(stopped bool) {
	tm := terminalManager()
	if tm == nil {
		return
	}
	if !d.keepsTerminals(stopped) {
		tm.Cleanup()
		return
	}
	tm.Suspend()
	keptTerminals.Store(tm)
}

// closeUnclaimedTerminals ends the sessions that crossed a swap and that
// nobody has subscribed to by terminalClaimWait after s registered. When s
// ends first, the next stream starts the wait over. No other session is ever
// closed for having no subscriber.
func (d *daemonClient) closeUnclaimedTerminals(ctx context.Context, s *gatewaySession) {
	tm := terminalManager()
	if tm == nil || !tm.HasUnclaimed() {
		return
	}
	wait := d.terminalClaimWait
	if wait <= 0 {
		wait = terminalClaimWait
	}
	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-s.done:
		case <-timer.C:
			tm.CloseUnclaimed()
		}
	}()
	logging.InfoContext(ctx, logPrefix+" Terminal sessions that crossed the update wait for their browsers", "for", wait.String())
}

// terminalsHoldInstall reports whether a terminal that would end at a
// self-update was used within idle. One that crosses it never holds one back.
func (d *daemonClient) terminalsHoldInstall(idle time.Duration) bool {
	return d.upgrade.terminalIdleFor() < idle && d.terminalsWouldEnd()
}

func (d *daemonClient) terminalsWouldEnd() bool {
	if d.upgrade.terminalsEnd != nil {
		return d.upgrade.terminalsEnd()
	}
	tm := terminalManager()
	if tm == nil {
		return false
	}
	for _, s := range tm.ListSessions() {
		if d.bootCfg.ServerMode || !s.SurvivesSelfUpdate() {
			return true
		}
	}
	return false
}
