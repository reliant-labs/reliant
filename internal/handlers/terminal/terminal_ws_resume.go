// Copyright (c) 2026 Reliant Labs
package terminal

import (
	"context"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

// subscribeTerminal subscribes to a session's output, across its machine's
// reconnects when the router can (resumable).
func subscribeTerminal(ctx context.Context, router toolexec.DaemonRouter, userID, sessionID string) (<-chan *toolexec.TerminalOutputEvent, func(), bool, error) {
	if r, ok := router.(toolexec.ResumableTerminalRouter); ok {
		return r.SubscribeResumableTerminalOutput(ctx, userID, sessionID)
	}
	ch, unsub, err := router.SubscribeTerminalOutput(ctx, userID, sessionID)
	return ch, unsub, false, err
}

// repaintNudge is how long a resumed terminal stays one row off its size: long
// enough for a program to read the wrong size before the right one, since two
// signals it has not handled yet are one. A variable so tests can shrink it.
var repaintNudge = 100 * time.Millisecond

// terminalSize is the browser window's size as the shell was last told it.
type terminalSize struct {
	send func(cols, rows uint32) error

	mu         sync.Mutex
	cols, rows uint32
}

// set records the browser's size and sends it on.
func (s *terminalSize) set(cols, rows uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cols, s.rows = cols, rows
	return s.send(cols, rows)
}

// repaint sends the size again after a reconnect, which may have lost a resize
// and some output with it. A full-screen program draws what is missing only
// when it is told its window changed, and the kernel does not signal a size
// that is the same as before: so one row off, then the real size. Rows, not
// columns: a shell rewraps its prompt when the width changes.
func (s *terminalSize) repaint(ctx context.Context) error {
	s.mu.Lock()
	cols, rows := s.cols, s.rows
	if cols == 0 || rows == 0 {
		s.mu.Unlock()
		return nil // the browser has not said; set will
	}
	off := rows - 1
	if off == 0 {
		off = rows + 1
	}
	err := s.send(cols, off)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(repaintNudge):
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.send(s.cols, s.rows) // the size now, which may be newer
}
