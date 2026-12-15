package daemonruntime

import (
	"context"
	"io"
	"sync"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

const terminalReadBufSize = 4096

// terminalPumpTracker tracks active terminal output pumps so they can be
// stopped when the daemon disconnects or a session is closed.
type terminalPumpTracker struct {
	mu    sync.Mutex
	pumps map[string]func() // sessionID -> stop function
}

func newTerminalPumpTracker() *terminalPumpTracker {
	return &terminalPumpTracker{
		pumps: make(map[string]func()),
	}
}

// addIfAbsent registers stop for id and returns true. If a pump is already
// registered for id it does nothing and returns false, so a duplicate
// terminal-output-subscribe cannot start a second goroutine reading the same
// PTY (and leak the first pump's stop func).
func (t *terminalPumpTracker) addIfAbsent(id string, stop func()) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.pumps[id]; exists {
		return false
	}
	t.pumps[id] = stop
	return true
}

func (t *terminalPumpTracker) remove(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.pumps, id)
}

func (t *terminalPumpTracker) stopAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, stop := range t.pumps {
		stop()
		delete(t.pumps, id)
	}
}

// handleTerminalInput writes raw bytes into the PTY for the given session.
func (d *daemonClient) handleTerminalInput(
	msg *reliantv1.TerminalInputMessage,
) {
	// Log lines for this input carry the trace of the gateway span that
	// forwarded it (TerminalInputMessage.trace_context).
	ctx := streamContext(msg.GetTraceContext())
	tm := terminalManager()
	if tm == nil {
		logging.WarnContext(ctx, logPrefix+" Terminal input received but terminal manager not initialized")
		return
	}
	sessionID := msg.GetSessionId()
	data := msg.GetData()
	if sessionID == "" || len(data) == 0 {
		return
	}
	// Input can reach any path: the shell may have cd'd since it started, and
	// the input itself may cd. So it is admitted with an unknown scope, held
	// until Write returns: no worktree can be leased while input is being
	// written, and input is refused while any worktree is being retired.
	// Only the instant of a write is held, not the session's lifetime
	// (managedRecoveryUse scopes that to where the session was started).
	releaseRecovery, admissionErr := beginRecoveryWorkAnywhere()
	if admissionErr != nil {
		_ = d.send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalSessionEvent{
			TerminalSessionEvent: &reliantv1.TerminalSessionEvent{SessionId: sessionID,
				EventType: reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR, Message: admissionErr.Error()},
		}})
		return
	}
	defer releaseRecovery()

	if err := tm.Write(sessionID, data); err != nil {
		terminalFailureLogContext(ctx, err, logPrefix+" Failed to write terminal input",
			"session_id", sessionID, "error", err)
		// Notify the server that the session has an error.
		_ = d.send(&reliantv1.DaemonMessage{
			Message: &reliantv1.DaemonMessage_TerminalSessionEvent{
				TerminalSessionEvent: &reliantv1.TerminalSessionEvent{
					SessionId: sessionID,
					EventType: reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR,
					Message:   err.Error(),
				},
			},
		})
	}
}

// handleTerminalResize resizes the PTY for the given session.
func (d *daemonClient) handleTerminalResize(
	msg *reliantv1.TerminalResizeMessage,
) {
	ctx := streamContext(msg.GetTraceContext())
	tm := terminalManager()
	if tm == nil {
		logging.WarnContext(ctx, logPrefix+" Terminal resize received but terminal manager not initialized")
		return
	}
	sessionID := msg.GetSessionId()
	if sessionID == "" {
		return
	}
	cols := uint16(msg.GetCols())
	rows := uint16(msg.GetRows())

	if err := tm.Resize(sessionID, cols, rows); err != nil {
		terminalFailureLogContext(ctx, err, logPrefix+" Failed to resize terminal",
			"session_id", sessionID, "cols", cols, "rows", rows, "error", err)
		_ = d.send(&reliantv1.DaemonMessage{
			Message: &reliantv1.DaemonMessage_TerminalSessionEvent{
				TerminalSessionEvent: &reliantv1.TerminalSessionEvent{
					SessionId: sessionID,
					EventType: reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR,
					Message:   err.Error(),
				},
			},
		})
	}
}

// startTerminalOutputPump starts a goroutine that continuously reads from
// the PTY for the given session and sends TerminalOutputMessage chunks on
// the stream. It sends a TerminalSessionEvent when the session closes or
// encounters an error. ctx carries the trace of the subscribe that started
// it (TerminalOutputSubscribeMessage.trace_context), for its log lines.
func (d *daemonClient) startTerminalOutputPump(
	ctx context.Context,
	sessionID string,
) {
	tm := terminalManager()
	if tm == nil {
		logging.WarnContext(ctx, logPrefix+" Cannot start terminal output pump: terminal manager not initialized")
		return
	}

	// Create a done channel to signal stop.
	done := make(chan struct{})
	stop := func() {
		select {
		case <-done:
		default:
			close(done)
		}
	}

	// Idempotent: if a pump is already running for this session (e.g. a second
	// subscriber attached, or a duplicate subscribe request), don't start
	// another one — that would double-drain the PTY and leak the first pump.
	if !d.terminalPumps.addIfAbsent(sessionID, stop) {
		return
	}
	logging.DebugContext(ctx, logPrefix+" Terminal output pump started", "session_id", sessionID)

	go func() {
		defer d.terminalPumps.remove(sessionID)

		buf := make([]byte, terminalReadBufSize)
		for {
			// Check if we've been told to stop.
			select {
			case <-done:
				return
			default:
			}

			n, err := tm.Read(sessionID, buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				sendErr := d.send(&reliantv1.DaemonMessage{
					Message: &reliantv1.DaemonMessage_TerminalOutput{
						TerminalOutput: &reliantv1.TerminalOutputMessage{
							SessionId: sessionID,
							Data:      chunk,
						},
					},
				})
				if sendErr != nil {
					logSendFailureContext(ctx, logPrefix+" Failed to send terminal output",
						sendErr, "session_id", sessionID)
					return
				}
			}

			if err != nil {
				eventType := reliantv1.TerminalSessionEvent_EVENT_TYPE_CLOSED
				msg := "session closed"
				if err != io.EOF {
					eventType = reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR
					msg = err.Error()
				}
				_ = d.send(&reliantv1.DaemonMessage{
					Message: &reliantv1.DaemonMessage_TerminalSessionEvent{
						TerminalSessionEvent: &reliantv1.TerminalSessionEvent{
							SessionId: sessionID,
							EventType: eventType,
							Message:   msg,
						},
					},
				})
				return
			}
		}
	}()
}
