// Copyright (c) 2026 Reliant Labs
package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// Background processes across a self-update.
//
// An auto-updating daemon installs a release by exec'ing the new binary in
// its own process: the pid stays, so the commands it started are still its
// children. Each is started as a hotswap.Child, whose output pipes and exit
// status can move to the next image:
//
//  1. Hand off (HandOff, inside the exec itself): this image stops reading
//     and waiting for it, and journals the lines it read. Its pipes, pid and
//     unterminated last lines go into the handoff. What cannot cross is
//     stopped, as at any restart: a credentials-none command when the next
//     image cannot keep its sandbox alive (hotswap.CanHandOver).
//  2. Take over (BackgroundJournal.Install, in the next image): it keeps its
//     id, output and sequence numbers, is read on from the same pipes, reaped
//     for its real exit status, and can be killed.
//
// Nothing else changes: a normal stop kills them all (KillAllRunning), and
// after a crash the pipes break under them. An older release hands its
// processes over differently: background_legacy.go.

// EnableHandOver makes the processes started from now on ones a self-update
// can hand to the next image. A no-op where that cannot work (Windows).
func (m *BackgroundManager) EnableHandOver() {
	m.mu.Lock()
	m.handsOver = hotswap.Supported
	m.mu.Unlock()
}

// SurvivesSelfUpdate reports whether the process keeps running across this
// daemon restarting in place. A process that is not running answers false.
func (p *BackgroundProcess) SurvivesSelfUpdate() bool {
	return (p.crosses || p.fileOut != nil) && p.StatusSafe() == "running"
}

// HoldsSelfUpdate reports whether a self-update waits for the process: it runs,
// and the restart would stop it. One that survived its SIGKILL does not: no
// stop ends it, and a wait for it may never end.
func (p *BackgroundProcess) HoldsSelfUpdate() bool {
	return p.StatusSafe() == "running" && !p.SurvivesSelfUpdate() && !p.survivedKill.Load()
}

// attachOutput gives cmd its output: pipes hotswap.Child reads when the
// process is to survive a self-update, returned for the caller to watch or
// close, else the pipes os/exec makes and copies from.
func (m *BackgroundManager) attachOutput(process *BackgroundProcess, cmd *exec.Cmd) *hotswap.Pipes {
	process.bindOutput()
	m.mu.RLock()
	handsOver := m.handsOver
	m.mu.RUnlock()
	if handsOver {
		pipes, err := hotswap.Attach(cmd)
		if err == nil {
			return pipes
		}
		logging.Warn("Background process output pipes could not be made; it will not survive a self-update", "id", process.ID, "error", err)
	}
	cmd.Stdout, cmd.Stderr = process.outputs[0], process.outputs[1]
	cmd.WaitDelay = BackgroundWaitDelay
	return nil
}

// bindOutput makes the writers that turn the process's output into lines.
func (p *BackgroundProcess) bindOutput() {
	p.outputs = [2]*outputLineWriter{
		{process: p, buffer: p.stdout, outputType: "stdout"},
		{process: p, buffer: p.stderr, outputType: "stderr"},
	}
}

// flushProcessOutput journals the process's output lines not journaled yet. It
// reports whether the journal now has every line the process has produced: a
// write that failed leaves the rest unjournaled, and the caller keeps what the
// lines can still be recovered from.
func (m *BackgroundManager) flushProcessOutput(process *BackgroundProcess) bool {
	process.flushMu.Lock()
	defer process.flushMu.Unlock()
	process.flushedSeq.Store(m.flushNewOutputLines(process, process.flushedSeq.Load()))
	process.outputMu.RLock()
	defer process.outputMu.RUnlock()
	return process.flushedSeq.Load() >= process.outputSeq
}

// ErrRestartingForUpdate refuses a background process while the daemon hands
// its processes to the next image of itself: the command is not started, and
// starting it again once the daemon is back works.
var ErrRestartingForUpdate = errors.New("the daemon is restarting for an update; start the command again once it is back")

// ErrStoppedForUpdate is a background process that ran for a moment and was
// stopped, because its start had not finished when the daemon handed its
// processes to the next image of itself.
var ErrStoppedForUpdate = errors.New("the daemon is restarting for an update and stopped this command while it was still starting: " +
	"it did not finish, but may have done part of its work. Check that before you start it again once the daemon is back")

// survivedUpdateStop is ErrStoppedForUpdate for a process that outlived the
// stop: it is ErrSurvivedKill as well.
type survivedUpdateStop struct{}

func (survivedUpdateStop) Error() string {
	return "the daemon is restarting for an update and tried to stop this command while it was still starting: " +
		ErrSurvivedKill.Error() + ". Check that before you start it again once the daemon is back"
}

func (survivedUpdateStop) Is(target error) bool {
	return target == ErrStoppedForUpdate || target == ErrSurvivedKill
}

// startGate admits new background processes, and closes for a handoff: a
// closed gate refuses them (ErrRestartingForUpdate), and closing waits for
// every start already admitted to register (and journal) its process, so the
// handoff's snapshot holds every process that will outlive this image.
type startGate struct {
	mu       sync.Mutex
	cond     *sync.Cond
	closed   bool
	inFlight int
	// starting are the processes that run and are not registered yet. expired
	// says that close has stopped waiting for them.
	starting map[*BackgroundProcess]struct{}
	expired  bool
	// closedC closes when the gate closes; a test's signal.
	closedC chan struct{}
}

func (g *startGate) init() {
	if g.cond == nil {
		g.cond = sync.NewCond(&g.mu)
		g.closedC = make(chan struct{})
	}
}

// admit counts a start in, unless the gate is closed; done counts it out.
func (g *startGate) admit() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	if g.closed {
		return false
	}
	g.inFlight++
	return true
}

func (g *startGate) done() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight--
	if g.inFlight == 0 {
		g.cond.Broadcast()
	}
}

// started says that an admitted start's process runs, and registered that a
// handoff finds it among the manager's. One that starts once close has stopped
// waiting is tooLate, and its start stops it.
func (g *startGate) started(process *BackgroundProcess) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.expired {
		process.tooLate.Store(true)
		return
	}
	if g.starting == nil {
		g.starting = make(map[*BackgroundProcess]struct{})
	}
	g.starting[process] = struct{}{}
}

func (g *startGate) registered(process *BackgroundProcess) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.starting, process)
}

// startGateWait bounds how long close waits: a start stuck in the kernel must
// not hold an update back for good. A variable for the tests.
var startGateWait = 30 * time.Second

// close refuses new starts and waits for the admitted ones to finish. It
// returns the processes that run and were not registered within startGateWait:
// they are tooLate, and the caller stops them, since after the exec nobody
// would know of them. A start still in the kernel by then has none to return,
// though its child may exist: Start says so only once that runs the command.
// It stops its own if Start returns before the exec. If not, the command may
// begin after it, and nobody knows of it.
func (g *startGate) close() (left []*BackgroundProcess) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	if !g.closed {
		g.closed = true
		close(g.closedC)
	}
	over := false
	defer time.AfterFunc(startGateWait, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		over = true
		g.cond.Broadcast()
	}).Stop()
	for g.inFlight > 0 && !over {
		g.cond.Wait()
	}
	if g.inFlight == 0 {
		return nil
	}
	g.expired = true
	for process := range g.starting {
		process.tooLate.Store(true)
		left = append(left, process)
	}
	clear(g.starting)
	logging.Warn("A background process start did not finish; the update does not wait for it", "starts", g.inFlight, "stopping", len(left))
	return left
}

// reopen admits starts again.
func (g *startGate) reopen() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	g.expired = false
	if g.closed {
		g.closed = false
		g.closedC = make(chan struct{})
	}
}

// closedSignal closes once the gate is closed.
func (g *startGate) closedSignal() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	return g.closedC
}

// handoffMeta is what a handed-over background process carries besides its
// descriptors.
type handoffMeta struct {
	Record journalRecord `json:"record"`
	// Partial are the unterminated last lines read so far, stdout's and
	// stderr's.
	Partial [2][]byte `json:"partial"`
	// FlushedSeq is the last line the journal has.
	FlushedSeq int64 `json:"flushed_seq"`
}

// fileLines is the handoff's descriptor of every line the process has written,
// one JSON line each. The journal keeps only the end of a long output.
const fileLines = "lines"

// HandOff is hotswap.Owner: it hands every running process that can cross to
// the next image and stops the others. New processes are refused from here on
// (ErrRestartingForUpdate): the exec leaves the gate closed, and takeBack
// reopens it. HandOff does not wait for the journal without a limit; what the
// journal has not taken by then may be lost. The exec itself still waits for a
// thread the kernel cannot interrupt, such as one stuck in a disk write.
func (m *BackgroundManager) HandOff(canTake bool) (procs []hotswap.Process, takeBack func()) {
	// Before the snapshot, so no process can be registered after it but one
	// that is tooLate.
	left := m.starts.close()

	m.persistenceMu.RLock()
	cb := m.persistenceCallback
	m.persistenceMu.RUnlock()

	m.mu.RLock()
	candidates := make([]*BackgroundProcess, 0, len(m.processes))
	for _, process := range m.processes {
		candidates = append(candidates, process)
	}
	m.mu.RUnlock()

	// First what is slow: stopping one takes up to KillGraceTimeout, and a
	// frozen process's output is read by nobody until the next image runs.
	var stop []string
	var cross, legacy []*BackgroundProcess
	for _, process := range candidates {
		switch {
		case process.StatusSafe() != "running":
		case process.tooLate.Load(): // stopped below, or by its start
		case process.child != nil && canTake && hotswap.CanHandOver(process.GetPID()):
			cross = append(cross, process)
		case process.fileOut != nil && cb != nil && cb.OnHandOff != nil:
			legacy = append(legacy, process)
		default:
			stop = append(stop, process.ID)
		}
	}
	var handed []*BackgroundProcess
	for _, process := range legacy {
		if handedOff, ended := m.handOff(process, cb); handedOff {
			handed = append(handed, process)
		} else if !ended {
			stop = append(stop, process.ID)
		}
	}
	lateStopped := make(chan bool, 1)
	go func() { lateStopped <- concurrently(len(left), func(i int) { _ = left[i].stopTooLate() }) }()
	m.killConcurrently(stop, updateStopNote, "Failed to stop background process before a self-update")
	if !<-lateStopped {
		logging.Warn("A background process whose start did not finish was not seen to stop before a self-update")
	}

	// One that has just ended may still be journaling its end, which the exec
	// would cut off. One that survived its kill never gets there.
	ending, stopWaiting := context.WithTimeout(context.Background(), KillGraceTimeout)
	defer stopWaiting()
	for _, process := range candidates {
		if process.StatusSafe() != "running" {
			process.awaitEnd(ending)
		}
	}

	// Time of its own: the wait above may have been for one that never ends.
	freezing, stopFreezing := context.WithTimeout(context.Background(), KillGraceTimeout)
	defer stopFreezing()
	var frozen []*BackgroundProcess
	for _, process := range cross {
		p, ok := process.child.Freeze()
		if !ok {
			// It just ended: its waiter reports it before this image goes.
			process.awaitEnd(freezing)
			continue
		}
		m.describe(freezing, process, &p)
		frozen = append(frozen, process)
		procs = append(procs, p)
	}
	if n := len(procs) + len(handed); n > 0 {
		logging.Info("Background processes handed off to the next daemon image", "count", n)
	}
	return procs, func() {
		for i, process := range frozen {
			if lines := procs[i].Files[fileLines]; lines != nil {
				_ = lines.Close()
			}
			process.child = process.child.Thaw(process.outputs[0], process.outputs[1])
			go m.waitForProcess(process, process.child.Wait)
		}
		for _, process := range handed {
			m.undoHandOff(process)
		}
		m.starts.reopen()
	}
}

// HandOffStashes is how many files HandOff would stash output in now
// (hotswap.ReserveStashes): one for each process it hands over (describe).
func (m *BackgroundManager) HandOffStashes() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, process := range m.processes {
		if process.crosses && !process.tooLate.Load() && process.StatusSafe() == "running" {
			n++
		}
	}
	return n
}

// closedBy reports whether ch closes before ctx ends.
func closedBy(ctx context.Context, ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-ctx.Done():
	}
	select {
	case <-ch: // both, and select picks either
		return true
	default:
		return false
	}
}

// awaitEnd waits until ctx ends for a process that is over to be journaled.
func (p *BackgroundProcess) awaitEnd(ctx context.Context) {
	if !closedBy(ctx, p.done) {
		logging.WarnContext(ctx, "A background process did not finish ending before a self-update: "+
			"it may be reported lost after it, without its last output", "id", p.ID)
	}
}

// describe journals a frozen process's lines, until ctx ends, and fills in its
// handoff, which has every line whatever the journal took.
func (m *BackgroundManager) describe(ctx context.Context, process *BackgroundProcess, p *hotswap.Process) {
	journaled := make(chan struct{})
	go func() {
		defer close(journaled)
		m.flushProcessOutput(process)
	}()
	if !closedBy(ctx, journaled) {
		logging.WarnContext(ctx, "The last output of a background process was not journaled before a self-update; the next daemon image is given it", "id", process.ID)
	}
	meta := handoffMeta{
		Record:     recordOf(process),
		Partial:    [2][]byte{process.outputs[0].partial, process.outputs[1].partial},
		FlushedSeq: process.flushedSeq.Load(),
	}
	var err error
	p.Kind, p.ID = hotswap.KindBackground, process.ID
	if p.Meta, err = json.Marshal(meta); err != nil {
		logging.WarnContext(ctx, "Background process handed off without its record", "id", process.ID, "error", err)
	}
	var buf bytes.Buffer
	process.outputMu.RLock()
	err = encodeLines(&buf, process.combinedOutput)
	process.outputMu.RUnlock()
	if err != nil {
		logging.WarnContext(ctx, "Background process handed off with its journaled output only", "id", process.ID, "error", err)
		return
	}
	p.Stash(fileLines, buf.Bytes())
}

// takeOver registers a process the previous image handed over, under its own
// id with its output so far, and reads on; resumeAdopted waits for it once the
// journal is the manager's persistence. journaled is its output as the journal
// has it. On an error the process is stopped, and its record, still "running",
// says it was lost.
func (m *BackgroundManager) takeOver(p hotswap.Process, journaled []OutputLineWithSeq) (*BackgroundProcess, error) {
	var meta handoffMeta
	if err := json.Unmarshal(p.Meta, &meta); err != nil {
		hotswap.Abandon(p)
		return nil, err
	}
	lines := journaled
	if raw, err := p.ReadStash(fileLines); err == nil {
		lines = decodeLines(bytes.NewReader(raw))
	}
	var seq int64
	if n := len(lines); n > 0 {
		seq = lines[n-1].Sequence
	}
	process := m.runningProcess(meta.Record, lines, seq)
	process.flushedSeq.Store(min(meta.FlushedSeq, seq))
	process.bindOutput()
	for i, partial := range meta.Partial {
		process.outputs[i].partial = partial
	}
	child, err := hotswap.AdoptChild(p, process.outputs[0], process.outputs[1], BackgroundWaitDelay)
	if err != nil {
		return nil, err
	}
	process.child, process.crosses = child, hotswap.CanHandOver(p.PID)
	process.cmd = &exec.Cmd{Process: child.Process()}
	process.cancelFunc = func() { _ = child.Process().Kill() }
	process.identity = osutil.ProcessIdentity{PGID: meta.Record.PGID, Start: p.Start}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.processes[process.ID] = process
	m.adopted = append(m.adopted, process)
	return process, nil
}

// AdoptChildOptions is a running foreground command to go on as a background
// process.
type AdoptChildOptions struct {
	Child *hotswap.Child
	Cmd   *exec.Cmd
	Tree  *proctree.Tree
	// Stdout and Stderr are the child's sinks, holding its output so far.
	Stdout, Stderr *bytes.Buffer
	Activity       *OutputActivity
	StartTime      time.Time

	Command, WorkingDir string
	ChatID, ThreadID    string
	Credentials         string // see BackgroundProcess
	KeepAlive           bool
	PRReceipt           string // see BackgroundProcess
}

// AdoptChild makes a foreground command that runs as a hotswap.Child a
// background process, which crosses a self-update like one started as such. On
// an error the command is still the caller's, and its Child as it was.
//
// Otherwise the caller must call record, once: it journals the process, and
// takes as long as the disk does. So not under a lock that a drain or a handoff
// needs. A process the journal does not take is a background process all the
// same; only a restarted daemon will not know it.
func (m *BackgroundManager) AdoptChild(opts AdoptChildOptions) (process *BackgroundProcess, record func(), err error) {
	if !m.starts.admit() {
		return nil, nil, ErrRestartingForUpdate
	}
	// Held until record is through: a handoff waits for it, but not for ever
	// (startGateWait), and has the process either way.
	if _, ok := opts.Child.Freeze(); !ok {
		m.starts.done()
		return nil, nil, errors.New("the command has just ended")
	}
	pid := opts.Child.PID()
	process = &BackgroundProcess{
		ID:             uuid.New().String(),
		Command:        opts.Command,
		Status:         "running",
		StartTime:      opts.StartTime,
		WorkingDir:     opts.WorkingDir,
		ChatID:         opts.ChatID,
		ThreadID:       opts.ThreadID,
		Credentials:    opts.Credentials,
		KeepAlive:      opts.KeepAlive,
		prReceipt:      opts.PRReceipt,
		activity:       opts.Activity,
		cmd:            opts.Cmd,
		tree:           opts.Tree,
		stdout:         &bytes.Buffer{},
		stderr:         &bytes.Buffer{},
		combinedOutput: make([]OutputLineWithSeq, 0),
		done:           make(chan struct{}),
		subscribers:    make(map[string]chan OutputLineWithSeq),
		cancelFunc: func() {
			if err := terminateProcessGroup(pid); err != nil {
				_ = opts.Child.Process().Kill()
			}
		},
		crosses: hotswap.CanHandOver(pid),
	}
	process.oomSnap = bgMemReader.SnapshotOOMKills()
	process.identity, _ = osutil.IdentifyProcess(pid)
	process.bindOutput()
	_, _ = process.outputs[0].Write(opts.Stdout.Bytes())
	_, _ = process.outputs[1].Write(opts.Stderr.Bytes())
	process.child = opts.Child.Thaw(process.outputs[0], process.outputs[1])
	process.recording.Add(1)
	m.register(process)
	go m.waitForProcess(process, process.child.Wait)
	return process, func() {
		defer m.starts.done()
		defer process.recording.Done()
		m.recordAdopted(process)
	}, nil
}

// resumeAdopted starts waiting for and journaling the processes taken over
// since the last call.
func (m *BackgroundManager) resumeAdopted() {
	m.mu.Lock()
	adopted := m.adopted
	m.adopted = nil
	m.mu.Unlock()
	m.persistenceMu.RLock()
	flush := m.persistenceCallback != nil && m.persistenceCallback.OnOutput != nil
	m.persistenceMu.RUnlock()
	for _, process := range adopted {
		if process.child != nil {
			go m.waitForProcess(process, process.child.Wait)
		} else {
			process.fileOut.startTailing()
			m.watchFileProcess(process, reapAdopted(process.cmd.Process))
		}
		if flush {
			go m.flushOutput(process)
		}
		logging.Info("Took over a background process from the previous daemon image",
			"id", process.ID, "pid", process.GetPID(), "command", process.Command)
	}
}

// runningProcess is rec as a process still running in this image: what
// restoredProcess restores, with its cgroup and accounting taken back.
func (m *BackgroundManager) runningProcess(rec journalRecord, lines []OutputLineWithSeq, seq int64) *BackgroundProcess {
	process := restoredProcess(rec, lines, seq)
	process.Status, process.EndTime, process.ExitCode = "running", nil, nil
	process.done = make(chan struct{})
	process.tree = proctree.Default().Reattach(rec.PID, rec.Cgroup, proctree.Owner{ChatID: rec.ChatID, Command: rec.Command})
	// A credsandbox init is undumpable: the ledger the old image kept of what
	// it holds went with that image, so enter it again from the journal.
	process.tree.Reaccount(rec.Footprint)
	process.activity = NewOutputActivity(m.now)
	process.oomSnap = bgMemReader.SnapshotOOMKills()
	return process
}

// updateStopNote is what a process a self-update could not hand off says.
const updateStopNote = "[reliant] Stopped this background process: the daemon is restarting into a new release, " +
	"and this process could not be handed over to it. " +
	"Its work did not finish; re-run it once the machine is back if you still need its result."

// killConcurrently kills ids at once, each noting why (StopProcess): each kill
// waits up to KillGraceTimeout, and they are independent (KillAllRunning). One
// that is still journaling its kill long after that is not waited for.
func (m *BackgroundManager) killConcurrently(ids []string, note, failure string) {
	if !concurrently(len(ids), func(i int) {
		if err := m.StopProcess(ids[i], note); err != nil {
			logging.Warn(failure, "id", ids[i], "error", err)
		}
	}) {
		logging.Warn(failure, "ids", ids, "error", context.DeadlineExceeded)
	}
}

// concurrently runs stop for 0 to n-1 at once, and reports whether all of them
// returned within twice what stopping one process may take.
func concurrently(n int, stop func(i int)) bool {
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stop(i)
		}()
	}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		wg.Wait()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*(KillGraceTimeout+killSettleTimeout))
	defer cancel()
	return closedBy(ctx, stopped)
}

// stopTooLate stops a process whose start is still under way, so it is not
// StopProcess's to find, nor is its end reported before that start goes on. It
// returns what that start answers: nil when there was nothing to stop, as a
// command that was over is reported as it ended. The handoff and the start may
// both call it: the first stops it, the other waits.
func (p *BackgroundProcess) stopTooLate() error {
	p.stopLate.Do(p.stopStarting)
	switch {
	case !p.stopping.Load():
		return nil
	case p.survivedKill.Load():
		return survivedUpdateStop{}
	}
	return ErrStoppedForUpdate
}

func (p *BackgroundProcess) stopStarting() {
	pid := p.cmd.Process.Pid
	p.outputMu.RLock()
	w := &groupWatch{pgid: pid, members: p.survivors, listable: true}
	p.outputMu.RUnlock()
	// The group is the command's while its leader is not reaped, and after
	// that while a process it left is still in it (StopProcess).
	if id, ok := osutil.IdentifyProcess(pid); ok && id.Start == p.identity.Start {
		w = watchGroup(pid)
	}
	unidentified := p.identity.Start == 0 // the leader's own handle still reaches it
	if !w.alive() && !p.tree.Populated() && !unidentified {
		return
	}
	p.outputMu.Lock()
	p.stopNote = updateStopNote
	p.outputMu.Unlock()
	p.stopping.Store(true)
	logging.Info("Stopping a background process whose start did not finish before a self-update", "id", p.ID, "pid", pid)
	if !stopTree(w, p.tree, nil, nil) || p.tree.Populated() {
		p.survivedKill.Store(true)
		logging.Warn("Process group survived SIGKILL", "id", p.ID, "pgid", pid)
	}
	p.cancelFunc()
}
