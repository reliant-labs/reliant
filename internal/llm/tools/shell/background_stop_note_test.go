// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// startSleeper starts a background command that runs until it is killed and
// prints nothing, the shape of `slow-command | tail -40`.
func startSleeper(t *testing.T, m *BackgroundManager) *BackgroundProcess {
	t.Helper()
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{
		Command:    "sleep 300",
		WorkingDir: t.TempDir(),
		ChatID:     "chat-1",
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	t.Cleanup(func() { _ = m.KillProcess(proc.ID) })
	return proc
}

// TestStopProcess_KilledWithNoteAsTheLeaderEnds pins the window of
// reliant#2751 / prod report a79a12d5 (2026-11-29): a daemon told to restart
// stopped a `fastlane.sh … | tail -40` it was running, and the agent's
// shell_wait read "failed after 1m47s (exit code: -1) (no output)". The leader
// died at once, but the record only became "killed" once the whole process
// group was gone, up to KillGraceTimeout later, and nothing said why.
//
// The record is "killed", with the note, from the moment the process is done.
func TestStopProcess_KilledWithNoteAsTheLeaderEnds(t *testing.T) {
	m := newTestBGManager()
	proc := startSleeper(t, m)

	const note = "[reliant] Stopped this background process: test."
	seen := make(chan string, 1)
	go func() {
		<-proc.done
		// The first moment anyone polling can see it ended.
		seen <- proc.StatusSafe()
	}()
	if err := m.StopProcess(proc.ID, note); err != nil {
		t.Fatalf("StopProcess: %v", err)
	}
	if got := <-seen; got != "killed" {
		t.Fatalf("status as the process ended = %q, want killed", got)
	}
	_, stderr, err := m.GetOutput(proc.ID)
	if err != nil {
		t.Fatalf("GetOutput: %v", err)
	}
	if !strings.Contains(stderr, note) {
		t.Fatalf("stderr = %q, want the stop note", stderr)
	}
	if strings.Contains(stderr, "Reliant did not stop it") {
		t.Fatalf("a stop this daemon made is explained as a stranger's signal: %q", stderr)
	}
}

// A kill an agent asked for (shell_kill) writes no note: it explains itself.
func TestKillProcess_NoNote(t *testing.T) {
	m := newTestBGManager()
	proc := startSleeper(t, m)
	if err := m.KillProcess(proc.ID); err != nil {
		t.Fatalf("KillProcess: %v", err)
	}
	if got := proc.StatusSafe(); got != "killed" {
		t.Fatalf("status = %q, want killed", got)
	}
	if _, stderr, _ := m.GetOutput(proc.ID); strings.Contains(stderr, "[reliant]") {
		t.Fatalf("stderr = %q, want no note", stderr)
	}
}

// TestKillAllRunning_ShutdownNoteSurvivesRestart: the daemon's shutdown stops
// every background process and exits as soon as KillAllRunning returns. The
// record the next daemon restores from the journal says the shutdown stopped
// it, so the agent knows to re-run it rather than read a failure.
func TestKillAllRunning_ShutdownNoteSurvivesRestart(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "journal")
	journal := NewBackgroundJournal(dir)
	before := newTestBGManager()
	if _, err := journal.Restore(before, time.Now()); err != nil {
		t.Fatalf("Restore (empty): %v", err)
	}
	before.SetPersistenceCallback(journal.Callback())
	proc := startSleeper(t, before)

	before.KillAllRunning()

	// No waiting: the note is journaled before KillAllRunning returns.
	data, err := os.ReadFile(filepath.Join(dir, proc.ID+".out"))
	if err != nil {
		t.Fatalf("read journaled output: %v", err)
	}
	if !strings.Contains(string(data), "the daemon is shutting down") {
		t.Fatalf("journaled output = %q, want the shutdown note", data)
	}

	after := newTestBGManager()
	if n, err := NewBackgroundJournal(dir).Restore(after, time.Now()); err != nil || n != 1 {
		t.Fatalf("Restore = %d, %v; want 1, nil", n, err)
	}
	got, err := after.GetProcess(proc.ID)
	if err != nil {
		t.Fatalf("restored process not found: %v", err)
	}
	if got.StatusSafe() != "killed" {
		t.Fatalf("restored status = %q, want killed", got.StatusSafe())
	}
	if _, stderr, _ := after.GetOutput(proc.ID); !strings.Contains(stderr, shutdownStopNote) {
		t.Fatalf("restored stderr = %q, want the shutdown note", stderr)
	}
}

// A daemon whose stop takes long ends the commands early, and its shutdown ends
// them once more. The second call comes when the command's shell is gone and
// what it started is still ending: it waits for that, and signals nothing again.
func TestKillAllRunning_SecondCallWaitsForTheFirst(t *testing.T) {
	grace := KillGraceTimeout
	KillGraceTimeout = time.Minute // what the command started ends at the gate, not by SIGKILL
	t.Cleanup(func() { KillGraceTimeout = grace })
	m := newTestBGManager()
	dir := t.TempDir()
	terms, ready, gate := filepath.Join(dir, "terms"), filepath.Join(dir, "ready"), filepath.Join(dir, "gate")
	// It holds none of the command's output, which would keep the command from
	// being done, and gives up after about 30 seconds.
	const wait = `for i in $(seq 600); do [ -e gate ] && break; sleep 0.05; done`
	proc, err := m.StartProcess(context.Background(), StartProcessOptions{
		Command:    `( trap 'echo term >> terms; ` + wait + `; exit' TERM; : > ready; ` + wait + ` ) >/dev/null 2>&1 & wait`,
		WorkingDir: dir,
		ChatID:     "chat-1",
	})
	if err != nil {
		t.Fatalf("StartProcess: %v", err)
	}
	openGate := func() {
		if err := os.WriteFile(gate, nil, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { openGate(); _ = m.KillProcess(proc.ID) })
	testkit.Eventually(t, "the command runs", func() bool { _, err := os.Stat(ready); return err == nil })
	if n := m.NotEnded(); n != 1 {
		t.Fatalf("NotEnded = %d with one running, want 1", n)
	}

	killAll := func() <-chan struct{} {
		done := make(chan struct{})
		go func() { defer close(done); m.KillAllRunning() }()
		return done
	}
	first := killAll()
	testkit.Receive(t, "the end of the command's shell", proc.done)
	if n := m.NotEnded(); n != 1 {
		t.Errorf("NotEnded = %d while what the command started is still ending, want 1", n)
	}
	second := killAll()
	select {
	case <-second:
		t.Error("the second call did not wait for the first")
	case <-time.After(100 * time.Millisecond):
	}
	openGate()
	testkit.Receive(t, "the first call's end", first)
	testkit.Receive(t, "the second call's end", second)
	if n := m.NotEnded(); n != 0 {
		t.Errorf("NotEnded = %d after both calls, want 0", n)
	}
	if got, err := os.ReadFile(terms); err != nil || string(got) != "term\n" {
		t.Errorf("SIGTERMs seen = %q (%v), want one", got, err)
	}
}
