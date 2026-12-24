// Copyright (c) 2026 Reliant Labs
package terminal

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

type sentSize struct{ cols, rows uint32 }

// resumableRouter is a router that keeps terminals across reconnects.
type resumableRouter struct {
	*terminalCommandRouter
	output chan *toolexec.TerminalOutputEvent
	sizes  chan sentSize
}

func (r *resumableRouter) SubscribeResumableTerminalOutput(context.Context, string, string) (<-chan *toolexec.TerminalOutputEvent, func(), bool, error) {
	return r.output, func() {}, true, nil
}

func (r *resumableRouter) SendTerminalResize(_ context.Context, _, _ string, cols, rows uint32) error {
	r.sizes <- sentSize{cols, rows}
	return nil
}

func (r *resumableRouter) nextSize(t *testing.T) sentSize {
	t.Helper()
	select {
	case s := <-r.sizes:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("no resize was sent to the shell")
		return sentSize{}
	}
}

func dialResumable(t *testing.T) (*resumableRouter, *websocket.Conn) {
	t.Helper()
	router := &resumableRouter{terminalCommandRouter: newTerminalCommandRouter(),
		output: make(chan *toolexec.TerminalOutputEvent, 8), sizes: make(chan sentSize, 8)}
	srv := httptest.NewServer(TerminalWSHandler(router, staticTokenValidator{userID: terminalTestUserID}))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/?token=test&workingDir=/tmp", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	init := readWS(t, conn)
	require.Equal(t, "init", init.Type)
	require.True(t, init.Resumable)
	return router, conn
}

func readWS(t *testing.T, conn *websocket.Conn) wsMessage {
	t.Helper()
	var msg wsMessage
	require.NoError(t, conn.ReadJSON(&msg))
	return msg
}

func streamEvent(c toolexec.TerminalStreamChange) *toolexec.TerminalOutputEvent {
	return &toolexec.TerminalOutputEvent{Stream: c}
}

// The browser is told of the pause and the resume, in the same connection and
// session, with the output around them in order. A character cut by the drop
// is completed by the rest of it.
func TestTerminalWS_PauseAndResumeKeepTheSession(t *testing.T) {
	router, conn := dialResumable(t)
	router.output <- dataEvent("a\xe2\x82")
	require.Equal(t, wsMessage{Type: "output", Data: "a"}, readWS(t, conn))
	router.output <- streamEvent(toolexec.TerminalStreamPaused)
	require.Equal(t, wsMessage{Type: wsPaused}, readWS(t, conn))
	router.output <- streamEvent(toolexec.TerminalStreamResumed)
	require.Equal(t, wsMessage{Type: wsResumed}, readWS(t, conn))
	router.output <- dataEvent("\xacb")
	require.Equal(t, wsMessage{Type: "output", Data: "€b"}, readWS(t, conn))
	require.Empty(t, router.closeCommands())
}

// After a resume the shell is told a size it does not have, then the real one:
// the kernel signals a program only when the size changes.
func TestTerminalWS_ResumeResendsTheSizeSoProgramsRepaint(t *testing.T) {
	router, conn := dialResumable(t)
	require.NoError(t, conn.WriteJSON(wsResizeMessage{Type: "resize", Cols: 120, Rows: 40}))
	require.Equal(t, sentSize{120, 40}, router.nextSize(t))

	router.output <- streamEvent(toolexec.TerminalStreamPaused)
	require.Equal(t, wsPaused, readWS(t, conn).Type)
	// Lost on its way to the machine, but it is the size to come back to.
	require.NoError(t, conn.WriteJSON(wsResizeMessage{Type: "resize", Cols: 100, Rows: 30}))
	require.Equal(t, sentSize{100, 30}, router.nextSize(t))

	router.output <- streamEvent(toolexec.TerminalStreamResumed)
	require.Equal(t, sentSize{100, 29}, router.nextSize(t))
	require.Equal(t, sentSize{100, 30}, router.nextSize(t))
}

// The machine came back without the shell: the browser is told, by code, and
// the connection ends so that it opens a new one.
func TestTerminalWS_SessionGoneEndsTheConnection(t *testing.T) {
	router, conn := dialResumable(t)
	router.output <- streamEvent(toolexec.TerminalStreamResumed)
	require.Equal(t, wsResumed, readWS(t, conn).Type)
	router.output <- &toolexec.TerminalOutputEvent{Error: "session not found: daemon-session-1"}
	msg := readWS(t, conn)
	require.Equal(t, "error", msg.Type)
	require.Equal(t, wsErrorSessionGone, msg.Code)
	requireServerClose(t, conn, websocket.CloseInternalServerErr)
}

// With a router that cannot resume, init is what it was before the field.
func TestTerminalWS_InitOmitsResumableWithoutSupport(t *testing.T) {
	srv := httptest.NewServer(TerminalWSHandler(newTerminalCommandRouter(), staticTokenValidator{userID: terminalTestUserID}))
	t.Cleanup(srv.Close)
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/?token=test", nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	_, raw, err := conn.ReadMessage()
	require.NoError(t, err)
	require.Contains(t, string(raw), `"type":"init"`)
	require.NotContains(t, string(raw), "resumable")
}
