// Copyright (c) 2026 Reliant Labs

package terminal

import (
	"errors"
	"io"
	"os"
	"time"
)

// A session's output has one reader at a time (Manager.Subscribe). Nothing
// reads the terminal between subscribers: what a program prints then waits in
// the kernel, and one that fills it blocks, as behind any slow reader. A chunk
// that was read and could not be delivered is kept and comes first for the
// next subscriber.

// readBufSize is the most one read takes, so the most a session keeps back.
const readBufSize = 4096

const (
	// exitDrain and exitDrainBytes bound what is still read once the shell
	// has exited: normally everything, up to the end of the output, but a
	// process it left behind can hold the terminal open, silent or printing,
	// for as long as it runs. The time counts only waiting for output.
	exitDrain      = time.Second
	exitDrainBytes = 256 << 10
	// reopenPoll is how often a terminal nobody has open is looked at again
	// while its shell lives: the shell can open /dev/tty.
	reopenPoll = 100 * time.Millisecond
)

// ErrSubscribed is Subscribe's answer for a session that has a reader.
var ErrSubscribed = errors.New("terminal: the session's output has a subscriber")

// device is a session's terminal as the daemon holds it.
type device interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
	// shellExited lets reads reach the end of the output.
	shellExited()
	// file is the master, for a handoff; nil where there is none.
	file() *os.File
}

// reader is one subscriber's goroutine.
type reader struct {
	stopped chan struct{} // closed by stop; guarded by Session.mu
	done    chan struct{} // closed when the goroutine has ended
}

func (r *reader) isStopped() bool {
	select {
	case <-r.stopped:
		return true
	default:
		return false
	}
}

func (r *reader) isDone() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Subscribe reads the session's output into send until the output ends, send
// fails or stop is called. send must not keep the slice, and returns nil only
// for a chunk that was delivered: any other is sent again to the next
// subscriber. ended is called once when the output ended: with nil when the
// shell exited (ExitCode) or the session was closed, else with why it cannot
// be read. After stop, which waits for nothing, neither is started again.
func (m *Manager) Subscribe(sessionID string, send func([]byte) error, ended func(*Session, error)) (stop func(), err error) {
	s, ok := m.GetSession(sessionID)
	if !ok {
		return nil, notFound(sessionID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.frozen || s.closed() {
		return nil, notFound(sessionID)
	}
	previous := s.reader
	if previous != nil && !previous.isStopped() && !previous.isDone() {
		return nil, ErrSubscribed
	}
	r := &reader{stopped: make(chan struct{}), done: make(chan struct{})}
	s.reader, s.unclaimed = r, false
	go func() {
		defer close(r.done)
		if previous != nil {
			<-previous.done // it may still be handing its chunk back
		}
		over, err := s.read(r, send)
		if over && m.finish(s) {
			ended(s, err)
		}
	}()
	return func() { s.stopReader(r) }, nil
}

// stopReader ends r, at once where a read can be stopped.
func (s *Session) stopReader(r *reader) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.isStopped() {
		return
	}
	close(r.stopped)
	if s.reader == r {
		_ = s.dev.SetReadDeadline(time.Now())
	}
}

// arm sets how long r's next read may wait: no limit, or budget once the shell
// has exited. False when r was stopped, whose deadline must stand.
func (s *Session) arm(r *reader, budget time.Duration) (exited, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.isStopped() {
		return false, false
	}
	exited = s.hasExited()
	var deadline time.Time
	if exited {
		deadline = time.Now().Add(budget)
	}
	_ = s.dev.SetReadDeadline(deadline)
	return exited, true
}

// read is r's loop. over is true when the output has ended.
func (s *Session) read(r *reader, send func([]byte) error) (over bool, err error) {
	if len(s.unsent) > 0 {
		if r.isStopped() || send(s.unsent) != nil {
			return false, nil
		}
		s.unsent = nil
	}
	buf := make([]byte, readBufSize)
	wait, left := exitDrain, exitDrainBytes
	for {
		exited, ok := s.arm(r, wait)
		if !ok {
			return false, nil
		}
		began := time.Now()
		n, err := s.dev.Read(buf)
		waited := time.Since(began) // not what send takes below: a slow subscriber gets everything too
		if n > 0 {
			s.touch()
			if r.isStopped() || send(buf[:n]) != nil {
				s.unsent = append([]byte(nil), buf[:n]...)
				return false, nil
			}
		}
		if exited {
			wait, left = wait-waited, left-n
			if err == nil && (wait <= 0 || left <= 0) {
				return true, nil
			}
		}
		switch {
		case err == nil:
		case r.isStopped():
			return false, nil
		case errors.Is(err, os.ErrDeadlineExceeded):
			// The shell exited while this read waited, or its leftovers
			// have said nothing for exitDrain.
			if exited {
				return true, nil
			}
		case errors.Is(err, io.EOF), errors.Is(err, os.ErrClosed):
			return true, nil
		case endOfOutput(err):
			// Nobody has the terminal open. That is the end only if the
			// shell is gone.
			if exited {
				return true, nil
			}
			select {
			case <-s.exited:
			case <-s.done:
				return true, nil
			case <-r.stopped:
				return false, nil
			case <-time.After(reopenPoll):
			}
		default:
			return true, err
		}
	}
}

// touch records output.
func (s *Session) touch() {
	s.mu.Lock()
	s.LastActive = time.Now()
	s.mu.Unlock()
}

// hasExited reports whether the shell has exited.
func (s *Session) hasExited() bool {
	select {
	case <-s.exited:
		return true
	default:
		return false
	}
}

// subscribed reports whether somebody reads the output. s.mu is held.
func (s *Session) subscribed() bool {
	return s.reader != nil && !s.reader.isStopped() && !s.reader.isDone()
}
