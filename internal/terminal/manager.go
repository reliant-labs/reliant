// Copyright (c) 2025 Reliant Labs
//
// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: PTY session manager for the in-app terminal; OS process lifecycle owned by the daemon
package terminal

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aymanbagabas/go-pty"
	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
)

// defaultMaxSessions caps how many terminal sessions one Manager holds.
//
// Every session owns a PTY, and PTYs are a small machine-wide pool shared by
// every program on the host (macOS: kern.tty.ptmx_max, 511 by default). A
// caller that creates sessions without closing them therefore breaks far
// more than terminals: one daemon once held 501 orphaned shells, and no
// program on the machine could open a terminal ("forkpty: Device not
// configured"). The cap keeps a leak anywhere above this package inside the
// daemon's own share of the pool. It is far above any real number of
// simultaneously open terminal tabs.
const defaultMaxSessions = 64

// Manager manages terminal sessions
type Manager struct {
	sessions map[string]*Session
	mu       sync.RWMutex

	// createMu serializes CreateSession so that making room for a session
	// and adding it are one step, and maxSessions is a hard bound.
	createMu    sync.Mutex
	maxSessions int
	// handingOff: the sessions are going to the next daemon image, and no
	// new one starts (HandOff). Set under createMu, unless a start holds that
	// for too long: it is then refused when it adds its session, under mu.
	handingOff atomic.Bool
	// adoptMu is held from HandOff to its takeBack, and by AdoptInherited:
	// a session of the previous image is either still to be taken, and
	// passed on as it is, or one of sessions, never in between.
	adoptMu sync.Mutex
	// inputStopped refuses input (StopInput).
	inputStopped atomic.Bool
}

// NewManager creates a new terminal manager
func NewManager() *Manager {
	return &Manager{
		sessions:    make(map[string]*Session),
		maxSessions: defaultMaxSessions,
	}
}

// CreateSession creates a new terminal session owned by the given user.
// If userID is empty the session is unscoped: the daemon's sessions are, since
// each daemon stream already serves exactly one user (cmd_terminal.go).
//
// At the session cap, the least-recently-active session is closed to make
// room. See defaultMaxSessions.
//
// A workingDir the shell cannot start in fails with ErrWorkingDirUnavailable
// rather than starting the shell somewhere else; see resolveWorkingDir. The
// session's WorkingDir is where the shell actually started.
func (m *Manager) CreateSession(workingDir string, userID string) (*Session, error) {
	return m.CreateSessionWith(workingDir, userID, SessionOptions{})
}

// SessionOptions are how a session's shell is started.
type SessionOptions struct {
	// CredentialsNone starts the shell with no GitHub, git, ssh or cloud
	// credentials: the environment WithoutCredentials leaves, and on Linux
	// the credential sandbox (credsandbox.WrapTerminal), as a
	// `credentials: none` command gets. An org that forces `credentials:
	// none` on its machines stamps the terminals opened for its work with it
	// (control-plane docs/design/org-policies.md §5.4).
	CredentialsNone bool
}

// CreateSessionWith is CreateSession with opts. A credentials-none shell the
// sandbox refuses to start is an error, never a shell with credentials.
func (m *Manager) CreateSessionWith(workingDir string, userID string, opts SessionOptions) (*Session, error) {
	// Before anything else: a request that is going to be refused must not
	// evict a live session to make room for itself.
	workingDir, err := resolveWorkingDir(workingDir)
	if err != nil {
		return nil, err
	}

	m.createMu.Lock()
	defer m.createMu.Unlock()
	if m.handingOff.Load() {
		return nil, ErrRestartingForUpdate
	}

	// Free PTYs before opening one: at the cap, the pool may be what is
	// exhausted.
	m.makeRoomForSession()

	sessionID := uuid.New().String()

	// Get default shell for the OS
	shell, args := GetDefaultShell()

	// Create PTY
	ptty, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("failed to create PTY: %w", err)
	}

	// DON'T configure termios - go-pty already sets it up correctly
	// The default PTY configuration works properly with shells

	// Set initial terminal size (default to 80x24)
	if err := ptty.Resize(80, 24); err != nil {
		logging.Warn("[Terminal] Failed to set initial terminal size", "error", err)
	}

	env := GetShellEnv(workingDir)
	if opts.CredentialsNone {
		env = credentialsNoneShellEnv(env)
	}

	// Start the shell
	session := &Session{
		ID:         sessionID,
		UserID:     userID,
		WorkingDir: workingDir,
		CreatedAt:  time.Now(),
		LastActive: time.Now(),
		done:       make(chan struct{}),
		exited:     make(chan struct{}),
		over:       make(chan struct{}),
	}
	if err := startShell(session, ptty, shell, args, workingDir, env, opts); err != nil {
		ptty.Close()
		return nil, err
	}
	if session.dev, err = newDevice(ptty); err != nil {
		ptty.Close()
		_ = session.Process().Kill()
		go session.reap()
		return nil, fmt.Errorf("failed to take over the PTY: %w", err)
	}

	// Steer the kernel OOM killer toward the terminal's shell (and, via
	// inheritance, everything the user runs in it) rather than the daemon.
	// No-op outside Linux; best-effort everywhere.
	if p := session.Process(); p != nil {
		if err := osutil.AdjustChildOOMScore(p.Pid); err != nil {
			logging.Debug("[Terminal] Failed to adjust shell oom_score_adj", "pid", p.Pid, "error", err)
		}
	}

	// Store session
	m.mu.Lock()
	refused := m.handingOff.Load()
	if !refused {
		m.sessions[sessionID] = session
	}
	m.mu.Unlock()
	if refused {
		_ = m.cleanupSession(session)
		go session.reap()
		return nil, ErrRestartingForUpdate
	}

	// Monitor process exit
	go m.monitorProcess(session)

	return session, nil
}

// makeRoomForSession closes the least-recently-active sessions until one more
// fits under maxSessions. The caller must hold createMu.
//
// Hitting the cap means sessions are being created and not closed: no real
// user keeps this many terminals open. An orphaned session never sees input
// or output again, so it sorts oldest and goes first, ahead of any terminal
// someone is using.
func (m *Manager) makeRoomForSession() {
	m.mu.RLock()
	candidates := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		candidates = append(candidates, session)
	}
	m.mu.RUnlock()

	excess := len(candidates) - m.maxSessions + 1
	if excess <= 0 {
		return
	}

	lastActive := make(map[*Session]time.Time, len(candidates))
	for _, session := range candidates {
		lastActive[session] = session.lastActive()
	}
	sort.Slice(candidates, func(i, j int) bool {
		return lastActive[candidates[i]].Before(lastActive[candidates[j]])
	})

	for _, session := range candidates[:excess] {
		m.mu.Lock()
		// A concurrent close or shell exit may have removed it already.
		current, stillOpen := m.sessions[session.ID]
		if stillOpen && current == session {
			delete(m.sessions, session.ID)
		}
		m.mu.Unlock()
		if !stillOpen || current != session {
			continue
		}

		logging.Warn("[Terminal] Session cap reached, closing least-recently-active session. "+
			"Something is creating terminal sessions without closing them",
			"sessionID", session.ID, "lastActive", lastActive[session], "maxSessions", m.maxSessions)
		if err := m.cleanupSession(session); err != nil {
			logging.Warn("[Terminal] Cleanup errors", "sessionID", session.ID, "error", err)
		}
	}
}

// LastActiveAt is when the session last saw input or output.
func (s *Session) LastActiveAt() time.Time { return s.lastActive() }

// lastActive returns when the session last saw input or output.
func (s *Session) lastActive() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.LastActive
}

// GetSession retrieves a session by ID
func (m *Manager) GetSession(sessionID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, ok := m.sessions[sessionID]
	return session, ok
}

// notFound is the answer for a session this daemon does not have. The
// api-server recognizes the text and has the browser open a new shell.
func notFound(sessionID string) error { return fmt.Errorf("session not found: %s", sessionID) }

// CloseSession closes and cleans up a terminal session
func (m *Manager) CloseSession(sessionID string) error {
	m.mu.Lock()
	session, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return notFound(sessionID)
	}
	session.mu.Lock()
	frozen := session.frozen
	session.mu.Unlock()
	if frozen {
		m.mu.Unlock()
		return ErrRestartingForUpdate
	}
	delete(m.sessions, sessionID)
	m.mu.Unlock()

	return m.cleanupSession(session)
}

// cleanupSession cleans up session resources
func (m *Manager) cleanupSession(session *Session) error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.cleanup()
}

// closed reports whether the session was cleaned up. s.mu is held.
func (s *Session) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// cleanup is cleanupSession with session.mu held.
func (s *Session) cleanup() error {
	if s.closed() {
		return nil
	}
	close(s.done)

	var errs []error

	// Close PTY
	if s.dev != nil {
		if err := s.dev.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			errs = append(errs, fmt.Errorf("close PTY: %w", err))
		}
	}

	// Kill process if still running
	if p := s.Process(); p != nil {
		if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			errs = append(errs, fmt.Errorf("kill process: %w", err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("cleanup errors: %v", errs)
	}
	return nil
}

// exitLinger is how long a session whose shell has exited is kept for a
// subscriber to read the end of its output.
const exitLinger = 3 * time.Minute

// monitorProcess sees the shell exit and lets its reader finish the output,
// which ends the session (finish). With no reader, it ends after exitLinger.
//
// The shell is not reaped before that: until then its exit code stays in the
// kernel, for the next daemon image if this one is replaced.
func (m *Manager) monitorProcess(session *Session) {
	p := session.Process()
	if p == nil {
		return
	}
	if hotswap.WaitExited(p.Pid) != nil {
		// Its exit cannot be seen without collecting it (Windows).
		session.exitCode, session.collected = session.reap(), true
	}
	session.mu.Lock()
	close(session.exited)
	if session.subscribed() {
		_ = session.dev.SetReadDeadline(time.Now()) // it goes on until the end (read)
	}
	session.mu.Unlock()
	session.dev.shellExited()

	linger := exitLinger
	if !stoppableReads {
		linger = exitDrain // its reader may wait for ever on a process left behind
	}
	for {
		select {
		case <-session.over:
			return
		case <-session.done: // closed: nobody reads the rest
		case <-time.After(linger):
			session.mu.Lock()
			reading := stoppableReads && session.subscribed()
			session.mu.Unlock()
			if reading {
				continue
			}
		}
		if m.finish(session) {
			return
		}
	}
}

// finish collects the shell's status and ends its session, and returns once
// that is done. It reports false when the next daemon image is to do it.
func (m *Manager) finish(session *Session) bool {
	if !session.hasExited() {
		// Closed, or its output cannot be read: the shell goes too.
		_ = session.Process().Kill()
		<-session.exited
	}
	session.mu.Lock()
	if session.frozen {
		session.mu.Unlock()
		return false
	}
	session.reaping = true
	session.mu.Unlock()
	session.finishOnce.Do(func() {
		if !session.collected {
			session.exitCode = session.reap()
		}
		m.mu.Lock()
		if m.sessions[session.ID] == session {
			delete(m.sessions, session.ID)
		}
		m.mu.Unlock()
		if err := m.cleanupSession(session); err != nil {
			logging.Warn("[Terminal] Cleanup errors", "sessionID", session.ID, "error", err)
		}
		close(session.over)
	})
	return true
}

// Resize resizes the terminal
func (m *Manager) Resize(sessionID string, cols, rows uint16) error {
	session, ok := m.GetSession(sessionID)
	if !ok {
		return notFound(sessionID)
	}

	if err := session.dev.Resize(int(cols), int(rows)); err != nil {
		return fmt.Errorf("failed to resize: %w", err)
	}
	return nil
}

var errInputStopped = errors.New("the daemon is stopping")

// StopInput ends every Write that waits for a program to read its terminal,
// and refuses further ones until Resume. The daemon's runtime could not stop
// otherwise: it writes on the goroutine that reads its gateway stream.
func (m *Manager) StopInput() {
	m.inputStopped.Store(true)
	for _, session := range m.ListSessions() {
		if session.dev != nil {
			_ = session.dev.SetWriteDeadline(time.Now())
		}
	}
}

// Resume takes input again.
func (m *Manager) Resume() { m.inputStopped.Store(false) }

// Write writes data to the PTY
func (m *Manager) Write(sessionID string, data []byte) error {
	session, ok := m.GetSession(sessionID)
	if !ok {
		return notFound(sessionID)
	}
	session.writeMu.Lock()
	defer session.writeMu.Unlock()
	_ = session.dev.SetWriteDeadline(time.Time{})
	if m.inputStopped.Load() { // after the line above, whose deadline StopInput's replaces
		return errInputStopped
	}
	if _, err := session.dev.Write(data); err != nil {
		return fmt.Errorf("failed to write to PTY: %w", err)
	}
	session.touch()
	return nil
}

// ListSessions returns all active sessions.
func (m *Manager) ListSessions() []*Session {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	return sessions
}

// Cleanup closes all sessions
func (m *Manager) Cleanup() {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sessions))
	for _, session := range m.sessions {
		sessions = append(sessions, session)
	}
	m.sessions = make(map[string]*Session)
	m.mu.Unlock()

	for _, session := range sessions {
		if err := m.cleanupSession(session); err != nil {
			logging.Warn("[Terminal] Cleanup error", "sessionID", session.ID[:8], "error", err)
		}
	}

	logging.Info("[Terminal] Cleaned up all sessions", "count", len(sessions))
}
