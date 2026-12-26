package daemonruntime

import (
	"context"
	"sync"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/terminal"
)

// terminalPumpTracker is the terminal output pumps of the current gateway
// stream. A pump belongs to the stream its subscribe came in on: nobody on the
// next one has asked for that output yet, so what it would send there is lost.
type terminalPumpTracker struct {
	mu    sync.Mutex
	pumps map[string]terminalPump // by session id
}

type terminalPump struct {
	stream *gatewaySession
	stop   func()
}

func newTerminalPumpTracker() *terminalPumpTracker {
	return &terminalPumpTracker{pumps: make(map[string]terminalPump)}
}

// start runs subscribe for a session's pump on stream. A session that already
// has one there keeps it, so a repeated subscribe does nothing; one on another
// stream is stopped first.
func (t *terminalPumpTracker) start(id string, stream *gatewaySession, subscribe func() (stop func(), err error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p, ok := t.pumps[id]; ok {
		if p.stream == stream {
			return nil
		}
		p.stop()
		delete(t.pumps, id)
	}
	stop, err := subscribe()
	if err != nil {
		return err
	}
	t.pumps[id] = terminalPump{stream: stream, stop: stop}
	return nil
}

// ended forgets a session's pump on stream, which is over.
func (t *terminalPumpTracker) ended(id string, stream *gatewaySession) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p, ok := t.pumps[id]; ok && p.stream == stream {
		delete(t.pumps, id)
	}
}

// stopStream stops the pumps of a stream that ended. A nil tracker has none.
func (t *terminalPumpTracker) stopStream(stream *gatewaySession) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, p := range t.pumps {
		if p.stream == stream {
			p.stop()
			delete(t.pumps, id)
		}
	}
}

func (t *terminalPumpTracker) stopAll() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, p := range t.pumps {
		p.stop()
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
	// Admitted where the session's processes run (beginTerminalInput), held
	// until Write returns. Only the instant of a write is held, not the
	// session's lifetime (managedRecoveryUse scopes that to where the
	// session was started).
	sid := 0
	if session, ok := tm.GetSession(sessionID); ok {
		if p := session.Process(); p != nil {
			sid = p.Pid
		}
	}
	releaseRecovery, admissionErr := beginTerminalInput(sid)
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

// startTerminalOutputPump sends the session's output, as it comes, on the
// stream its subscribe came in on, until that stream ends; and how the session
// ended: CLOSED when its shell exited or somebody closed it, ERROR otherwise.
// A session this daemon does not have is answered with an ERROR, on which the
// browser opens a new shell. ctx carries the trace of the subscribe
// (TerminalOutputSubscribeMessage.trace_context), for its log lines.
func (d *daemonClient) startTerminalOutputPump(ctx context.Context, stream *gatewaySession, sessionID string) {
	event := func(kind reliantv1.TerminalSessionEvent_EventType, message string) {
		_ = d.reply(stream, &reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalSessionEvent{
			TerminalSessionEvent: &reliantv1.TerminalSessionEvent{SessionId: sessionID, EventType: kind, Message: message},
		}})
	}
	tm := terminalManager()
	if tm == nil {
		logging.WarnContext(ctx, logPrefix+" Cannot start terminal output pump: terminal manager not initialized")
		return
	}
	send := func(chunk []byte) error {
		err := stream.sendOutput(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TerminalOutput{
			TerminalOutput: &reliantv1.TerminalOutputMessage{SessionId: sessionID, Data: append([]byte(nil), chunk...)},
		}})
		if err != nil {
			logSendFailureContext(ctx, logPrefix+" Terminal output kept for the next subscribe", err, "session_id", sessionID)
		}
		return err
	}
	ended := func(session *terminal.Session, err error) {
		d.terminalPumps.ended(sessionID, stream)
		if err != nil {
			terminalFailureLogContext(ctx, err, logPrefix+" Terminal output ended", "session_id", sessionID, "error", err)
			event(reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR, err.Error())
			return
		}
		logging.DebugContext(ctx, logPrefix+" Terminal session ended", "session_id", sessionID, "exit_code", session.ExitCode())
		event(reliantv1.TerminalSessionEvent_EVENT_TYPE_CLOSED, "session closed")
	}
	if err := d.terminalPumps.start(sessionID, stream, func() (func(), error) {
		return tm.Subscribe(sessionID, send, ended)
	}); err != nil {
		terminalFailureLogContext(ctx, err, logPrefix+" Terminal output not subscribed", "session_id", sessionID, "error", err)
		// Not on this goroutine: it reads the stream, and a full send queue
		// would stop it.
		go event(reliantv1.TerminalSessionEvent_EVENT_TYPE_ERROR, err.Error())
		return
	}
	logging.DebugContext(ctx, logPrefix+" Terminal output pump started", "session_id", sessionID)
}
