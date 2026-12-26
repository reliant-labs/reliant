// Copyright (c) 2025 Reliant Labs
package terminal

import (
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/aymanbagabas/go-pty"
	"github.com/gorilla/websocket"
)

// Session represents a terminal session with a PTY
type Session struct {
	ID     string
	UserID string // Owner of this session for access control
	CMD    *pty.Cmd
	// adopted is the shell of a session the previous daemon image handed
	// over (handoff.go); CMD and sandboxed are nil then.
	adopted *os.Process
	// sandboxed is the shell of a credentials-none session on Unix, started
	// on the PTY in the credential sandbox (startShell); CMD is nil then.
	sandboxed *exec.Cmd
	// forgetInit drops the sandboxed shell's init from the daemon's process
	// ledger once it has been waited for (proctree.AccountInit); nil for
	// any other session.
	forgetInit func()
	// footprint is what that ledger entry says the init holds, for the next
	// daemon image to enter again.
	footprint  []string
	Conn       *websocket.Conn
	WorkingDir string
	CreatedAt  time.Time
	LastActive time.Time

	dev     device
	writeMu sync.Mutex // one input at a time
	// unsent is what was read and not delivered (output.go). The reader's
	// alone, and between readers whoever stopped the last one.
	unsent []byte

	exited     chan struct{} // closed when the shell has exited; it may not be reaped yet
	over       chan struct{} // closed when it is reaped and the session cleaned up
	finishOnce sync.Once
	exitCode   int  // valid once over is closed
	collected  bool // exitCode was collected before exited was closed

	// mu guards LastActive and what follows.
	mu     sync.Mutex
	done   chan struct{} // closed when the session is cleaned up
	reader *reader
	// frozen: the session is being handed to the next daemon image, which
	// reaps its shell. reaping: this image does.
	frozen, reaping bool
	// unclaimed: it crossed a daemon image swap, or one that failed, and
	// nobody has subscribed to it since.
	unclaimed bool
}

// ExitCode is the shell's exit code, -1 when a signal ended it or it has not
// been collected.
func (s *Session) ExitCode() int {
	select {
	case <-s.over:
		return s.exitCode
	default:
		return -1
	}
}

// Process is the session's shell process (the sandbox's init for a
// credentials-none session), or nil before it started.
func (s *Session) Process() *os.Process {
	switch {
	case s.CMD != nil:
		return s.CMD.Process
	case s.sandboxed != nil:
		return s.sandboxed.Process
	}
	return s.adopted
}

// reap waits for the session's shell and returns its exit code.
func (s *Session) reap() int {
	var state *os.ProcessState
	switch {
	case s.CMD != nil:
		_ = s.CMD.Wait() // a non-zero exit is an error here; the state has it
		state = s.CMD.ProcessState
	case s.sandboxed != nil:
		_ = s.sandboxed.Wait()
		state = s.sandboxed.ProcessState
	case s.adopted != nil:
		state, _ = s.adopted.Wait()
	}
	if s.forgetInit != nil {
		s.forgetInit()
	}
	if state == nil {
		return -1
	}
	return state.ExitCode()
}

// ResizeMessage represents terminal resize event
type ResizeMessage struct {
	Cols uint16 `json:"cols"`
	Rows uint16 `json:"rows"`
}

// InputMessage represents terminal input from client
type InputMessage struct {
	Type string `json:"type"` // "input" or "resize"
	Data string `json:"data"` // For input type
	Cols uint16 `json:"cols"` // For resize type
	Rows uint16 `json:"rows"` // For resize type
}

// OutputMessage represents terminal output to client
type OutputMessage struct {
	Type string `json:"type"` // "output", "error", "exit", "init"
	Data string `json:"data"`
	Code int    `json:"code,omitempty"` // Exit code for "exit" type
	PID  int    `json:"pid,omitempty"`  // Process ID for "init" type
}
