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
