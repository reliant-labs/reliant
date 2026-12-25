// Copyright (c) 2026 Reliant Labs

package terminal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
)

// Sessions across a self-update. The daemon execs the new binary in its own
// process, so a shell stays its child, and the PTY's master goes with it
// (internal/hotswap). A session keeps its id. Its reader is stopped first:
// what it had read and not delivered travels in the handoff, and what it had
// not read stays in the PTY. The next image collects the shell's exit code,
// also when the shell exited during the exec.

// ErrRestartingForUpdate refuses a session while the daemon hands its sessions
// to the next image of itself.
var ErrRestartingForUpdate = errors.New("the daemon is restarting for an update; open the terminal again once it is back")

// fileMaster names the PTY's master in a handoff.
const fileMaster = "master"

// handoffMeta is what a session carries besides its shell and its master.
type handoffMeta struct {
	UserID     string    `json:"user_id,omitempty"`
	WorkingDir string    `json:"working_dir"`
	CreatedAt  time.Time `json:"created_at"`
	LastActive time.Time `json:"last_active"`
	Unsent     []byte    `json:"unsent,omitempty"`
}

// SurvivesSelfUpdate reports whether the session goes on across this daemon
// replacing itself in place.
func (s *Session) SurvivesSelfUpdate() bool {
	// CREDENTIALS-NONE TERMINALS END HERE. The shell runs under credsandbox's
	// init, which dies at the exec (it watches a pipe the exec closes). Once
	// an init can be handed over, hand it over with the session (HandOff,
	// adopt) and drop this condition.
	return stoppableReads && !credsandbox.IsInit(s.sandboxed)
}

// How long a handoff waits for a session that is just starting, whose shell may
// be stuck in the kernel, and for the readers it stops: one may be sending on a
// stream that died, which takes 90 seconds to notice. Variables for the tests.
var (
	startingWait = 10 * time.Second
	readersWait  = 2 * time.Minute
)

// refuseSessions lets no further session start, once the one that is starting
// is among the sessions or startingWait has passed.
func (m *Manager) refuseSessions() {
	for deadline := time.Now().Add(startingWait); !m.createMu.TryLock(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			logging.Warn("[Terminal] A session is still starting; the update does not wait for it")
			m.handingOff.Store(true)
			return
		}
	}
	defer m.createMu.Unlock()
	m.handingOff.Store(true)
}

// HandOff is hotswap.Owner: it hands every session that can cross to the next
// image and closes the others. New sessions are refused from here on
// (ErrRestartingForUpdate).
func (m *Manager) HandOff(canTake bool) (procs []hotswap.Process, takeBack func()) {
	m.adoptMu.Lock()
	m.refuseSessions()

	end := func(s *Session) {
		if err := m.CloseSession(s.ID); err != nil {
			logging.Debug("[Terminal] Session not closed before a self-update", "sessionID", s.ID, "error", err)
		}
	}
	var cross []*Session
	for _, s := range m.ListSessions() {
		if canTake && s.SurvivesSelfUpdate() {
			cross = append(cross, s)
		} else {
			end(s)
		}
	}
	stopping, stopWaiting := context.WithTimeout(context.Background(), readersWait)
	defer stopWaiting()
	procs, frozen, failed := freezeAll(stopping, cross)
	for _, s := range failed {
		end(s)
	}
	return procs, func() {
		for _, s := range frozen {
			s.thaw()
		}
		m.handingOff.Store(false)
		m.adoptMu.Unlock()
	}
}

// freezeAll freezes sessions and describes them for the next image. Every reader
// is stopped before any is waited for: one that is stuck takes no time from the
// others. failed are those that cannot be handed over. A session that is ending
// is in neither list: this image has its exit.
func freezeAll(ctx context.Context, sessions []*Session) (procs []hotswap.Process, frozen, failed []*Session) {
	var stopped []*Session
	for _, s := range sessions {
		if s.freeze() {
			stopped = append(stopped, s)
		}
	}
	for _, s := range stopped {
		p, err := s.describe(ctx)
		if err != nil {
			logging.WarnContext(ctx, "[Terminal] Session could not be handed over; closing it", "sessionID", s.ID, "error", err)
			s.thaw()
			failed = append(failed, s)
			continue
		}
		procs, frozen = append(procs, p), append(frozen, s)
	}
	return procs, frozen, failed
}

// freeze stops this image reading the session and collecting its shell, without
// waiting for its reader. False when the session is ending.
func (s *Session) freeze() bool {
	s.mu.Lock()
	if s.reaping || s.closed() {
		s.mu.Unlock()
		return false
	}
	s.frozen = true
	r := s.reader
	s.mu.Unlock()
	if r != nil {
		s.stopReader(r)
	}
	return true
}

// describe is a frozen session as the next image gets it. It fails when the
// session's reader has not stopped by the time ctx ends.
func (s *Session) describe(ctx context.Context) (p hotswap.Process, err error) {
	s.mu.Lock()
	r := s.reader // no other follows: a frozen session takes no subscriber
	s.mu.Unlock()
	if r != nil {
		select {
		case <-r.done:
		case <-ctx.Done():
		}
		if !r.isDone() {
			return p, errors.New("its reader did not stop")
		}
		// s.unsent is its last word.
	}
	master := s.dev.file()
	id, known := osutil.IdentifyProcess(s.Process().Pid)
	if master == nil || !known {
		return p, errors.New("its shell or its terminal cannot be identified")
	}
	p = hotswap.Process{Kind: hotswap.KindTerminal, ID: s.ID, PID: s.Process().Pid, Start: id.Start,
		Files: map[string]*os.File{fileMaster: master}}
	p.Meta, err = json.Marshal(handoffMeta{UserID: s.UserID, WorkingDir: s.WorkingDir, CreatedAt: s.CreatedAt,
		LastActive: s.lastActive(), Unsent: s.unsent})
	return p, err
}

// thaw takes a frozen session back: the exec failed.
func (s *Session) thaw() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frozen, s.unclaimed = false, true
}

// AdoptInherited takes over the sessions the previous image handed over. One
// that cannot be taken over is ended, and a subscribe finds no such session.
// Make m the owner first (hotswap.SetOwner): a revert that comes meanwhile
// finds every session, here or not yet taken.
func (m *Manager) AdoptInherited() {
	m.adoptMu.Lock()
	defer m.adoptMu.Unlock()
	for _, p := range hotswap.Take(hotswap.KindTerminal) {
		s, err := adopt(p)
		if err != nil {
			logging.Warn("[Terminal] Session of the previous daemon image not taken over; its shell is ended", "sessionID", p.ID, "pid", p.PID, "error", err)
			hotswap.Abandon(p)
			continue
		}
		m.mu.Lock()
		m.sessions[s.ID] = s
		m.mu.Unlock()
		go m.monitorProcess(s)
		logging.Info("[Terminal] Took over a session from the previous daemon image", "sessionID", s.ID, "pid", p.PID)
	}
}

func adopt(p hotswap.Process) (*Session, error) {
	var meta handoffMeta
	if err := json.Unmarshal(p.Meta, &meta); err != nil {
		return nil, fmt.Errorf("read its description: %w", err)
	}
	id, ok := osutil.IdentifyProcess(p.PID)
	switch {
	case p.ID == "":
		return nil, errors.New("it has no id")
	case !ok:
		return nil, errors.New("its shell is gone")
	case !id.Same(p.Start):
		return nil, errors.New("its pid is another process now")
	case id.PPID != os.Getpid():
		return nil, fmt.Errorf("its shell is not this process's child (parent %d)", id.PPID)
	}
	dev, err := inheritedDevice(p.Files[fileMaster])
	if err != nil {
		return nil, err
	}
	shell, err := os.FindProcess(p.PID)
	if err != nil {
		return nil, err
	}
	return &Session{
		ID: p.ID, UserID: meta.UserID, WorkingDir: meta.WorkingDir, CreatedAt: meta.CreatedAt, LastActive: meta.LastActive,
		adopted: shell, dev: dev, unsent: meta.Unsent, unclaimed: true,
		done: make(chan struct{}), exited: make(chan struct{}), over: make(chan struct{}),
	}, nil
}

// Suspend stops every reader and waits for each session's next subscriber:
// the daemon's runtime stopped, and its sessions outlive it.
func (m *Manager) Suspend() {
	for _, s := range m.ListSessions() {
		s.mu.Lock()
		r := s.reader
		s.unclaimed = true
		s.mu.Unlock()
		if r != nil {
			s.stopReader(r)
		}
	}
}

// HasUnclaimed reports whether a session that crossed a swap still waits for
// its first subscriber.
func (m *Manager) HasUnclaimed() bool {
	for _, s := range m.ListSessions() {
		s.mu.Lock()
		unclaimed := s.unclaimed
		s.mu.Unlock()
		if unclaimed {
			return true
		}
	}
	return false
}

// CloseUnclaimed closes the sessions that crossed a swap and nobody has
// subscribed to since: their browsers are gone, and the terminal.close that
// says so was lost while the daemon was away. It touches no other session.
func (m *Manager) CloseUnclaimed() {
	for _, s := range m.ListSessions() {
		// One step with the check, so a subscribe comes before it, or finds
		// the session gone.
		s.mu.Lock()
		var err error
		unclaimed := s.unclaimed && !s.frozen
		if unclaimed {
			err = s.cleanup()
		}
		s.mu.Unlock()
		if !unclaimed {
			continue
		}
		m.mu.Lock()
		if m.sessions[s.ID] == s {
			delete(m.sessions, s.ID)
		}
		m.mu.Unlock()
		logging.Info("[Terminal] Closed a session nobody came back to after a self-update", "sessionID", s.ID, "error", err)
	}
}
