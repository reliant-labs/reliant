// Copyright (c) 2026 Reliant Labs
package shell

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
)

// Processes an older daemon image started and handed over.
//
// Releases before the descriptor handoff (background_survive.go) gave a
// process files for its output, <journal>/<id>.stdout and <id>.stderr, and
// named it in the journal with the offsets to read on from. This image starts
// none like that: a command that opens its own output by name (`echo x >
// /dev/stdout`) truncates such a file and loses what it had written. But the
// update from such a release hands them to this image, which adopts them, and
// a revert to it hands them back the same way.
//
// A process that exits between the handoff and the exec is left a zombie,
// exit status and files intact, for the next image: which image may reap it
// is decided under its ownership lock (handoffState).

// ownership is who may reap a file-backed process and remove its output
// files: this image, or the next one across a self-update's exec.
type ownership int

const (
	// owned: this image tails the process and, once it exits, reaps it.
	owned ownership = iota
	// handingOff: HandOff is reading its output to hand it on.
	handingOff
	// handedOff: the journal names it for the next image to adopt.
	handedOff
	// reaping: this image saw it exit while it owned it, and reaps it.
	reaping
)

// handoffState is a file-backed process's ownership, which decides, under one
// lock, between this image reaping it and handing it to the next image. Only
// owned becomes reaping, and only reaping removes the output files
// (waitForFileProcess). A process that exits while handing off or handed off
// is left a zombie, exit status and files intact, for the next image: its
// waiter parks, and only an undo (the exec did not happen) restarts it.
type handoffState struct {
	mu     sync.Mutex
	state  ownership
	parked bool         // the waiter saw the exit while not owned, and returned
	reap   func() error // collects the exit status; the waiter's, kept for a restart
	// parkedC closes when the waiter parks during this handoff (made by
	// begin): the moment the image has decided, for good, not to reap.
	parkedC chan struct{}
	// reaps counts the times this image went on to reap the process: at
	// most one, since only owned becomes reaping and nothing leaves reaping.
	reaps int
}

// reapCount is how many times this image reaped (or is reaping) the process.
func (h *handoffState) reapCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reaps
}

// parkedSignal is closed once the waiter parked during the current handoff;
// nil when no handoff began.
func (h *handoffState) parkedSignal() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.parkedC
}

// mayReap is the waiter's question once the process exited: true moves it
// from owned to reaping; otherwise the waiter parks.
func (h *handoffState) mayReap() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state == owned {
		h.state = reaping
		h.reaps++
		return true
	}
	if !h.parked {
		h.parked = true
		if h.parkedC != nil {
			close(h.parkedC)
		}
	}
	return false
}

// begin starts a handoff of an owned process: false once this image reaps it.
func (h *handoffState) begin() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != owned {
		return false
	}
	h.state = handingOff
	h.parkedC = make(chan struct{})
	return true
}

// commit marks the handoff journaled.
func (h *handoffState) commit() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state == handingOff {
		h.state = handedOff
	}
}

// undo takes a handoff back, the exec not having happened: the process is
// this image's again. It returns the reap to restart when the waiter parked
// meanwhile (the process exited), else nil.
func (h *handoffState) undo() func() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state != handingOff && h.state != handedOff {
		return nil
	}
	h.state = owned
	if !h.parked {
		return nil
	}
	h.parked = false
	return h.reap
}

// watchFileProcess starts waiting for a file-backed process, which reap
// collects the exit status of (cmd.Wait, or os.Process.Wait for an adopted
// process).
func (m *BackgroundManager) watchFileProcess(process *BackgroundProcess, reap func() error) {
	process.handoff.mu.Lock()
	process.handoff.reap = reap
	process.handoff.mu.Unlock()
	go m.waitForFileProcess(process, reap)
}

// waitForFileProcess waits for a file-backed process to exit without reaping
// it (hotswap.WaitExited), then reaps it, finishes its output and removes its files
// only if this image still owns it. A process handed off is the next image's:
// the waiter parks and returns, and the zombie keeps its exit status.
func (m *BackgroundManager) waitForFileProcess(process *BackgroundProcess, reap func() error) {
	pid := process.GetPID()
	if err := hotswap.WaitExited(pid); err != nil {
		// Its exit cannot be seen without reaping it. Owned, it is reaped
		// (a blocking wait4); a handoff that finds it so stops it instead.
		logging.Debug("Background process exit not observable without reaping it", "id", process.ID, "pid", pid, "error", err)
	}
	if !process.handoff.mayReap() {
		logging.Info("Background process exited after it was handed to the next daemon image, which collects its exit status", "id", process.ID, "pid", pid)
		return
	}
	err := reap()
	process.recordSurvivors()
	process.tree.Release()
	process.fileOut.finish()
	// Do not report completion until the final output is committed. In
	// particular, closing done would stop the periodic flusher after just one
	// more attempt. Keep this waiter (and its final lines) retryable instead.
	m.commitFinalOutput(process)
	m.handleProcessCompletion(process, err)
}

// commitFinalOutput retries a configured journal until it accepts the final
// lines. With no persistence configured there is nothing to retry; keep the
// files rather than claiming they were journaled.
func (m *BackgroundManager) commitFinalOutput(process *BackgroundProcess) {
	for {
		if m.flushProcessOutput(process) {
			process.fileOut.remove()
			return
		}
		m.persistenceMu.RLock()
		configured := m.persistenceCallback != nil && m.persistenceCallback.OnOutput != nil
		m.persistenceMu.RUnlock()
		if !configured {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// undoHandOff takes process back after a handoff the exec did not follow:
// tailed again first, then owned, so a waiter restarted for an exit seen
// meanwhile finishes the output after tailing resumed, never before. exited
// reports that the process exited while handed off: its waiter had parked
// and is restarted here, and reaps it at once.
//
// Either way the process has exactly one reaper again, its waiter. Whatever
// stops it afterwards (KillProcess) only signals its group and waits on the
// waiter's done; it never reaps, finishes the output or removes the files.
func (m *BackgroundManager) undoHandOff(process *BackgroundProcess) (exited bool) {
	process.fileOut.startTailing()
	reap := process.handoff.undo()
	if reap == nil {
		return false
	}
	go m.waitForFileProcess(process, reap)
	return true
}

// reapAdopted reaps an adopted process: it is this process's child, so wait4
// gives its exit status, as an *exec.ExitError the way cmd.Wait reports one.
func reapAdopted(proc *os.Process) func() error {
	return func() error {
		state, err := proc.Wait()
		if err != nil {
			return err
		}
		if !state.Success() {
			return &exec.ExitError{ProcessState: state}
		}
		return nil
	}
}

// handOff hands one file-backed process off. ended reports one that had
// already exited and been reaped here: there is nothing to hand off or stop.
// One this image is reaping that does not end within KillGraceTimeout (its
// exit could not be seen without reaping it, so it may still run) is stopped
// instead, and so is one whose handoff cannot be journaled in that time, since
// the next image could not adopt it.
func (m *BackgroundManager) handOff(process *BackgroundProcess, cb *PersistenceCallback) (handedOff, ended bool) {
	if !process.handoff.begin() {
		select {
		case <-process.done:
			return false, true
		case <-time.After(KillGraceTimeout):
			return false, false
		}
	}
	offsets := process.fileOut.pause()
	journaled := make(chan error, 1)
	go func() {
		m.flushProcessOutput(process)
		journaled <- cb.OnHandOff(process.ID, offsets)
	}()
	var err error
	select {
	case err = <-journaled:
	case <-time.After(KillGraceTimeout):
		err = errors.New("the journal did not take it in time")
	}
	if err != nil {
		// Undone first, and only then stopped: the stop then meets a
		// process with one reaper, its waiter, whose done it waits on.
		if exited := m.undoHandOff(process); exited {
			// It exited during the handoff: its restarted waiter reaps it
			// now, with its own exit status. There is nothing to stop, and
			// it must not join the stop list: the waiter is collecting a
			// process that has already exited.
			ending, stopWaiting := context.WithTimeout(context.Background(), KillGraceTimeout)
			defer stopWaiting()
			process.awaitEnd(ending)
			return false, true
		}
		logging.Warn("Background process could not be handed off to the next daemon image; it is stopped", "id", process.ID, "error", err)
		return false, false
	}
	process.handoff.commit()
	return true, false
}

// adoption is a handed-off process this image found alive and its own.
type adoption struct {
	proc     *os.Process
	identity osutil.ProcessIdentity
	out      *fileOutput
}

// adoptable checks a handed-off record against the process table: the pid
// must be alive (a zombie counts: its status is waiting to be collected),
// this process's child, and the process journaled for it (its start time),
// not a later holder of a reused pid. It then reopens the output files.
func adoptable(rec journalRecord, dir string) (*adoption, error) {
	if !hotswap.Supported {
		return nil, errors.ErrUnsupported
	}
	id, ok := osutil.IdentifyProcess(rec.PID)
	switch {
	case !ok:
		return nil, fmt.Errorf("pid %d is gone", rec.PID)
	case !id.Same(rec.StartTicks):
		return nil, fmt.Errorf("pid %d is another process now (start %d, journaled %d)", rec.PID, id.Start, rec.StartTicks)
	case id.PPID != os.Getpid():
		return nil, fmt.Errorf("pid %d is not this daemon's child (parent %d)", rec.PID, id.PPID)
	}
	out, err := openFileOutput(dir, rec.ID, [2]int64{rec.StdoutOffset, rec.StderrOffset})
	if err != nil {
		return nil, err
	}
	proc, err := os.FindProcess(rec.PID)
	if err != nil {
		out.discardKeepFiles()
		return nil, err
	}
	return &adoption{proc: proc, identity: id, out: out}, nil
}

// adopt registers a handed-off process as running, under its own id, with
// the output journaled so far; resumeAdopted starts tailing and waiting for
// it once the journal is the manager's persistence. False if m already has
// the id.
func (m *BackgroundManager) adopt(rec journalRecord, a *adoption, lines []OutputLineWithSeq, seq int64) bool {
	process := m.runningProcess(rec, lines, seq)
	process.cmd = &exec.Cmd{Process: a.proc}
	proc := a.proc
	process.cancelFunc = func() { _ = proc.Kill() }
	process.identity = a.identity
	process.flushedSeq.Store(seq)
	process.fileOut = a.out
	a.out.bind(process)

	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.processes[rec.ID]; exists {
		a.out.discardKeepFiles()
		return false
	}
	m.processes[rec.ID] = process
	m.adopted = append(m.adopted, process)
	return true
}

// stopOrphan stops a process a previous daemon left running that nothing
// tracks any more: a file-backed one after a crash, since no pipe breaks under
// it, and one this very process started before a self-update whose handoff
// this image could not use. Only while it is provably the journaled process —
// the same start time — and still the leader of its own group.
func stopOrphan(rec journalRecord) {
	if rec.PID <= 0 {
		return
	}
	id, ok := osutil.IdentifyProcess(rec.PID)
	if !ok || id.Exited || !id.Same(rec.StartTicks) || id.PGID != rec.PID {
		return
	}
	if !rec.FileOutput && id.PPID != os.Getpid() {
		return
	}
	logging.Info("Stopping a background process a previous daemon left running untracked", "id", rec.ID, "pid", rec.PID)
	// Recorded now, while its leader is alive and proven: the group is its.
	w := watchGroup(rec.PID)
	// A handed-off process this image could not adopt (its output files
	// gone) is still this process's child: reap it once it is stopped.
	var reap *os.Process
	if id.PPID == os.Getpid() {
		reap, _ = os.FindProcess(rec.PID)
	}
	go func() {
		stopProcessGroup(w, nil, nil)
		if reap != nil {
			_, _ = reap.Wait()
		}
	}()
}
