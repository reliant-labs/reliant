// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
)

// journalLog is a persistence callback that keeps the order of what it was
// given.
type journalLog struct {
	mu      sync.Mutex
	entries []string
}

func (l *journalLog) add(entry string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, entry)
}

func (l *journalLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.entries)
}

func (l *journalLog) callback() *PersistenceCallback {
	return &PersistenceCallback{
		OnCreate: func(*BackgroundProcess) error { l.add("created"); return nil },
		OnOutput: func(_ string, lines []OutputLineWithSeq) error {
			for _, line := range lines {
				l.add(line.Text)
			}
			return nil
		},
		OnStatusChange: func(_, status string, _ *int, _ *time.Time) error { l.add(status); return nil },
	}
}

// A process is reported finished only once the journal has all of its output
// and then its status, and nothing is journaled after that. So it is for a
// command so quick that it ends before its start has journaled it.
func TestBackgroundEndIsJournaledBeforeDone(t *testing.T) {
	for name, endsFirst := range map[string]bool{"ends after its record": false, "ends before its record": true} {
		t.Run(name, func(t *testing.T) {
			m, journal := newTestBGManager(), &journalLog{}
			m.SetPersistenceCallback(journal.callback())
			m.EnableHandOver()
			gate := newFIFO(t, "gate")
			command := fmt.Sprintf(`echo one; read _ < %s; printf two`, gate)
			if endsFirst {
				command = `echo one; printf two`
				// An error is the exit too: the waiter has reaped it.
				m.beforeRegister = func(p *BackgroundProcess) { _ = hotswap.WaitExited(p.GetPID()) }
			}
			proc, err := m.StartProcess(context.Background(), StartProcessOptions{Command: command, WorkingDir: t.TempDir()})
			require.NoError(t, err)
			if !endsFirst {
				gate.open(t)
			}
			waitDone(t, proc)
			want := []string{"created", "one", "two", "completed"}
			require.Equal(t, want, journal.all())
			m.flushProcessOutput(proc)
			require.Equal(t, want, journal.all(), "something was left to journal after done")
		})
	}
}

// A handoff waits for a process that has ended but is still journaling its
// end, and not for ever.
func TestBackgroundHandOffWaitsForAnEndBeingJournaled(t *testing.T) {
	for name, stuck := range map[string]bool{"it finishes": false, "it is stuck": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, release := newTestBGManager(), make(chan struct{})
				m.SetPersistenceCallback(&PersistenceCallback{
					OnStatusChange: func(string, string, *int, *time.Time) error { <-release; return nil },
				})
				proc := &BackgroundProcess{
					ID: "ending", Status: "running", done: make(chan struct{}),
					stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{},
				}
				m.processes[proc.ID] = proc
				go m.handleProcessCompletion(proc, nil)
				synctest.Wait()
				require.Equal(t, "completed", proc.StatusSafe())

				start, handedOff := time.Now(), make(chan struct{})
				go func() {
					defer close(handedOff)
					m.HandOff(true)
				}()
				synctest.Wait()
				select {
				case <-handedOff:
					close(release)
					t.Fatal("the handoff did not wait for the process's end to be journaled")
				default:
				}
				if stuck {
					<-handedOff
					require.Equal(t, KillGraceTimeout, time.Since(start))
					close(release)
				} else {
					close(release)
					<-handedOff
					require.Zero(t, time.Since(start))
				}
				<-proc.done
			})
		})
	}
}

// A journal that hangs does not hold up a handoff, wherever it hangs.
func TestBackgroundHandOffDoesNotWaitForAStuckJournal(t *testing.T) {
	// handOff fails the test unless the handoff returns with the journal still
	// stuck; release lets that go on, so that nothing outlives the test.
	handOff := func(t *testing.T, m *BackgroundManager, release chan struct{}) []hotswap.Process {
		t.Helper()
		t.Cleanup(sync.OnceFunc(func() { close(release) }))
		handed := make(chan []hotswap.Process, 1)
		go func() {
			procs, _ := m.HandOff(true) // the exec follows
			handed <- procs
		}()
		return testkit.Receive(t, "the handoff", handed)
	}
	shortGrace := func(t *testing.T) {
		grace := KillGraceTimeout
		KillGraceTimeout = 500 * time.Millisecond
		t.Cleanup(func() { KillGraceTimeout = grace })
	}

	t.Run("one ends as it is to be handed over", func(t *testing.T) {
		shortGrace(t)
		m, release := newTestBGManager(), make(chan struct{})
		start := func(gate fifo) *BackgroundProcess {
			proc, err := m.StartProcess(context.Background(), StartProcessOptions{Command: "read _ < " + string(gate), WorkingDir: t.TempDir()})
			require.NoError(t, err)
			return proc
		}
		stopped := start(newFIFO(t, "stopped")) // before EnableHandOver: it cannot cross
		m.EnableHandOver()
		gate := newFIFO(t, "gate")
		crossing := start(gate)

		// The handoff has chosen what crosses when it stops the other. That is
		// when crossing ends, and its journal hangs.
		end, stuck := sync.OnceFunc(func() { _ = os.WriteFile(string(gate), []byte("go\n"), 0o600) }), make(chan struct{})
		m.SetPersistenceCallback(&PersistenceCallback{OnStatusChange: func(id, _ string, _ *int, _ *time.Time) error {
			if id == stopped.ID {
				end()
				<-stuck
				return nil
			}
			close(stuck)
			<-release
			return nil
		}})
		require.Empty(t, handOff(t, m, release))
		require.Equal(t, "completed", crossing.StatusSafe())
		select {
		case <-crossing.done:
			t.Fatal("the journal was not stuck")
		default:
		}
	})

	// Its output is in the handoff, so nothing is lost.
	t.Run("one is handed over", func(t *testing.T) {
		shortGrace(t)
		m, release, stuck := newTestBGManager(), make(chan struct{}), make(chan struct{})
		once := sync.OnceFunc(func() { close(stuck) })
		m.SetPersistenceCallback(&PersistenceCallback{
			OnCreate: func(*BackgroundProcess) error { return nil },
			OnOutput: func(string, []OutputLineWithSeq) error { once(); <-release; return nil },
		})
		m.EnableHandOver()
		gate := newFIFO(t, "gate")
		proc, err := m.StartProcess(context.Background(), StartProcessOptions{
			Command: fmt.Sprintf(`echo one; read _ < %s; echo two`, gate), WorkingDir: t.TempDir(),
		})
		require.NoError(t, err)
		testkit.Receive(t, "the journal to be given the output", stuck)
		procs := handOff(t, m, release)
		require.Len(t, procs, 1)

		dir := filepath.Join(t.TempDir(), "journal")
		after := imageWith(t, dir, procs)
		taken, err := after.GetProcess(proc.ID)
		require.NoError(t, err)
		gate.open(t)
		waitDone(t, taken)
		require.Equal(t, []string{"one", "two"}, texts(t, after, proc.ID, 0))
		require.Equal(t, []string{"one", "two"}, texts(t, imageWith(t, dir, nil), proc.ID, 0), "the journal")
	})

	// One an older release started, whose handoff is the journal's to keep.
	t.Run("a file-backed one is stopped instead", func(t *testing.T) {
		shortGrace(t)
		dir := filepath.Join(t.TempDir(), "journal")
		m, release := journaledManager(t, dir), make(chan struct{})
		proc, err := startFileBacked(t, m, dir, StartProcessOptions{Command: "read _ < " + string(newFIFO(t, "gate")), WorkingDir: t.TempDir()})
		require.NoError(t, err)
		stuck := *m.persistenceCallback
		stuck.OnHandOff = func(string, [2]int64) error { <-release; return errors.New("too late") }
		m.SetPersistenceCallback(&stuck)
		require.Empty(t, handOff(t, m, release))
		require.Equal(t, "killed", proc.StatusSafe())
		require.False(t, alive(proc.GetPID()))
	})

	t.Run("one is stopped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m, release := newTestBGManager(), make(chan struct{})
			m.SetPersistenceCallback(&PersistenceCallback{
				OnStatusChange: func(string, string, *int, *time.Time) error { <-release; return nil },
			})
			m.processes["stopped"] = &BackgroundProcess{
				ID: "stopped", Status: "running", done: make(chan struct{}),
				cmd: &exec.Cmd{}, cancelFunc: func() {}, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{},
			}
			handedOff := make(chan struct{})
			go func() {
				defer close(handedOff)
				m.HandOff(true)
			}()
			select {
			case <-handedOff:
				close(release)
			case <-time.After(time.Minute): // the bubble's clock
				close(release)
				t.Fatal("the handoff waited for the stuck journal")
			}
		})
	})
}
