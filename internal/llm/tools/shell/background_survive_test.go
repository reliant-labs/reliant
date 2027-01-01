// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/hotswap/hotswaptest"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// A self-update execs the new binary in the daemon's own process, so in one
// test process two managers sharing a journal directory are the image before
// the exec and the image after it: the first hands its processes off (HandOff)
// and is never used again, the second takes them over (nextImage). The exec
// itself is internal/hotswap's test, and the whole daemon's its own.
//
// Nothing here waits on the clock. The commands signal the test through
// FIFOs (ready: "my output is written"; gate: "go on"), completion is the
// process's done channel, and an image deciding not to reap is the handoff's
// parked signal. The journal runs on a fixed clock. The only bound on a wait
// is go test's own -timeout (testWaitContext).

// testEpoch is the journal's clock and restart time in these tests.
var testEpoch = time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC)

// newTestJournal is a journal in dir on the fixed clock.
func newTestJournal(dir string) *BackgroundJournal {
	j := NewBackgroundJournal(dir)
	j.now = func() time.Time { return testEpoch }
	return j
}

// installJournal restores dir's journal into m (adopting what was handed off)
// and makes it m's persistence.
func installJournal(t *testing.T, m *BackgroundManager, dir string) int {
	t.Helper()
	n, err := newTestJournal(dir).Install(m, testEpoch)
	require.NoError(t, err)
	return n
}

// survivingManager is a manager journaled in dir whose processes can be
// handed to the next image.
func survivingManager(t *testing.T, dir string) *BackgroundManager {
	t.Helper()
	m := newTestBGManager()
	installJournal(t, m, dir)
	m.EnableHandOver()
	return m
}

// nextImage is the image after the exec: it gets what m hands off.
func nextImage(t *testing.T, m *BackgroundManager, dir string) *BackgroundManager {
	t.Helper()
	procs, _ := m.HandOff(true) // the exec follows; m is never used again
	return imageWith(t, dir, procs)
}

// imageWith is an image started with procs handed over.
func imageWith(t *testing.T, dir string, procs []hotswap.Process) *BackgroundManager {
	t.Helper()
	after := newTestBGManager()
	_, err := newTestJournal(dir).install(after, testEpoch, procs)
	require.NoError(t, err)
	after.EnableHandOver()
	return after
}

// testWaitContext ends when the test does, or at the test binary's deadline
// (go test -timeout): a wait for an event that never comes fails naming the
// event, instead of the whole binary panicking with every goroutine's stack.
func testWaitContext(t *testing.T) context.Context {
	t.Helper()
	ctx := t.Context()
	if deadline, ok := t.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		t.Cleanup(cancel)
	}
	return ctx
}

// await fails the test unless ch closes before the test's deadline.
func await(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-testWaitContext(t).Done():
		t.Fatalf("the test's deadline passed waiting for %s", what)
	}
}

// awaitReturn runs fn, which blocks on an event, failing the test unless it
// returns before the test's deadline.
func awaitReturn(t *testing.T, what string, fn func() error) {
	t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- fn() }()
	select {
	case err := <-errc:
		require.NoError(t, err, what)
	case <-testWaitContext(t).Done():
		t.Fatalf("the test's deadline passed waiting for %s", what)
	}
}

// fifo is a named pipe a command and the test meet at.
type fifo string

func newFIFO(t *testing.T, name string) fifo {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, syscall.Mkfifo(path, 0o600))
	return fifo(path)
}

// wait is a command's wait for open. It gives up after five minutes, for a test
// binary that was killed. <> opens a FIFO at once, where < would hang until
// there is a writer: no timeout covers that.
func (f fifo) wait() string {
	return fmt.Sprintf("read -t 300 _ <> %s || exit %d", string(f), testcmd.GaveUp)
}

// signal tells awaitSignal, without waiting for it: what is in a FIFO is kept
// while someone has it open, so the command keeps it open.
func (f fifo) signal() string { return fmt.Sprintf("exec 9<> %s; echo >&9", string(f)) }

// open lets a command blocked in wait go on. Opening a FIFO to write blocks
// until its reader has it open.
func (f fifo) open(t *testing.T) {
	t.Helper()
	awaitReturn(t, "the command to read the gate", func() error {
		w, err := os.OpenFile(string(f), os.O_WRONLY, 0)
		if err != nil {
			return err
		}
		_, err = w.WriteString("go\n")
		return errors.Join(err, w.Close())
	})
}

// awaitSignal returns once a command ran signal: everything it wrote
// before that is in its output files.
func (f fifo) awaitSignal(t *testing.T) {
	t.Helper()
	awaitReturn(t, "the command's ready signal", func() error {
		r, err := os.Open(string(f))
		if err != nil {
			return err
		}
		_, err = io.ReadFull(r, make([]byte, 1))
		return errors.Join(err, r.Close())
	})
}

// waitDone waits for the process to be reported finished and returns its
// status and exit code.
func waitDone(t *testing.T, p *BackgroundProcess) (string, *int) {
	t.Helper()
	await(t, p.done, "process "+p.ID+" to finish")
	live := p.Live()
	return live.Status, live.ExitCode
}

func texts(t *testing.T, m *BackgroundManager, id string, afterSeq int64) []string {
	t.Helper()
	lines, _, err := m.GetCombinedOutputWithSeq(id, afterSeq)
	require.NoError(t, err)
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		require.Greater(t, l.Sequence, afterSeq)
		out = append(out, l.Text)
	}
	return out
}

func readJournalRecord(t *testing.T, dir, id string) journalRecord {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	require.NoError(t, err)
	var rec journalRecord
	require.NoError(t, json.Unmarshal(data, &rec))
	return rec
}

func alive(pid int) bool {
	id, ok := osutil.IdentifyProcess(pid)
	return ok && !id.Exited
}

// A process outlives the image that started it: handed off, it keeps running
// across the "exec", the next image takes it over under the same id with its
// output and sequence numbers, reads on where the first stopped (an
// unterminated line included), and collects its real exit status. And again,
// at the next update.
func TestBackgroundProcessSurvivesSelfUpdate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	first := survivingManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := first.StartProcess(context.Background(), StartProcessOptions{
		Command: fmt.Sprintf(`echo before; printf err-partial >&2; %[1]s; %[2]s; echo " tail" >&2; echo middle; %[1]s; %[2]s; echo after; exit 7`,
			ready.signal(), gate.wait()),
		WorkingDir: t.TempDir(),
		ChatID:     "chat-1",
	})
	require.NoError(t, err)
	require.True(t, proc.SurvivesSelfUpdate())
	pid := proc.GetPID()
	ready.awaitSignal(t)

	second := nextImage(t, first, dir)
	select {
	case <-proc.done:
		t.Fatal("the old image completed a process it handed off")
	default:
	}
	adopted, err := second.GetProcess(proc.ID)
	require.NoError(t, err)
	require.Equal(t, "running", adopted.StatusSafe())
	require.Equal(t, pid, adopted.GetPID())
	require.Equal(t, "chat-1", adopted.ChatID)
	require.True(t, alive(pid))
	require.Equal(t, "running", readJournalRecord(t, dir, proc.ID).Status)

	gate.open(t)
	ready.awaitSignal(t)
	third := nextImage(t, second, dir)
	adopted, err = third.GetProcess(proc.ID)
	require.NoError(t, err)
	gate.open(t)
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.NotNil(t, exitCode)
	require.Equal(t, 7, *exitCode)
	stdout, stderr, err := third.GetOutput(proc.ID)
	require.NoError(t, err)
	require.Equal(t, "before\nmiddle\nafter\n", stdout)
	require.Equal(t, "err-partial tail\n", stderr, "a line the exec cut in two is one line")
	lines, _, err := third.GetCombinedOutputWithSeq(proc.ID, 0)
	require.NoError(t, err)
	for i, line := range lines {
		require.EqualValues(t, i+1, line.Sequence, "a subscriber resumes by sequence number")
	}
	rec := readJournalRecord(t, dir, proc.ID)
	require.Equal(t, "failed", rec.Status)
	require.Equal(t, 7, *rec.ExitCode)
}

// The journal keeps only the end of a long output; the next image has all of
// it, as this one did.
func TestBackgroundLongOutputCrossesWhole(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	before := survivingManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	const n = 40000 // well past two journal segments
	proc, err := before.StartProcess(context.Background(), StartProcessOptions{
		Command:    fmt.Sprintf(`seq 1 %d; %s; %s; echo end`, n, ready.signal(), gate.wait()),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	ready.awaitSignal(t)
	after := nextImage(t, before, dir)
	gate.open(t)
	adopted, err := after.GetProcess(proc.ID)
	require.NoError(t, err)
	waitDone(t, adopted)
	stdout, _, err := after.GetOutput(proc.ID)
	require.NoError(t, err)
	var want strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintln(&want, i)
	}
	want.WriteString("end\n")
	require.True(t, want.String() == stdout, "output lost or repeated: %d bytes, want %d", len(stdout), want.Len())
}

// One that exits between the handoff and the exec is the next image's to
// report, with its exit status.
func TestBackgroundExitBetweenHandOffAndExecIsLeftToTheNextImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	before := survivingManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := before.StartProcess(context.Background(), StartProcessOptions{
		Command:    fmt.Sprintf(`echo one; %s; %s; echo two; exit 5`, ready.signal(), gate.wait()),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	ready.awaitSignal(t)
	procs, _ := before.HandOff(true)
	gate.open(t)
	awaitReturn(t, "the command to exit", func() error { return hotswap.WaitExited(proc.GetPID()) })
	require.Equal(t, "running", proc.StatusSafe(), "the old image recorded no completion")

	after := imageWith(t, dir, procs)
	adopted, err := after.GetProcess(proc.ID)
	require.NoError(t, err)
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.Equal(t, 5, *exitCode)
	require.Equal(t, []string{"one", "two"}, texts(t, after, proc.ID, 0))
}

// A handoff the exec never followed is taken back, whether the process exited
// meanwhile or not.
func TestBackgroundHandOffTakenBackWhenTheExecFails(t *testing.T) {
	for _, exitDuringHandOff := range []bool{false, true} {
		t.Run(fmt.Sprintf("exit_during_handoff=%v", exitDuringHandOff), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			m := survivingManager(t, dir)
			ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
			proc, err := m.StartProcess(context.Background(), StartProcessOptions{
				Command:    fmt.Sprintf(`printf one; %s; %s; echo " two"; exit 3`, ready.signal(), gate.wait()),
				WorkingDir: t.TempDir(),
			})
			require.NoError(t, err)
			ready.awaitSignal(t)
			_, takeBack := m.HandOff(true)
			if exitDuringHandOff {
				gate.open(t)
				awaitReturn(t, "the command to exit", func() error { return hotswap.WaitExited(proc.GetPID()) })
			}
			takeBack()
			if !exitDuringHandOff {
				gate.open(t)
			}
			status, exitCode := waitDone(t, proc)
			require.Equal(t, "failed", status)
			require.Equal(t, 3, *exitCode)
			require.Equal(t, []string{"one two"}, texts(t, m, proc.ID, 0))
		})
	}
}

// An update that cannot take all of a process's output along is not made: the
// journal has only the end of it. The process goes on here.
func TestBackgroundProcessWhoseOutputCannotBeStoredGoesOn(t *testing.T) {
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	hotswap.SetOwner(hotswap.KindBackground, m)
	t.Cleanup(func() { hotswap.SetOwner(hotswap.KindBackground, nil) })
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	const n = 40000
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{
		Command:    fmt.Sprintf(`seq 1 %d; echo > %s; read _ < %s; echo end; exit 7`, n, ready, gate),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	ready.awaitSignal(t)

	lift := hotswaptest.LimitStash(t, 20_000)
	err = hotswap.SwapExec("/nonexistent/reliant", []string{"reliant"}, nil)
	lift()
	require.ErrorIs(t, err, hotswap.ErrNotHandedOver)
	gate.open(t)
	_, exitCode := waitDone(t, proc)
	require.Equal(t, 7, *exitCode)
	stdout, _, err := m.GetOutput(proc.ID)
	require.NoError(t, err)
	var want strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintln(&want, i)
	}
	want.WriteString("end\n")
	require.True(t, want.String() == stdout, "output lost or repeated: %d bytes, want %d", len(stdout), want.Len())
}

// What cannot cross is stopped and says why: every process when the next
// image reads no handoff, and one started before the daemon handed any over.
func TestBackgroundProcessThatCannotCrossIsStopped(t *testing.T) {
	for name, tc := range map[string]struct{ handsOver, canTake bool }{
		"the next image reads no handoff":       {handsOver: true},
		"the process has no pipes to hand over": {canTake: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			m := newTestBGManager()
			installJournal(t, m, dir)
			if tc.handsOver {
				m.EnableHandOver()
			}
			proc, err := m.StartProcess(context.Background(), StartProcessOptions{
				Command: newFIFO(t, "gate").wait(), WorkingDir: t.TempDir(),
			})
			require.NoError(t, err)
			require.Equal(t, tc.handsOver, proc.SurvivesSelfUpdate())
			procs, _ := m.HandOff(tc.canTake)
			require.Empty(t, procs)
			require.Equal(t, "killed", proc.StatusSafe())
			require.False(t, alive(proc.GetPID()))
			require.Equal(t, []string{updateStopNote}, texts(t, m, proc.ID, 0))
		})
	}
}

// A process is taken over from its handoff, whatever the journal has of it:
// nothing at all, or a record older than the journal's bound of newer ones (a
// server among a day's short commands).
func TestBackgroundTakeOverDoesNotDependOnTheRecord(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, dir, id string){
		"the record is gone": func(t *testing.T, dir, id string) {
			require.NoError(t, os.Remove(filepath.Join(dir, id+".json")))
		},
		"the journal is full of newer records": func(t *testing.T, dir, _ string) {
			j, code := newTestJournal(dir), 0
			for i := range journalMaxRecords + 5 {
				at := time.Now().Add(time.Duration(i+1) * time.Second)
				require.NoError(t, j.writeRecordLocked(journalRecord{
					ID: uuid.NewString(), Command: "true", Status: "completed", StartTime: at, EndTime: &at, ExitCode: &code,
				}))
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "journal")
			before := survivingManager(t, dir)
			ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
			proc, err := before.StartProcess(context.Background(), StartProcessOptions{
				Command:    fmt.Sprintf(`echo one; %s; %s; echo two; exit 5`, ready.signal(), gate.wait()),
				WorkingDir: t.TempDir(),
			})
			require.NoError(t, err)
			ready.awaitSignal(t)
			procs, _ := before.HandOff(true)
			require.Len(t, procs, 1)
			spoil(t, dir, proc.ID)

			after := imageWith(t, dir, procs)
			require.Equal(t, "running", readJournalRecord(t, dir, proc.ID).Status)
			requireTakenOver(t, after, proc.ID, gate)
			require.Equal(t, 5, *readJournalRecord(t, dir, proc.ID).ExitCode)
		})
	}
}

// requireTakenOver checks m runs the process that printed "one" to its end.
func requireTakenOver(t *testing.T, m *BackgroundManager, id string, gate fifo) {
	t.Helper()
	adopted, err := m.GetProcess(id)
	require.NoError(t, err)
	require.Equal(t, "running", adopted.StatusSafe())
	gate.open(t)
	status, exitCode := waitDone(t, adopted)
	require.Equal(t, "failed", status)
	require.Equal(t, 5, *exitCode)
	require.Equal(t, []string{"one", "two"}, texts(t, m, id, 0))
}

// A journal the new image cannot use costs the history, not the commands: they
// run on in it, and a revert hands them back.
func TestBackgroundTakeOverWithoutAJournal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	before := survivingManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := before.StartProcess(context.Background(), StartProcessOptions{
		Command:    fmt.Sprintf(`echo one; %s; %s; echo two; exit 5`, ready.signal(), gate.wait()),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	ready.awaitSignal(t)
	procs, _ := before.HandOff(true)

	notADir := filepath.Join(t.TempDir(), "journal")
	require.NoError(t, os.WriteFile(notADir, nil, 0o600))
	updated := newTestBGManager()
	_, err = newTestJournal(notADir).install(updated, testEpoch, procs)
	require.Error(t, err)
	reverted := nextImage(t, updated, dir)
	requireTakenOver(t, reverted, proc.ID, gate)
}

// A normal stop is unchanged: KillAllRunning kills a process that
// could cross too, and the journal says so.
func TestBackgroundProcessKilledOnNormalShutdown(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := survivingManager(t, dir)
	ready, gate := newFIFO(t, "ready"), newFIFO(t, "gate")
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{
		Command:    fmt.Sprintf(`echo up; %s; %s`, ready.signal(), gate.wait()),
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	require.True(t, proc.SurvivesSelfUpdate())
	pid := proc.GetPID()
	ready.awaitSignal(t)

	m.KillAllRunning()

	require.Equal(t, "killed", proc.StatusSafe())
	require.False(t, alive(pid), "a normal stop kills it")
	require.Equal(t, "killed", readJournalRecord(t, dir, proc.ID).Status, "the kill is journaled before KillAllRunning returns")
}

// Output read by a hotswap.Child reads like os/exec's: every line, split by stream,
// an unterminated last line kept, and complete once the process is reported
// finished.
func TestBackgroundOutputIsCompleteAtCompletion(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := survivingManager(t, dir)
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{
		Command:    `for i in 1 2 3; do echo "line-$i"; done; echo oops >&2; printf 'no newline'`,
		WorkingDir: t.TempDir(),
	})
	require.NoError(t, err)
	status, exitCode := waitDone(t, proc)
	require.Equal(t, "completed", status)
	require.Equal(t, 0, *exitCode)
	stdout, stderr, err := m.GetOutput(proc.ID)
	require.NoError(t, err)
	require.Equal(t, "line-1\nline-2\nline-3\nno newline\n", stdout)
	require.Equal(t, "oops\n", stderr)
}

// startBlockedBeforeRegistration starts a command on m whose StartProcess
// stops between the spawn and the registration until release closes. It
// returns once the process is spawned; what the start returns arrives on the
// channel.
func startBlockedBeforeRegistration(t *testing.T, m *BackgroundManager, command string, release <-chan struct{}) (*BackgroundProcess, <-chan error) {
	t.Helper()
	spawned := make(chan *BackgroundProcess, 1)
	m.beforeRegister = func(p *BackgroundProcess) {
		spawned <- p
		<-release
	}
	returned := make(chan error, 1)
	go func() {
		_, err := m.StartProcess(context.Background(), StartProcessOptions{Command: command, WorkingDir: t.TempDir()})
		returned <- err
	}()
	proc := testkit.Receive(t, "the start to spawn its process", spawned)
	t.Cleanup(func() { _ = proc.cmd.Process.Kill() })
	return proc, returned
}

// A start racing the handoff is never missed: one spawned but not yet
// registered holds the handoff back until it is, and is handed off with the
// rest; one asked for once the handoff began is refused, and works again
// once a failed exec reopens the gate.
func TestBackgroundStartRacingTheHandOffIsIncludedOrRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	m := survivingManager(t, dir)
	release := make(chan struct{})
	proc, returned := startBlockedBeforeRegistration(t, m, newFIFO(t, "gate").wait(), release)

	resumed := make(chan func(), 1)
	var procs []hotswap.Process
	go func() {
		handed, takeBack := m.HandOff(true)
		procs = handed
		resumed <- takeBack
	}()
	await(t, m.starts.closedSignal(), "the handoff to close the start gate")

	m.beforeRegister = nil
	_, err := m.StartProcess(context.Background(), StartProcessOptions{Command: "true", WorkingDir: t.TempDir()})
	require.ErrorIs(t, err, ErrRestartingForUpdate, "a start once the handoff began is refused")
	select {
	case <-resumed:
		t.Fatal("the handoff took its snapshot while a start was still registering its process")
	default:
	}

	close(release)
	require.NoError(t, testkit.Receive(t, "the start to return", returned))
	var resume func()
	select {
	case resume = <-resumed:
	case <-testWaitContext(t).Done():
		t.Fatal("the test's deadline passed waiting for the handoff")
	}
	require.Len(t, procs, 1)
	require.Equal(t, proc.ID, procs[0].ID, "the start that raced the handoff is handed off with the rest")
	require.True(t, alive(proc.GetPID()))

	// The exec failed: the gate reopens and this image owns the process again.
	resume()
	again, err := m.StartProcess(context.Background(), StartProcessOptions{Command: "true", WorkingDir: t.TempDir()})
	require.NoError(t, err, "starts work again once the handoff is undone")
	waitDone(t, again)
	require.NoError(t, m.KillProcess(proc.ID))
	status, _ := waitDone(t, proc)
	require.Equal(t, "killed", status)
}

// endStartGateWaitAtOnce makes a handoff stop waiting for unfinished starts as
// soon as it began to.
func endStartGateWaitAtOnce(t *testing.T) {
	wait := startGateWait
	startGateWait = time.Millisecond
	t.Cleanup(func() { startGateWait = wait })
}

// Both sides of the moment the handoff stops waiting for unfinished starts: a
// process registered by then crosses, one that is not is stopped, once. When
// the exec then fails, the stopped one stays stopped, its start says so, and
// new starts work.
func TestBackgroundHandOffTakesRegisteredStartsAndStopsTheOthers(t *testing.T) {
	endStartGateWaitAtOnce(t)
	m := newTestBGManager()
	journaling, release := make(chan string, 2), make(chan struct{})
	var killed atomic.Int32
	m.SetPersistenceCallback(&PersistenceCallback{
		OnCreate: func(p *BackgroundProcess) error {
			journaling <- p.ID
			<-release
			return nil
		},
		OnStatusChange: func(_, status string, _ *int, _ *time.Time) error {
			if status == "killed" {
				killed.Add(1)
			}
			return nil
		},
	})
	m.EnableHandOver()
	gate, ready := newFIFO(t, "gate"), newFIFO(t, "ready")
	registered := make(chan error, 1)
	go func() {
		_, err := m.StartProcess(context.Background(), StartProcessOptions{Command: gate.wait(), WorkingDir: t.TempDir()})
		registered <- err
	}()
	inTime := testkit.Receive(t, "a start to be registered", journaling)
	signals := filepath.Join(t.TempDir(), "signals")
	late, returned := startBlockedBeforeRegistration(t, m,
		fmt.Sprintf("trap 'echo TERM >> %s; exit 0' TERM; %s; %s", signals, ready.signal(), newFIFO(t, "never").wait()), release)
	ready.awaitSignal(t)

	var procs []hotswap.Process
	var takeBack func()
	awaitReturn(t, "the handoff", func() error {
		procs, takeBack = m.HandOff(true)
		return nil
	})
	require.Len(t, procs, 1)
	require.Equal(t, inTime, procs[0].ID)
	require.False(t, alive(late.GetPID()), "it still runs, and the next image does not know of it")

	takeBack() // the exec failed
	close(release)
	require.NoError(t, testkit.Receive(t, "the registered start to return", registered))
	require.ErrorIs(t, testkit.Receive(t, "the late start to return", returned), ErrStoppedForUpdate)
	status, _ := waitDone(t, late)
	require.Equal(t, "killed", status)
	require.Equal(t, []string{updateStopNote}, texts(t, m, late.ID, 0))
	got, err := os.ReadFile(signals)
	require.NoError(t, err)
	require.Equal(t, "TERM\n", string(got))
	require.EqualValues(t, 1, killed.Load())

	gate.open(t)
	crossed, err := m.GetProcess(inTime)
	require.NoError(t, err)
	status, _ = waitDone(t, crossed)
	require.Equal(t, "completed", status, "the one that would have crossed goes on here")
	m.beforeRegister = nil
	next := newFIFO(t, "next")
	again, err := m.StartProcess(context.Background(), StartProcessOptions{Command: next.wait(), WorkingDir: t.TempDir()})
	require.NoError(t, err)
	next.open(t)
	status, _ = waitDone(t, again)
	require.Equal(t, "completed", status)
}

// A stopped command that exited 0, and whose exit is collected only after the
// stop cancelled it, says why it was stopped and nothing of that cancel, and
// keeps its exit code. Something it started, in a process group of its own,
// holds its output until the cancel has landed, so the order is always this one.
func TestBackgroundStopOfACleanExitSaysOnlyWhy(t *testing.T) {
	// letGoOnceCancelled must be called before the stop.
	letGoOnceCancelled := func(p *BackgroundProcess, letGo fifo) {
		cancel, kill, landed := p.cancelFunc, p.cmd.Cancel, make(chan struct{})
		p.cmd.Cancel = func() error { defer close(landed); return kill() }
		p.cancelFunc = func() {
			cancel()
			<-landed
			// Not letGo.open, which waits for a reader: a stop that reaches the
			// command's whole cgroup has ended it.
			if w, err := os.OpenFile(string(letGo), os.O_RDWR, 0); err == nil {
				_, _ = w.WriteString("go\n")
				_ = w.Close()
			}
		}
	}
	stopped := func(t *testing.T, m *BackgroundManager, p *BackgroundProcess, note string) {
		t.Helper()
		status, code := waitDone(t, p)
		require.Equal(t, "killed", status)
		require.Equal(t, []string{note}, texts(t, m, p.ID, 0))
		require.NotNil(t, code)
		require.Zero(t, *code)
	}

	t.Run("StopProcess", func(t *testing.T) {
		m := newTestBGManager()
		m.EnableHandOver()
		ready, letGo := newFIFO(t, "ready"), newFIFO(t, "let-go")
		// It has exited before the stop: StopProcess cancels, which kills the
		// leader, as soon as it has sent the SIGTERM.
		p, err := m.StartProcess(context.Background(), StartProcessOptions{
			Command: fmt.Sprintf("set -m; (%s; %s) & exit 0", ready.signal(), letGo.wait()), WorkingDir: t.TempDir()})
		require.NoError(t, err)
		ready.awaitSignal(t)
		testkit.Eventually(t, "the command to exit", func() bool {
			id, ok := osutil.IdentifyProcess(p.GetPID())
			return ok && id.Exited
		})
		letGoOnceCancelled(p, letGo)
		require.NoError(t, m.StopProcess(p.ID, "the reason"))
		stopped(t, m, p, "the reason")
	})
	t.Run("a start that did not finish before a handoff", func(t *testing.T) {
		endStartGateWaitAtOnce(t)
		m := newTestBGManager()
		m.EnableHandOver()
		ready, letGo, release := newFIFO(t, "ready"), newFIFO(t, "let-go"), make(chan struct{})
		// It exits on the SIGTERM: this stop cancels once the group is gone.
		p, returned := startBlockedBeforeRegistration(t, m, fmt.Sprintf("set -m; (%s) & set +m; trap 'exit 0' TERM; %s; %s",
			letGo.wait(), ready.signal(), newFIFO(t, "never").wait()), release)
		ready.awaitSignal(t)
		letGoOnceCancelled(p, letGo)
		m.HandOff(true)
		close(release)
		require.ErrorIs(t, testkit.Receive(t, "the start to return", returned), ErrStoppedForUpdate)
		stopped(t, m, p, updateStopNote)
	})
}

// The handoff and the start may both come to stop the process: it gets one
// signal, and the start returns only once the process is gone.
func TestBackgroundLateStartIsStoppedOnce(t *testing.T) {
	endStartGateWaitAtOnce(t)
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	dir, ready, release := t.TempDir(), newFIFO(t, "ready"), make(chan struct{})
	signals, end := filepath.Join(dir, "signals"), filepath.Join(dir, "end")
	proc, returned := startBlockedBeforeRegistration(t, m, fmt.Sprintf(
		"trap 'echo TERM >> %s' TERM; %s; i=0; while [ ! -e %s ] && [ $i -lt 3000 ]; do i=$((i+1)); sleep 0.1; done", signals, ready.signal(), end), release)
	ready.awaitSignal(t)
	handed := make(chan struct{})
	go func() {
		defer close(handed)
		m.HandOff(true)
	}()
	testkit.Eventually(t, "the handoff to stop it", func() bool { _, err := os.Stat(signals); return err == nil })
	close(release)
	testkit.Eventually(t, "the start to go on", func() bool {
		m.mu.RLock()
		defer m.mu.RUnlock()
		return m.processes[proc.ID] != nil
	})
	require.NoError(t, os.WriteFile(end, nil, 0o600))
	require.ErrorIs(t, testkit.Receive(t, "the start to return", returned), ErrStoppedForUpdate)
	require.False(t, alive(proc.GetPID()))
	await(t, handed, "the handoff")
	status, _ := waitDone(t, proc)
	require.Equal(t, "killed", status)
	got, err := os.ReadFile(signals)
	require.NoError(t, err)
	require.Equal(t, "TERM\n", string(got))
}

// A command that is spawned only after the handoff stopped waiting is stopped
// by its own start, and never counted or handed over.
func TestBackgroundStartSpawnedTooLateStopsItsProcess(t *testing.T) {
	endStartGateWaitAtOnce(t)
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	m.starts.expired = true // the handoff came while this start was in the kernel
	var late *BackgroundProcess
	m.beforeRegister = func(p *BackgroundProcess) { late = p }
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{Command: newFIFO(t, "never").wait(), WorkingDir: t.TempDir()})
	require.ErrorIs(t, err, ErrStoppedForUpdate)
	require.Nil(t, proc)
	require.False(t, alive(late.GetPID()))
	require.Zero(t, m.HandOffStashes())
	status, _ := waitDone(t, late)
	require.Equal(t, "killed", status)
	procs, _ := m.HandOff(true)
	require.Empty(t, procs)
}

// A process the manager lists already, whose start has not said so when the
// handoff stops waiting, is stopped like any late one, not handed over too.
func TestBackgroundHandOffDoesNotTakeAProcessItStops(t *testing.T) {
	endStartGateWaitAtOnce(t)
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{Command: newFIFO(t, "never").wait(), WorkingDir: t.TempDir()})
	require.NoError(t, err)
	require.True(t, m.starts.admit())
	m.starts.started(proc)
	proc.stopLate.Do(func() {}) // as if it survived its kill
	procs, takeBack := m.HandOff(true)
	require.Empty(t, procs)
	require.True(t, alive(proc.GetPID()))
	takeBack()
	require.NoError(t, m.KillProcess(proc.ID))
}

// What a command left running goes with it, and its start says so, also when
// its shell has ended. One that is over is reported as it ended.
func TestBackgroundStartNotRegisteredInTimeAfterItsShellEnded(t *testing.T) {
	for name, leaves := range map[string]bool{"and left a process": true, "and left nothing": false} {
		t.Run(name, func(t *testing.T) {
			endStartGateWaitAtOnce(t)
			m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
			release, pidFile := make(chan struct{}), filepath.Join(t.TempDir(), "pid")
			command := "true"
			if leaves {
				command = fmt.Sprintf("(%s) >/dev/null 2>&1 & echo $! > %s", newFIFO(t, "never").wait(), pidFile)
			}
			proc, returned := startBlockedBeforeRegistration(t, m, command, release)
			testkit.Eventually(t, "the shell's end to be noticed", func() bool {
				proc.outputMu.RLock()
				defer proc.outputMu.RUnlock()
				return !alive(proc.GetPID()) && (len(proc.survivors) > 0) == leaves
			})
			awaitReturn(t, "the handoff", func() error {
				_, takeBack := m.HandOff(true)
				takeBack()
				return nil
			})
			close(release)
			err := testkit.Receive(t, "the start to return", returned)
			status, _ := waitDone(t, proc)
			if !leaves {
				require.NoError(t, err)
				require.Equal(t, "completed", status)
				require.Empty(t, texts(t, m, proc.ID, 0))
				return
			}
			require.ErrorIs(t, err, ErrStoppedForUpdate)
			require.Equal(t, "killed", status)
			raw, err := os.ReadFile(pidFile)
			require.NoError(t, err)
			left, err := strconv.Atoi(strings.TrimSpace(string(raw)))
			require.NoError(t, err)
			require.False(t, alive(left))
		})
	}
}

// What SIGKILL does not end may still run, and the start says that instead of
// calling the command stopped.
func TestBackgroundLateStartReportsWhatSurvivesSIGKILL(t *testing.T) {
	endStartGateWaitAtOnce(t)
	grace := KillGraceTimeout
	KillGraceTimeout = 200 * time.Millisecond
	t.Cleanup(func() { KillGraceTimeout = grace })
	m := survivingManager(t, filepath.Join(t.TempDir(), "journal"))
	ready, release := newFIFO(t, "ready"), make(chan struct{})
	proc, returned := startBlockedBeforeRegistration(t, m,
		fmt.Sprintf("trap '' TERM; (%s) >/dev/null 2>&1 & %s; wait", newFIFO(t, "never").wait(), ready.signal()), release)
	t.Cleanup(func() { _ = syscall.Kill(-proc.GetPID(), syscall.SIGKILL) })
	ready.awaitSignal(t)
	surviveSIGKILL(t)
	awaitReturn(t, "the handoff", func() error {
		procs, takeBack := m.HandOff(true)
		require.Empty(t, procs)
		takeBack()
		return nil
	})
	close(release)
	err := testkit.Receive(t, "the start to return", returned)
	require.ErrorIs(t, err, ErrStoppedForUpdate)
	require.ErrorIs(t, err, ErrSurvivedKill)
	require.ErrorContains(t, err, "may still be running")
	require.NotContains(t, err.Error(), "stopped this command")
	require.True(t, proc.survivedKill.Load())
	// Its end is written to the journal, whose directory goes when the test ends.
	require.NoError(t, syscall.Kill(-proc.GetPID(), syscall.SIGKILL))
	waitDone(t, proc)
}

// The stop of an unregistered process signals its group only while that is
// provably the command's: once its pid is another process's, nothing is sent.
func TestStopTooLateSparesALaterHolderOfThePid(t *testing.T) {
	m := newTestBGManager()
	holder, err := m.StartProcess(context.Background(), StartProcessOptions{Command: newFIFO(t, "never").wait(), WorkingDir: t.TempDir()})
	require.NoError(t, err)
	unregistered := func(start uint64) *BackgroundProcess {
		return &BackgroundProcess{cmd: holder.cmd, cancelFunc: holder.cancelFunc, identity: osutil.ProcessIdentity{Start: start}}
	}
	gone := unregistered(holder.identity.Start + 1)
	require.NoError(t, gone.stopTooLate(), "there was nothing to stop")
	require.True(t, alive(holder.GetPID()), "a process that is not the command's was signalled")
	require.ErrorIs(t, unregistered(holder.identity.Start).stopTooLate(), ErrStoppedForUpdate)
	require.False(t, alive(holder.GetPID()))
	waitDone(t, holder)
}

// A start whose record the journal never takes does not hold up the handoff:
// its process runs already, and is handed over with the rest.
func TestBackgroundHandOffDoesNotWaitForAStartStuckInTheJournal(t *testing.T) {
	grace, gateWait := KillGraceTimeout, startGateWait
	KillGraceTimeout, startGateWait = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { KillGraceTimeout, startGateWait = grace, gateWait })
	m, creating, release := newTestBGManager(), make(chan string, 1), make(chan struct{})
	m.SetPersistenceCallback(&PersistenceCallback{OnCreate: func(p *BackgroundProcess) error {
		creating <- p.ID
		<-release
		return nil
	}})
	m.EnableHandOver()
	started, gate := make(chan struct{}), newFIFO(t, "gate")
	go func() {
		defer close(started)
		_, _ = m.StartProcess(context.Background(), StartProcessOptions{Command: gate.wait(), WorkingDir: t.TempDir()})
	}()
	t.Cleanup(func() { close(release); <-started })
	id := testkit.Receive(t, "the start to reach the journal", creating)

	handed := make(chan []hotswap.Process, 1)
	go func() {
		procs, _ := m.HandOff(true) // the exec follows
		handed <- procs
	}()
	procs := testkit.Receive(t, "the handoff", handed)
	require.Len(t, procs, 1)
	require.Equal(t, id, procs[0].ID)
	after := imageWith(t, filepath.Join(t.TempDir(), "journal"), procs)
	taken, err := after.GetProcess(id)
	require.NoError(t, err)
	gate.open(t)
	status, _ := waitDone(t, taken)
	require.Equal(t, "completed", status)
}

// What a handoff reserves for the processes is what it then stashes: one file
// for each that crosses, none for one that is stopped or over.
func TestBackgroundHandOffStashesWhatItCounts(t *testing.T) {
	m := newTestBGManager()
	start := func(command string) *BackgroundProcess {
		p, err := m.StartProcess(context.Background(), StartProcessOptions{Command: command, WorkingDir: t.TempDir()})
		require.NoError(t, err)
		return p
	}
	start("sleep 300") // before EnableHandOver: it cannot cross
	require.Zero(t, m.HandOffStashes())
	m.EnableHandOver()
	waitDone(t, start("true"))
	require.Zero(t, m.HandOffStashes())
	start("sleep 300")
	start("sleep 300")
	require.Equal(t, 2, m.HandOffStashes())

	procs, _ := m.HandOff(true)
	stashes := 0
	for _, p := range procs {
		if p.Files[fileLines] != nil {
			stashes++
		}
		hotswap.Abandon(p)
	}
	require.Equal(t, 2, stashes)
}
