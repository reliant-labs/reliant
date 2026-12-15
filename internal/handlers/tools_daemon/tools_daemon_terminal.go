package tools_daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// Compile-time check: the gateway carries the bridge's trace context to the
// daemon with streamed terminal and process traffic.
var _ toolexec.DaemonStreamTraceSender = (*Service)(nil)

// terminalOutputSendTimeout bounds how long dispatchTerminalEvent waits for a
// subscriber with a full queue. The wait runs on the daemon's receive loop,
// so it holds up the rest of that daemon's traffic, and through gRPC flow
// control backpressures the daemon's PTY reads — which is what makes the
// stream lossless. The subscriber is the NATS forwarder, whose publish is a
// buffered write: one that cannot take a chunk for this long is a stalled
// process, and its session ends with an overflow error rather than stalling
// the daemon further. A variable so tests can shrink it.
var terminalOutputSendTimeout = 2 * time.Second

// dispatchTerminalEvent sends a terminal output event to all subscribers for
// the session, in order and without loss: it waits for a full subscriber (see
// terminalOutputSendTimeout), and a subscriber still full after that is
// unregistered and its session ended with an overflow error.
func (c *daemonConnection) dispatchTerminalEvent(evt *toolexec.TerminalOutputEvent) {
	c.terminalSubsMu.Lock()
	subs := c.terminalSubs[evt.SessionID]
	// Copy slice to release lock quickly.
	subsCopy := make([]*toolexec.TerminalOutputQueue, len(subs))
	copy(subsCopy, subs)
	c.terminalSubsMu.Unlock()

	for _, sub := range subsCopy {
		if err := sub.Send(evt); errors.Is(err, toolexec.ErrTerminalOutputOverflow) {
			c.removeTerminalSub(evt.SessionID, sub)
			observability.TerminalOutputOverflowTotal.WithLabelValues("gateway").Inc()
			logging.Warn(LOG_PREFIX_TOOLS_DAEMON+" Terminal output subscriber fell behind; ending the session",
				"session_id", evt.SessionID, "user_id", c.userID, "daemon_id", c.daemonID,
				"timeout", terminalOutputSendTimeout)
		}
	}
}

// removeTerminalSub unregisters sub from sessionID's subscribers.
func (c *daemonConnection) removeTerminalSub(sessionID string, sub *toolexec.TerminalOutputQueue) {
	c.terminalSubsMu.Lock()
	defer c.terminalSubsMu.Unlock()
	subs := c.terminalSubs[sessionID]
	for i, s := range subs {
		if s == sub {
			c.terminalSubs[sessionID] = append(subs[:i], subs[i+1:]...)
			break
		}
	}
	if len(c.terminalSubs[sessionID]) == 0 {
		delete(c.terminalSubs, sessionID)
	}
}

// dispatchProcessOutputEvent sends a process output event to all subscribers for the process.
func (c *daemonConnection) dispatchProcessOutputEvent(evt *toolexec.ProcessOutputEvent) {
	c.processOutputSubsMu.Lock()
	subs := c.processOutputSubs[evt.ProcessID]
	subsCopy := make([]chan *toolexec.ProcessOutputEvent, len(subs))
	copy(subsCopy, subs)
	c.processOutputSubsMu.Unlock()

	for _, ch := range subsCopy {
		select {
		case ch <- evt:
		default:
		}
	}
}

// closeAllSubscribers closes all terminal and process output subscriber channels.
// Called when a daemon disconnects.
func (c *daemonConnection) closeAllSubscribers() {
	c.terminalSubsMu.Lock()
	for sessionID, subs := range c.terminalSubs {
		for _, sub := range subs {
			sub.Close()
		}
		delete(c.terminalSubs, sessionID)
	}
	c.terminalSubsMu.Unlock()

	c.processOutputSubsMu.Lock()
	for processID, subs := range c.processOutputSubs {
		for _, ch := range subs {
			close(ch)
		}
		delete(c.processOutputSubs, processID)
	}
	c.processOutputSubsMu.Unlock()
}

// SendTerminalInput sends raw PTY input bytes to the daemon for a terminal session.
func (s *Service) SendTerminalInput(userID, daemonID string, sessionID string, data []byte) error {
	return s.SendTerminalInputContext(context.Background(), userID, daemonID, sessionID, data)
}

// SendTerminalInputContext is SendTerminalInput carrying ctx's trace context
// to the daemon, which continues it in its log lines
// (toolexec.DaemonStreamTraceSender).
func (s *Service) SendTerminalInputContext(ctx context.Context, userID, daemonID string, sessionID string, data []byte) error {
	msg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_TerminalInput{
			TerminalInput: &reliantv1.TerminalInputMessage{
				SessionId:    sessionID,
				Data:         data,
				TraceContext: traceContextOf(ctx),
			},
		},
	}
	return s.sendToDaemon(userID, daemonID, msg)
}

// SendTerminalResize sends a terminal resize request to the daemon.
func (s *Service) SendTerminalResize(userID, daemonID string, sessionID string, cols, rows uint32) error {
	return s.SendTerminalResizeContext(context.Background(), userID, daemonID, sessionID, cols, rows)
}

// SendTerminalResizeContext is SendTerminalResize carrying ctx's trace
// context, as SendTerminalInputContext.
func (s *Service) SendTerminalResizeContext(ctx context.Context, userID, daemonID string, sessionID string, cols, rows uint32) error {
	msg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_TerminalResize{
			TerminalResize: &reliantv1.TerminalResizeMessage{
				SessionId:    sessionID,
				Cols:         cols,
				Rows:         rows,
				TraceContext: traceContextOf(ctx),
			},
		},
	}
	return s.sendToDaemon(userID, daemonID, msg)
}

// SubscribeTerminalOutput registers a subscriber for terminal output for a session.
// Returns a channel that receives events, an unsubscribe function, and an error.
func (s *Service) SubscribeTerminalOutput(userID, daemonID string, sessionID string) (<-chan *toolexec.TerminalOutputEvent, func(), error) {
	return s.SubscribeTerminalOutputContext(context.Background(), userID, daemonID, sessionID)
}

// SubscribeTerminalOutputContext is SubscribeTerminalOutput carrying ctx's
// trace context on the subscribe, as SendTerminalInputContext.
func (s *Service) SubscribeTerminalOutputContext(ctx context.Context, userID, daemonID string, sessionID string) (<-chan *toolexec.TerminalOutputEvent, func(), error) {
	conn, err := s.connForUser(userID, daemonID)
	if err != nil {
		return nil, nil, err
	}

	sub := toolexec.NewTerminalOutputQueue(sessionID, toolexec.TerminalOutputQueueCapacity, terminalOutputSendTimeout)

	// Register the subscriber BEFORE sending the subscribe message so no
	// dispatched output can be dropped between the daemon starting its pump and
	// the subscriber being registered.
	conn.terminalSubsMu.Lock()
	conn.terminalSubs[sessionID] = append(conn.terminalSubs[sessionID], sub)
	conn.terminalSubsMu.Unlock()

	// Send the terminal-output-subscribe message to the daemon. This is what
	// starts the PTY output pump on the daemon side — mirroring the
	// process-output subscribe flow — so the initial shell prompt is buffered
	// until the full subscriber chain is established.
	subMsg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_TerminalOutputSubscribe{
			TerminalOutputSubscribe: &reliantv1.TerminalOutputSubscribeMessage{
				SessionId:    sessionID,
				TraceContext: traceContextOf(ctx),
			},
		},
	}
	if err := s.sendToDaemon(userID, daemonID, subMsg); err != nil {
		// Roll back the registration on failure.
		conn.removeTerminalSub(sessionID, sub)
		sub.Close()
		return nil, nil, fmt.Errorf("send terminal output subscribe: %w", err)
	}

	unsub := func() {
		conn.removeTerminalSub(sessionID, sub)
		sub.Close()
	}

	return sub.C(), unsub, nil
}

// SubscribeProcessOutput registers a subscriber for process output.
// It sends a ProcessOutputSubscribe message to the daemon and returns a channel
// that receives output events. The unsubscribe function sends an unsubscribe message
// and removes the subscriber.
func (s *Service) SubscribeProcessOutput(userID, daemonID string, processID string, newOnly bool) (<-chan *toolexec.ProcessOutputEvent, func(), error) {
	return s.SubscribeProcessOutputContext(context.Background(), userID, daemonID, processID, newOnly)
}

// SubscribeProcessOutputContext is SubscribeProcessOutput carrying ctx's trace
// context on the subscribe, as SendTerminalInputContext.
func (s *Service) SubscribeProcessOutputContext(ctx context.Context, userID, daemonID string, processID string, newOnly bool) (<-chan *toolexec.ProcessOutputEvent, func(), error) {
	conn, err := s.connForUser(userID, daemonID)
	if err != nil {
		return nil, nil, err
	}

	// Send subscribe message to daemon.
	subMsg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_ProcessOutputSubscribe{
			ProcessOutputSubscribe: &reliantv1.ProcessOutputSubscribeMessage{
				ProcessId:    processID,
				NewOnly:      newOnly,
				TraceContext: traceContextOf(ctx),
			},
		},
	}
	if err := s.sendToDaemon(userID, daemonID, subMsg); err != nil {
		return nil, nil, fmt.Errorf("send process output subscribe: %w", err)
	}

	ch := make(chan *toolexec.ProcessOutputEvent, 128)

	conn.processOutputSubsMu.Lock()
	conn.processOutputSubs[processID] = append(conn.processOutputSubs[processID], ch)
	conn.processOutputSubsMu.Unlock()

	unsub := func() {
		// Remove subscriber.
		conn.processOutputSubsMu.Lock()
		subs := conn.processOutputSubs[processID]
		for i, sub := range subs {
			if sub == ch {
				conn.processOutputSubs[processID] = append(subs[:i], subs[i+1:]...)
				break
			}
		}
		remaining := len(conn.processOutputSubs[processID])
		if remaining == 0 {
			delete(conn.processOutputSubs, processID)
		}
		conn.processOutputSubsMu.Unlock()

		// Send unsubscribe message to daemon if no more subscribers.
		if remaining == 0 {
			unsubMsg := &reliantv1.ServerMessage{
				Message: &reliantv1.ServerMessage_ProcessOutputUnsubscribe{
					ProcessOutputUnsubscribe: &reliantv1.ProcessOutputUnsubscribeMessage{
						ProcessId: processID,
					},
				},
			}
			_ = s.sendToDaemon(userID, daemonID, unsubMsg) // best-effort
		}
	}

	return ch, unsub, nil
}
