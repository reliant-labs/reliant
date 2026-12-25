// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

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
