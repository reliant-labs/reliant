// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
)

// An ordinary stop (SIGTERM, Ctrl+C) and the commands of the calls in flight.
//
// The command of a tool call, and one the server sends as exec.run
// (run_with_secrets, a connector's run_command), is a process of its own and
// would outlive the daemon, with nobody left to read its output or stop it. So
// the stop ends them, as a cancel does: SIGTERM, and SIGKILL after
// daemon.ExecGraceDelay. Who ended a command is settled under one lock per call
// (daemon.CallEnd): one that ended by itself keeps its result.
//
// A call the stop ended has no result. Its running marker (result_outbox_store.go)
// stays, and the next start answers DAEMON_RESTARTED from it: outcome unknown.
// An exec.run has no marker. It fails, on the stream if that is still open; the
// gateway reports the dropped connection otherwise.
//
// A self-update is not a stop: it hands the commands to the next image
// (carried_calls.go). Background commands are ended by their manager
// (shell.BackgroundManager.KillAllRunning).

// How long a stop takes over them at most; daemonShutdownGrace bounds all of it.
// Variables for the tests.
var (
	// stopMarkersWithin is what the disk gets: the commands are ended after it
	// whether or not it answered.
	stopMarkersWithin = time.Second
	// stopCommandsWithin is for everything: the markers, the grace of a command
	// that ignores SIGTERM, and a moment to settle.
	stopCommandsWithin = 5 * time.Second
)

const stopPoll = 10 * time.Millisecond

// errEndedByStop is an exec.run's answer when a stop ended its command.
var errEndedByStop = errors.New("the machine's daemon was stopped while this command ran, and ended it; its outcome is unknown: verify its effects before running it again")

// execRuns are the exec.run commands being handled. The zero value is ready.
type execRuns struct {
	mu   sync.Mutex
	runs map[*execRun]struct{}
}

type execRun struct {
	end  *daemon.CallEnd
	done chan struct{} // closed once it is answered
}

// begin registers the exec.run that ctx, which cancel ends, belongs to. The
// returned done takes it out again.
func (x *execRuns) begin(ctx context.Context, cancel context.CancelFunc) (r *execRun, done func()) {
	r = &execRun{end: daemon.NewCallEnd(ctx, cancel), done: make(chan struct{})}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.runs == nil {
		x.runs = make(map[*execRun]struct{})
	}
	x.runs[r] = struct{}{}
	return r, func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		delete(x.runs, r)
		close(r.done)
	}
}

func (x *execRuns) all() []*execRun {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make([]*execRun, 0, len(x.runs))
	for r := range x.runs {
		out = append(out, r)
	}
	return out
}

// runningClient is the client of the runtime this process runs, or ran last: a
// stop can come after Start has returned for an update that is then not made.
var runningClient atomic.Pointer[daemonClient]

// EndCommands ends the commands of the calls in flight of a runtime that has
// stopped by itself: for an update, when the daemon was then told to stop, or
// because its sign-in was denied, before another runtime starts. That one has a
// client of its own and admits calls again.
func EndCommands() {
	if d := runningClient.Load(); d != nil {
		d.endCommands()
	}
}

// CommandsNotEnded is how many calls' commands a daemon that exits now leaves
// running.
func CommandsNotEnded() int {
	d := runningClient.Load()
	if d == nil {
		return 0
	}
	n := 0
	for _, c := range d.calls.all() {
		if c.end.Running() {
			n++
		}
	}
	for _, r := range d.execs.all() {
		if r.end.Running() {
			n++
		}
	}
	return n
}

// endCommandsAtStop ends the commands of the calls in flight once ctx, the
// runtime's, is done because of a stop: parent, the caller's, is. The runtime
// also stops by itself, for an update above all. It works beside the closing of
// the streams, and ended closes when it is through.
func (d *daemonClient) endCommandsAtStop(parent, ctx context.Context) (ended <-chan struct{}) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		if parent.Err() != nil {
			d.endCommands()
		}
	}()
	return done
}

// endCommands ends the commands of the calls in flight and waits for their end,
// stopCommandsWithin at most. It may run again: a call is ended once.
func (d *daemonClient) endCommands() {
	// No call and no command is admitted from here on.
	d.upgrade.mu.Lock()
	d.upgrade.stopping = true
	d.upgrade.mu.Unlock()
	hotswap.AwaitNoSwap() // until then they may be about to go on in the next image
	overdue := time.NewTimer(stopCommandsWithin)
	defer overdue.Stop()

	calls := d.calls.all()
	// Those an update that was not made gave back to a runtime that has stopped.
	returned := hotswap.Take(hotswap.KindCall)
	ids := make([]string, 0, len(calls)+len(returned))
	for _, c := range calls {
		ids = append(ids, c.req.GetRequestId())
	}
	for _, p := range returned {
		ids = append(ids, p.ID)
	}
	failed := d.results.refreshMarkers(ids, stopMarkersWithin)

	var waitFor []<-chan struct{}
	endedCalls := map[string]bool{}
	for _, c := range calls {
		ended, wait := c.end.Stop(c.carry.Resuming())
		endedCalls[c.req.GetRequestId()] = ended
		if wait {
			waitFor = append(waitFor, c.done)
		}
	}
	for _, p := range returned {
		endedCalls[p.ID] = true
		waitFor = append(waitFor, endReturned(p))
	}
	execs := 0
	for _, r := range d.execs.all() {
		ended, wait := r.end.Stop(false)
		if ended {
			execs++
		}
		if wait {
			waitFor = append(waitFor, r.done)
		}
	}
	logStop(endedCalls, execs, failed)

	for _, done := range waitFor {
		select {
		case <-done:
		case <-overdue.C:
			logging.Warn(logPrefix+" The commands of the calls in flight did not all end in time", "within", stopCommandsWithin.String())
			return
		}
	}
	// A shell that is gone can leave a child that ignores SIGTERM: it is killed
	// after its grace, by this process.
	poll := time.NewTicker(stopPoll)
	defer poll.Stop()
	for osutil.CancelsInGrace() > 0 {
		select {
		case <-poll.C:
		case <-overdue.C:
			logging.Warn(logPrefix+" A stopped command's children did not all end in time", "within", stopCommandsWithin.String())
			return
		}
	}
}

// endReturned ends the command of a call that nobody took back.
func endReturned(p hotswap.Process) <-chan struct{} {
	var h callHandoff
	_ = json.Unmarshal(p.Meta, &h) // without it the command has no cgroup to be ended through
	p.Meta = h.Command
	done := make(chan struct{})
	go func() { defer close(done); daemon.EndCommand(p) }()
	return done
}

// logStop says what the stop ended, and, in one line, for how many of those the
// marker's time could not be set. A marker that is gone is only worth a word
// when the call has no result of its own instead.
func logStop(ended map[string]bool, execs int, failed map[string]error) {
	calls, unset := 0, 0
	var first error
	for id, stopped := range ended {
		if stopped {
			calls++
		}
		if err := failed[id]; err != nil && (stopped || !errors.Is(err, fs.ErrNotExist)) {
			unset++
			first = err
		}
	}
	if calls+execs > 0 {
		logging.Info(logPrefix+" Ending the commands of the calls in flight", "tool_calls", calls, "exec_runs", execs)
	}
	if unset > 0 {
		logging.Warn(logPrefix+" Could not renew the running markers of all calls: one that has run for long may be answered as unknown after the next start",
			"count", unset, "error", first)
	}
}
