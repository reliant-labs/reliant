// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// Processes as an older release starts and hands them over
// (background_legacy.go), in the harness of background_survive_test.go. A
// handoff with canTake false is a revert to such a release.

func journaledManager(t *testing.T, dir string) *BackgroundManager {
	t.Helper()
	m := newTestBGManager()
	installJournal(t, m, dir)
	return m
}

// startFileBacked starts a process on m the way those releases did: its output
// goes straight into files in dir, which m tails.
func startFileBacked(t *testing.T, m *BackgroundManager, dir string, opts StartProcessOptions) (*BackgroundProcess, error) {
	t.Helper()
	cmd := createShellCommand(context.Background(), opts.Command)
	cmd.Dir = opts.WorkingDir
	process := restoredProcess(journalRecord{ID: uuid.New().String(), Command: opts.Command, Status: "running",
		StartTime: time.Now(), WorkingDir: opts.WorkingDir, ChatID: opts.ChatID}, nil, 0)
	process.cmd, process.done = cmd, make(chan struct{})
	process.cancelFunc = func() { _ = cmd.Process.Kill() }
	process.activity = NewOutputActivity(m.now)
	child, out, err := createFileOutput(dir, process.ID)
	if err != nil {
		return nil, err
	}
	out.bind(process)
	process.fileOut = out
	cmd.Stdout, cmd.Stderr = child[0], child[1]
	process.tree = proctree.Default().Prepare(cmd, proctree.Owner{Command: opts.Command})
	err = process.tree.Start(context.Background(), cmd)
	closeFiles(child[:])
	if err != nil {
		return nil, err
	}
	process.identity, _ = osutil.IdentifyProcess(cmd.Process.Pid)
	m.mu.Lock()
	m.processes[process.ID] = process
	m.mu.Unlock()
	m.persistCreate(process)
	process.fileOut.startTailing()
	m.watchFileProcess(process, cmd.Wait)
	go m.flushOutput(process)
	return process, nil
}

// createFileOutput creates id's output files in dir and returns the
// descriptors the child writes them through (close them once it started)
// and the daemon's side, which reads them.
func createFileOutput(dir, id string) (child [2]*os.File, out *fileOutput, err error) {
	out = &fileOutput{paths: outputFilePaths(dir, id)}
	defer func() {
		if err != nil {
			closeFiles(child[:])
			out.discard()
		}
	}()
	for i, path := range out.paths {
		w, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return child, nil, err
		}
		child[i] = w
		r, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return child, nil, err
		}
		out.streams[i] = &fileStream{f: r}
	}
	return child, out, nil
}

func requireFiles(t *testing.T, dir, id string, exist bool, why string) {
	t.Helper()
	for _, f := range outputFilePaths(dir, id) {
		_, err := os.Stat(f)
		if exist {
			require.NoError(t, err, why)
		} else {
			require.ErrorIs(t, err, os.ErrNotExist, why)
		}
	}
}

// A file-backed process outlives the image that started it: handed off, it
// keeps running across the "exec", the next image adopts it under the same
// id with its output and sequence numbers, reads on where the first stopped
// (an unterminated line included), and collects its real exit status.
func TestLegacyBackgroundProcessSurvivesSelfUpdate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	before := newTestBGManager()
	installJournal(t, before, dir)

	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := startFileBacked(t, before, dir, StartProcessOptions{
		Command: fmt.Sprintf(`echo before; echo err-before >&2; printf partial; echo > %s; read _ < %s; echo " tail"; echo after; exit 7`,
			ready, gate),
		WorkingDir: t.TempDir(),
		ChatID:     "chat-1",
	})
	require.NoError(t, err)
	require.True(t, proc.SurvivesSelfUpdate())
	pid := proc.GetPID()
	rec := readJournalRecord(t, dir, proc.ID)
	require.True(t, rec.FileOutput)
	require.Equal(t, pid, rec.PID)
	require.NotZero(t, rec.StartTicks, "the journal records the process start time")
	require.Equal(t, pid, rec.PGID, "the command leads its own process group")

	ready.awaitSignal(t)
	before.HandOff(false) // the exec follows; this image is never used again
	seen, lastSeq, err := before.GetCombinedOutputWithSeq(proc.ID, 0)
	require.NoError(t, err)
	require.Equal(t, []string{"before", "err-before"}, texts(t, before, proc.ID, 0), "the handoff read the output up to the last whole line")

	require.True(t, alive(pid), "a handed-off process keeps running")
	rec = readJournalRecord(t, dir, proc.ID)
	require.True(t, rec.HandedOff)
	require.Equal(t, int64(len("before\n")), rec.StdoutOffset, "the unterminated line is read again by the next image")
	require.Equal(t, int64(len("err-before\n")), rec.StderrOffset)

	after := newTestBGManager()
	require.GreaterOrEqual(t, installJournal(t, after, dir), 1)

	adopted, err := after.GetProcess(proc.ID)
	require.NoError(t, err)
	require.Equal(t, "running", adopted.StatusSafe())
	require.Equal(t, pid, adopted.GetPID())
	require.Equal(t, "chat-1", adopted.ChatID)
	require.True(t, adopted.SurvivesSelfUpdate(), "an adopted process can be handed off again")
	resumed, resumedSeq, err := after.GetCombinedOutputWithSeq(proc.ID, 0)
	require.NoError(t, err)
	require.Equal(t, seen, resumed, "the output so far is kept, with its sequence numbers")
	require.Equal(t, lastSeq, resumedSeq)
	require.False(t, readJournalRecord(t, dir, proc.ID).HandedOff, "the handoff is spent")

	gate.open(t)
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.NotNil(t, exitCode)
	require.Equal(t, 7, *exitCode, "the exit status is collected after the adoption")
	require.Equal(t, []string{"partial tail", "after"}, texts(t, after, proc.ID, lastSeq), "output goes on where the first image stopped")

	// Status changes are journaled before done closes.
	rec = readJournalRecord(t, dir, proc.ID)
	require.Equal(t, "failed", rec.Status)
	require.Equal(t, 7, *rec.ExitCode)
	requireFiles(t, dir, proc.ID, false, "the image that reaped it removes its output files: the journal has its output")
}

// The defect a handoff must never have: the old image reaping a process that
// exits between the handoff and the exec. It must leave the zombie, its exit
// status and its output files to the next image, which collects them.
func TestLegacyBackgroundExitBetweenHandOffAndExecIsLeftToTheNextImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	before := journaledManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := startFileBacked(t, before, dir, StartProcessOptions{
		Command:    fmt.Sprintf(`echo one; echo > %s; read _ < %s; echo two; exit 5`, ready, gate),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	pid := proc.GetPID()
	ready.awaitSignal(t)

	before.HandOff(false)
	gate.open(t) // the command exits now, before the "exec"
	await(t, proc.handoff.parkedSignal(), "the old image to see the exit and decline to reap")

	require.Equal(t, "running", proc.StatusSafe(), "the old image recorded no completion")
	select {
	case <-proc.done:
		t.Fatal("the old image completed a process it handed off")
	default:
	}
	id, ok := osutil.IdentifyProcess(pid)
	require.True(t, ok, "the exited process was not reaped")
	require.True(t, id.Exited, "it is a zombie, its exit status kept")
	requireFiles(t, dir, proc.ID, true, "the old image never removes a handed-off process's files")

	after := newTestBGManager()
	installJournal(t, after, dir)
	adopted, err := after.GetProcess(proc.ID)
	require.NoError(t, err)
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.NotNil(t, exitCode)
	require.Equal(t, 5, *exitCode, "the next image collects the exit status")
	require.Equal(t, []string{"one", "two"}, texts(t, after, proc.ID, 0))
	requireFiles(t, dir, proc.ID, false, "the image that reaped it removes the files")
}

// A handoff the exec never followed (the swap failed) is taken back: this
// image tails and reaps the process again, whether it exited during the
// handoff or after it.
func TestLegacyBackgroundHandOffUndoneWhenTheExecFails(t *testing.T) {
	for _, exitDuringHandOff := range []bool{false, true} {
		t.Run(fmt.Sprintf("exit_during_handoff=%v", exitDuringHandOff), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			m := journaledManager(t, dir)
			ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
			proc, err := startFileBacked(t, m, dir, StartProcessOptions{
				Command:    fmt.Sprintf(`echo one; echo > %s; read _ < %s; echo two; exit 3`, ready, gate),
				WorkingDir: t.TempDir(),
			})
			require.NoError(t, err)
			ready.awaitSignal(t)

			_, resume := m.HandOff(false)
			if exitDuringHandOff {
				gate.open(t)
				await(t, proc.handoff.parkedSignal(), "the image to decline to reap a handed-off process")
				requireFiles(t, dir, proc.ID, true, "files are kept while handed off")
			}
			resume()
			if !exitDuringHandOff {
				gate.open(t)
			}

			status, exitCode := waitDone(t, proc)
			require.Equal(t, "failed", status)
			require.NotNil(t, exitCode)
			require.Equal(t, 3, *exitCode)
			require.Equal(t, []string{"one", "two"}, texts(t, m, proc.ID, 0))
			requireFiles(t, dir, proc.ID, false, "reaped here again, so removed here")
		})
	}
}

// A handed-off record whose pid now belongs to another process (a different
// start time: the pid was reused) is not adopted, and that process is left
// alone: the record is marked stale, as after any restart.
func TestLegacyBackgroundHandOffNotAdoptedOnPidReuse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	other := exec.Command("sleep", "600")
	other.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, other.Start())
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	id, ok := osutil.IdentifyProcess(other.Process.Pid)
	require.True(t, ok)

	const recID = "reused-pid-record"
	rec := journalRecord{
		ID: recID, Command: "dev server", Status: "running", StartTime: testEpoch,
		PID: other.Process.Pid, PGID: other.Process.Pid, StartTicks: id.Start + 1,
		FileOutput: true, HandedOff: true,
	}
	data, err := json.Marshal(rec)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, recID+".json"), data, 0o600))
	for _, f := range outputFilePaths(dir, recID) {
		require.NoError(t, os.WriteFile(f, nil, 0o600))
	}

	m := newTestBGManager()
	installJournal(t, m, dir)
	got, err := m.GetProcess(recID)
	require.NoError(t, err)
	require.Equal(t, StatusStale, got.StatusSafe(), "another process holds the pid: not adopted")
	require.True(t, alive(other.Process.Pid), "and that process is not touched")
}

// After a crash the next daemon is a new process and adopts nothing; a
// file-backed process the crash left running would run on untracked (no
// pipe breaks under it), so it is stopped, while it provably is the one
// journaled.
func TestLegacyBackgroundOrphanOfACrashIsStopped(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	orphan := exec.Command("sleep", "600")
	orphan.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, orphan.Start())
	waited := make(chan struct{})
	go func() { _ = orphan.Wait(); close(waited) }()
	t.Cleanup(func() { _ = orphan.Process.Kill() })
	id, ok := osutil.IdentifyProcess(orphan.Process.Pid)
	require.True(t, ok)

	const recID = "crash-orphan"
	rec := journalRecord{
		ID: recID, Command: "dev server", Status: "running", StartTime: testEpoch,
		PID: orphan.Process.Pid, PGID: orphan.Process.Pid, StartTicks: id.Start, FileOutput: true,
	}
	data, err := json.Marshal(rec)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, recID+".json"), data, 0o600))

	m := newTestBGManager()
	installJournal(t, m, dir)
	got, err := m.GetProcess(recID)
	require.NoError(t, err)
	require.Equal(t, StatusStale, got.StatusSafe())
	await(t, waited, "the orphan to be stopped")
}

// failHandOff makes m's journal refuse every handoff (a full disk), running
// during first, inside the window between the handoff's output read and the
// undo.
func failHandOff(m *BackgroundManager, dir string, during func()) {
	cb := newTestJournal(dir).Callback()
	cb.OnHandOff = func(string, [2]int64) error {
		during()
		return errors.New("no space left on device")
	}
	m.SetPersistenceCallback(cb)
}

// A handoff the journal refuses is undone, and then the process is stopped,
// as any process that cannot survive the exec is. One reaper throughout: the
// stop only signals and waits for the process's own waiter, which reaps it
// once and only then removes its files.
func TestLegacyBackgroundFailedHandOffOfALiveProcessIsStoppedByItsOneReaper(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := journaledManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := startFileBacked(t, m, dir, StartProcessOptions{
		Command:    fmt.Sprintf(`echo one; echo > %s; read _ < %s`, ready, gate),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	pid := proc.GetPID()
	ready.awaitSignal(t)
	failHandOff(m, dir, func() {
		require.True(t, alive(pid), "the process is alive when the handoff fails")
		requireFiles(t, dir, proc.ID, true, "files are kept during a handoff")
		require.Zero(t, proc.handoff.reapCount())
	})

	m.HandOff(false)

	status, _ := waitDone(t, proc)
	require.Equal(t, "killed", status, "a process that cannot be handed off is stopped")
	require.False(t, alive(pid))
	require.Equal(t, 1, proc.handoff.reapCount(), "reaped exactly once, by its own waiter")
	requireFiles(t, dir, proc.ID, false, "removed by the one reaper, after it reaped")
	rec := readJournalRecord(t, dir, proc.ID)
	require.False(t, rec.HandedOff)
	require.Equal(t, "killed", rec.Status)
	// Its output says the update stopped it, so the agent re-runs it.
	require.Equal(t, []string{"one", updateStopNote}, texts(t, m, proc.ID, 0))
}

// A process that exits inside the window of a handoff the journal refuses is
// not stopped: the undo restarts its parked waiter, which reaps it once with
// its own exit status; its files stay until then.
func TestLegacyBackgroundFailedHandOffOfAProcessThatExitsInTheWindowIsReapedOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := journaledManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := startFileBacked(t, m, dir, StartProcessOptions{
		Command:    fmt.Sprintf(`echo one; echo > %s; read _ < %s; echo two; exit 3`, ready, gate),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	pid := proc.GetPID()
	ready.awaitSignal(t)
	failHandOff(m, dir, func() {
		gate.open(t)
		awaitReturn(t, "the child to exit", func() error { return hotswap.WaitExited(pid) })
		await(t, proc.handoff.parkedSignal(), "the waiter to decline to reap during the handoff")
		require.Zero(t, proc.handoff.reapCount(), "not reaped while handing off")
		requireFiles(t, dir, proc.ID, true, "files are kept until the reap")
		select {
		case <-proc.done:
			t.Fatal("completed while handing off")
		default:
		}
	})

	m.HandOff(false)

	status, exitCode := waitDone(t, proc)
	require.Equal(t, "failed", status, "it exited by itself: not stopped, not marked killed")
	require.NotNil(t, exitCode)
	require.Equal(t, 3, *exitCode)
	require.Equal(t, 1, proc.handoff.reapCount(), "reaped exactly once, by its restarted waiter")
	requireFiles(t, dir, proc.ID, false, "removed by the one reaper, after it reaped")
	require.Equal(t, []string{"one", "two"}, texts(t, m, proc.ID, 0))
	rec := readJournalRecord(t, dir, proc.ID)
	require.False(t, rec.HandedOff)
	require.Equal(t, "failed", rec.Status)
	require.Equal(t, 3, *rec.ExitCode)
}

// A refused final write must remain retryable in the live manager: files
// alone are not a replay mechanism. Completion follows successful persistence.
func TestLegacyBackgroundOutputFilesStayUntilTheJournalHasEveryLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := journaledManager(t, dir)
	cb := newTestJournal(dir).Callback()
	persist := cb.OnOutput
	attempted := make(chan struct{}, 1)
	recovered := make(chan struct{})
	var recoverOnce sync.Once
	recoverJournal := func() { recoverOnce.Do(func() { close(recovered) }) }
	defer recoverJournal()
	cb.OnOutput = func(id string, lines []OutputLineWithSeq) error {
		select {
		case <-recovered:
			return persist(id, lines)
		default:
			select {
			case attempted <- struct{}{}:
			default:
			}
			return errors.New("no space left on device")
		}
	}
	m.SetPersistenceCallback(cb)
	proc, err := startFileBacked(t, m, dir, StartProcessOptions{
		Command:    `printf 'no newline'`,
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	await(t, attempted, "the final journal write to fail")
	requireFiles(t, dir, proc.ID, true, "a refused final write retains the files")
	select {
	case <-proc.done:
		t.Fatal("completion reported before final output was journaled")
	default:
	}
	recoverJournal()
	status, _ := waitDone(t, proc)
	require.Equal(t, "completed", status)
	requireFiles(t, dir, proc.ID, false, "a successful retry removes the files")
	journal := newTestJournal(dir)
	journal.mu.Lock()
	lines, _ := journal.readOutputLocked(proc.ID)
	journal.mu.Unlock()
	require.Len(t, lines, 1)
	require.Equal(t, "no newline", lines[0].Text)
}
