// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/terminal"
)

// terminalStream is one gateway stream and what the daemon sent on it.
type terminalStream struct {
	*gatewaySession
	mu     sync.Mutex
	broken bool
	out    strings.Builder
	events []*reliantv1.TerminalSessionEvent
}

func (s *terminalStream) Send(msg *reliantv1.DaemonMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken {
		return errors.New("connection reset")
	}
	s.out.Write(msg.GetTerminalOutput().GetData())
	if e := msg.GetTerminalSessionEvent(); e != nil {
		s.events = append(s.events, e)
	}
	return nil
}

func (s *terminalStream) output() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.out.String()
}

func (s *terminalStream) event(t *testing.T) *reliantv1.TerminalSessionEvent {
	t.Helper()
	var event *reliantv1.TerminalSessionEvent
	testkit.Eventually(t, "a session event", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if len(s.events) > 0 {
			event = s.events[0]
		}
		return event != nil
	})
	return event
}

// connectTerminalStream gives d a new gateway stream, its current one.
func connectTerminalStream(t *testing.T, d *daemonClient) *terminalStream {
	t.Helper()
	s := &terminalStream{gatewaySession: newGatewaySession()}
	go s.runSender(s)
	t.Cleanup(s.end)
	d.activateSession(s.gatewaySession)
	return s
}

func (s *terminalStream) subscribe(t *testing.T, d *daemonClient, id string) {
	t.Helper()
	require.NoError(t, d.handleServerMessage(context.Background(), s.gatewaySession, &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_TerminalOutputSubscribe{
			TerminalOutputSubscribe: &reliantv1.TerminalOutputSubscribeMessage{SessionId: id},
		},
	}))
}

// openTerminal opens a session on a plain, silent sh.
func openTerminal(t *testing.T) (*daemonClient, *terminal.Manager, string) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	tm := useTerminalManager(t)
	s, err := tm.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
	return newTestDaemonClient("d", "u"), tm, s.ID
}

func sees(t *testing.T, s *terminalStream, want string) {
	t.Helper()
	testkit.Eventually(t, want+" on the stream", func() bool { return strings.Contains(s.output(), want) })
}

// The pump of a stream that ended reads nothing more, on that stream or the
// next: output waits for the next subscribe. Before, an idle pump lived on and
// sent the first output after a reconnect to a gateway that had no subscriber
// for it yet, and it was lost.
func TestTerminalOutputWaitsForASubscribeOnTheNewStream(t *testing.T) {
	d, tm, id := openTerminal(t)
	first := connectTerminalStream(t, d)
	first.subscribe(t, d, id)
	require.NoError(t, tm.Write(id, []byte("echo one-$((1+1))\n")))
	sees(t, first, "one-2")

	first.end()
	d.sessionEnded(first.gatewaySession)
	second := connectTerminalStream(t, d)
	marker := t.TempDir() + "/ran"
	require.NoError(t, tm.Write(id, []byte("echo two-$((1+1)); : > "+marker+"\n")))
	testkit.Eventually(t, "the command ran", func() bool { return fileIsThere(marker) })
	require.Empty(t, second.output(), "sent before anybody subscribed")

	second.subscribe(t, d, id)
	sees(t, second, "two-2")
}

// A chunk the stream refuses is kept, and sent first after the next subscribe.
func TestTerminalChunkWhoseSendFailedIsSentAgain(t *testing.T) {
	d, tm, id := openTerminal(t)
	first := connectTerminalStream(t, d)
	first.subscribe(t, d, id)
	require.NoError(t, tm.Write(id, []byte("echo one-$((1+1))\n")))
	sees(t, first, "one-2")

	first.mu.Lock()
	first.broken = true
	first.mu.Unlock()
	require.NoError(t, tm.Write(id, []byte("echo two-$((1+1))\n")))
	testkit.Receive(t, "the broken stream's end", first.done)
	d.sessionEnded(first.gatewaySession)

	second := connectTerminalStream(t, d)
	second.subscribe(t, d, id)
	sees(t, second, "two-2")
}

// A repeated subscribe starts no second pump, and one on a new stream while
// the old is still open (a draining gateway) moves the session there.
func TestTerminalSubscribedTwice(t *testing.T) {
	d, tm, id := openTerminal(t)
	first := connectTerminalStream(t, d)
	first.subscribe(t, d, id)
	first.subscribe(t, d, id)
	second := connectTerminalStream(t, d)
	second.subscribe(t, d, id)
	second.subscribe(t, d, id)
	require.NoError(t, tm.Write(id, []byte("echo moved-$((1+1))\n")))
	sees(t, second, "moved-2")
	require.NotContains(t, first.output(), "moved-2")
	require.Equal(t, 1, strings.Count(second.output(), "moved-2"))
	require.Empty(t, first.events)
	require.Empty(t, second.events)
}

// A shell that exits is reported closed, not as an error.
func TestTerminalShellExitIsReportedClosed(t *testing.T) {
	d, tm, id := openTerminal(t)
	s := connectTerminalStream(t, d)
	s.subscribe(t, d, id)
	require.NoError(t, tm.Write(id, []byte("exit 3\n")))
	event := s.event(t)
	require.Equal(t, reliantv1.TerminalSessionEvent_EVENT_TYPE_CLOSED, event.GetEventType(), event.GetMessage())
}

// The server half recognizes this text and has the browser open a new shell.
func TestTerminalSubscribeForAnUnknownSession(t *testing.T) {
	useTerminalManager(t)
	d := newTestDaemonClient("d", "u")
	s := connectTerminalStream(t, d)
	s.subscribe(t, d, "nobody")
	event := s.event(t)
	require.Equal(t, reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR, event.GetEventType())
	require.Contains(t, event.GetMessage(), "session not found")
	require.Equal(t, "nobody", event.GetSessionId())
}

func fileIsThere(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
