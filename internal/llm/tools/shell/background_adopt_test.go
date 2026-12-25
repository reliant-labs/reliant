// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package shell

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/hotswap"
)

// runningForeground is a running foreground command as AdoptChild takes it.
func runningForeground(t *testing.T, script string) AdoptChildOptions {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pipes, err := hotswap.Attach(cmd)
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	return AdoptChildOptions{
		Child: pipes.Watch(cmd, stdout, stderr, BackgroundWaitDelay), Cmd: cmd, Stdout: stdout, Stderr: stderr,
		Activity: NewOutputActivity(nil), StartTime: time.Now(), Command: script, WorkingDir: t.TempDir(),
	}
}

// An adopted command is the manager's before the journal has it. One the journal
// hangs on is handed over with all its output, and the next image journals it.
func TestBackgroundHandOffTakesAnAdoptedCommandTheJournalHangsOn(t *testing.T) {
	grace, gateWait := KillGraceTimeout, startGateWait
	KillGraceTimeout, startGateWait = 200*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { KillGraceTimeout, startGateWait = grace, gateWait })
	m, creating, release := newTestBGManager(), make(chan struct{}), make(chan struct{})
	m.SetPersistenceCallback(&PersistenceCallback{OnCreate: func(*BackgroundProcess) error {
		close(creating)
		<-release
		return nil
	}})
	m.EnableHandOver()
	gate := newFIFO(t, "gate")
	proc, record, err := m.AdoptChild(runningForeground(t, "echo before; read _ < "+string(gate)+"; echo after"))
	require.NoError(t, err)
	testkit.Eventually(t, "its output", func() bool { return len(texts(t, m, proc.ID, 0)) == 1 })
	recorded := make(chan struct{})
	go func() { defer close(recorded); record() }()
	t.Cleanup(func() { close(release); <-recorded })
	testkit.Receive(t, "the journal's write", creating)

	handed := make(chan []hotswap.Process, 1)
	go func() {
		procs, _ := m.HandOff(true) // the exec follows
		handed <- procs
	}()
	procs := testkit.Receive(t, "the handoff", handed)
	require.Len(t, procs, 1)
	require.Equal(t, proc.ID, procs[0].ID)

	dir := filepath.Join(t.TempDir(), "journal")
	after := imageWith(t, dir, procs)
	taken, err := after.GetProcess(proc.ID)
	require.NoError(t, err)
	gate.open(t)
	waitDone(t, taken)
	require.Equal(t, []string{"before", "after"}, texts(t, after, proc.ID, 0))
	later := newTestBGManager()
	installJournal(t, later, dir)
	require.Equal(t, []string{"before", "after"}, texts(t, later, proc.ID, 0), "journaled whole by the image that took it over")
}

// The end of an adopted command is journaled after its start, however soon it
// comes.
func TestBackgroundAdoptedCommandIsJournaledInOrder(t *testing.T) {
	m, journal := newTestBGManager(), &journalLog{}
	m.SetPersistenceCallback(journal.callback())
	gate := newFIFO(t, "gate")
	proc, record, err := m.AdoptChild(runningForeground(t, "read _ < "+string(gate)+"; echo one"))
	require.NoError(t, err)
	gate.open(t)
	_ = hotswap.WaitExited(proc.GetPID()) // an error is the exit too: it was reaped
	record()
	waitDone(t, proc)
	require.Equal(t, []string{"created", "one", "completed"}, journal.all())
}
