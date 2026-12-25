// Copyright (c) 2026 Reliant Labs
//go:build !windows

package terminal

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// screen is what one subscriber received.
type screen struct {
	mu     sync.Mutex
	out    strings.Builder
	chunks int
	refuse int // the chunk to refuse, from 1; 0 is none
	ended  chan error
}

func newScreen() *screen { return &screen{ended: make(chan error, 1)} }

func (s *screen) send(b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chunks++
	if s.refuse != 0 && s.chunks >= s.refuse {
		return errors.New("the stream is gone")
	}
	s.out.Write(b)
	return nil
}

func (s *screen) over(_ *Session, err error) { s.ended <- err }

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.String()
}

// startSession opens a session on a plain sh, which starts at once and prints
// nothing of the machine's.
func startSession(t *testing.T) (*Manager, *Session) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	m := NewManager()
	t.Cleanup(m.Cleanup)
	s, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
	return m, s
}

func subscribe(t *testing.T, m *Manager, s *Session, on *screen) func() {
	t.Helper()
	stop, err := m.Subscribe(s.ID, on.send, on.over)
	require.NoError(t, err)
	return stop
}

func typeLine(t *testing.T, m *Manager, s *Session, line string) {
	t.Helper()
	require.NoError(t, m.Write(s.ID, []byte(line+"\n")))
}

func numbers(from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "n%d\r\n", i)
	}
	return b.String()
}

// A shell that exits ends its session with its last output and its exit code,
// and without an error: reading a terminal nobody has open fails with EIO,
// which the browser used to be shown as one.
func TestAShellsExitIsNotAnError(t *testing.T) {
	m, s := startSession(t)
	on := newScreen()
	subscribe(t, m, s, on)
	typeLine(t, m, s, "echo last-$((40+2)); exit 3")
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	require.Contains(t, on.String(), "last-42\r\n")
	require.Equal(t, 3, s.ExitCode())
	_, open := m.GetSession(s.ID)
	require.False(t, open)
}

// A process the shell left behind keeps the terminal open. The session ends
// all the same.
func TestAProcessLeftBehindDoesNotKeepTheSession(t *testing.T) {
	m, s := startSession(t)
	on := newScreen()
	subscribe(t, m, s, on)
	typeLine(t, m, s, "trap '' HUP; sleep 30 & exit 4")
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	require.Equal(t, 4, s.ExitCode())
}

// The limit on reading after the exit counts waiting for output, not for the
// subscriber: one whose stream is slow gets all that is left too.
func TestASlowSubscriberGetsTheOutputLeftAtTheExit(t *testing.T) {
	if !stoppableReads {
		t.Skip("a session is closed exitDrain after the exit here")
	}
	m, s := startSession(t)
	const last = 1000 // more than one read takes, less than the terminal holds
	typeLine(t, m, s, fmt.Sprintf("stty -echo; PS1=; i=0; while [ $i -lt %d ]; do i=$((i+1)); echo n$i; done; exit 0", last))
	testkit.Receive(t, "the shell's exit", s.exited)

	on := newScreen()
	_, err := m.Subscribe(s.ID, func(b []byte) error {
		if on.String() == "" {
			<-time.After(exitDrain + exitDrain/10)
		}
		return on.send(b)
	}, on.over)
	require.NoError(t, err)
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	got := on.String()
	require.True(t, strings.HasSuffix(got, numbers(1, last)), "output lost; its end: %q", got[max(0, len(got)-200):])
	require.Greater(t, on.chunks, 1, "it came in one read, which does not show the limit")
}

// A subscriber that is stopped, or whose stream refuses a chunk, costs nothing:
// the next one gets every byte after what was delivered, once and in order.
func TestOutputWaitsForTheNextSubscriber(t *testing.T) {
	if !stoppableReads {
		t.Skip("a read cannot be stopped here")
	}
	m, s := startSession(t)
	gate := filepath.Join(t.TempDir(), "go")
	const last = 20000
	typeLine(t, m, s, fmt.Sprintf("stty -echo; PS1=; mkfifo %s; read x < %s; i=0; while [ $i -lt %d ]; do i=$((i+1)); echo n$i; done; exit 0", gate, gate, last))

	var all strings.Builder
	idle := newScreen()
	stop := subscribe(t, m, s, idle)
	testkit.Eventually(t, "the shell waits", func() bool { return fileExists(gate) })
	stop() // in the middle of a read
	require.NoError(t, writeLine(gate))

	var end error
	for i := 0; ; i++ {
		on := newScreen()
		on.refuse = 3 + i%5
		if i > 200 {
			on.refuse = 0
		}
		stop := subscribe(t, m, s, on)
		done := false
		testkit.Eventually(t, "the subscriber's end", func() bool {
			select {
			case end = <-on.ended:
				done = true
				return true
			default:
			}
			on.mu.Lock()
			defer on.mu.Unlock()
			return on.refuse != 0 && on.chunks >= on.refuse
		})
		stop()
		all.WriteString(on.String())
		if done {
			break
		}
	}
	require.NoError(t, end)
	got := idle.String() + all.String()
	require.Contains(t, got, "n1\r\n")
	require.True(t, strings.HasSuffix(got, numbers(1, last)), "output lost, repeated or reordered; its end: %q", got[max(0, len(got)-200):])
}

// One subscriber at a time, and the session's own answer for an unknown one.
func TestSubscribeRefusals(t *testing.T) {
	m, s := startSession(t)
	stop := subscribe(t, m, s, newScreen())
	_, err := m.Subscribe(s.ID, newScreen().send, newScreen().over)
	require.ErrorIs(t, err, ErrSubscribed)
	stop()
	subscribe(t, m, s, newScreen())
	_, err = m.Subscribe("nobody", newScreen().send, newScreen().over)
	require.EqualError(t, err, "session not found: nobody")
}

// Closing a session ends its reader as an exit does, and reaps its shell.
func TestCloseSessionEndsTheReader(t *testing.T) {
	m, s := startSession(t)
	on := newScreen()
	subscribe(t, m, s, on)
	require.NoError(t, m.CloseSession(s.ID))
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	testkit.Receive(t, "the shell reaped", s.over)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeLine opens the gate of a shell that reads path, a FIFO.
func writeLine(path string) error { return os.WriteFile(path, []byte("\n"), 0o600) }
