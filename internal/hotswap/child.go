// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/osutil"
)

// ErrFrozen is what Child.Wait returns when the command was frozen for a hot
// swap: it still runs, and the next owner of its handoff waits for it.
var ErrFrozen = errors.New("hotswap: the command was handed to the next daemon image")

// The names of a Child's descriptors in its handoff.
const (
	fileStdout = "stdout"
	fileStderr = "stderr"
)

// Child is a running command whose output and exit status can move to the
// next image. It replaces what os/exec does between Start and Wait, because
// neither half of that can be handed over: os/exec's copying goroutines keep
// what they have read and its Wait reaps.
//
// Its output comes through pipes this image reads (Attach), never files. A
// command that opens its own output by name (`echo x > /dev/stdout`, `tee
// /dev/stderr`) truncates a file and loses what it wrote before; on a pipe
// that open is a plain second writer.
//
// Its exit is seen without reaping it, and it is reaped last, once its output
// has drained. Until then everything the next image needs is still in the
// kernel (the unread pipe, the zombie's exit status), so a freeze can come at
// any moment before the reap and loses nothing.
type Child struct {
	proc  *os.Process
	pid   int
	start uint64 // its start time, which a reused pid cannot have
	reap  func() (*os.ProcessState, error)
	drain time.Duration

	streams [2]*stream

	mu      sync.Mutex
	frozen  bool
	reaping bool
	err     error
	state   *os.ProcessState // how it exited, final with err
	done    chan struct{}    // closed when err is final, or on a freeze
}

// Pipes are a command's output pipes, between Attach and Watch.
type Pipes struct {
	r, w [2]*os.File
}

// Attach gives cmd, not yet started, output pipes of this image's own.
func Attach(cmd *exec.Cmd) (*Pipes, error) {
	p := &Pipes{}
	for i := range p.r {
		r, w, err := os.Pipe()
		if err != nil {
			p.Close()
			return nil, err
		}
		p.r[i], p.w[i] = r, w
	}
	// *os.File: os/exec hands them over as they are and copies nothing.
	cmd.Stdout, cmd.Stderr = p.w[0], p.w[1]
	return p, nil
}

// Close closes both ends: the command never started.
func (p *Pipes) Close() {
	for _, f := range append(p.r[:], p.w[:]...) {
		if f != nil {
			_ = f.Close()
		}
	}
}

// Watch reads the started cmd's output into stdout and stderr and waits for
// it. drain bounds how long its output may stay open after it exited, held by
// a process it left running (exec.Cmd.WaitDelay's meaning). Call it once,
// right after cmd.Start.
func (p *Pipes) Watch(cmd *exec.Cmd, stdout, stderr io.Writer, drain time.Duration) *Child {
	for _, w := range p.w {
		_ = w.Close() // the command holds its own copies
	}
	c := &Child{proc: cmd.Process, pid: cmd.Process.Pid, drain: drain, done: make(chan struct{})}
	c.reap = func() (*os.ProcessState, error) {
		err := cmd.Wait()
		return cmd.ProcessState, err
	}
	if id, ok := osutil.IdentifyProcess(c.pid); ok {
		c.start = id.Start
	}
	c.streams = [2]*stream{{r: p.r[0], sink: stdout}, {r: p.r[1], sink: stderr}}
	c.run()
	return c
}

// AdoptChild takes over a child the previous owner froze: this process's
// child still (the exec kept the pid), and the one handed over, not a later
// holder of its pid. Output goes on where the previous owner stopped reading.
// On an error the process is abandoned (Abandon).
func AdoptChild(p Process, stdout, stderr io.Writer, drain time.Duration) (*Child, error) {
	fail := func(err error) (*Child, error) {
		Abandon(p)
		return nil, err
	}
	id, ok := osutil.IdentifyProcess(p.PID)
	switch {
	case !ok:
		return fail(fmt.Errorf("hotswap: pid %d is gone", p.PID))
	case !id.Same(p.Start):
		return fail(fmt.Errorf("hotswap: pid %d is another process now (start %d, handed over %d)", p.PID, id.Start, p.Start))
	case id.PPID != os.Getpid():
		return fail(fmt.Errorf("hotswap: pid %d is not this process's child (parent %d)", p.PID, id.PPID))
	case p.Files[fileStdout] == nil || p.Files[fileStderr] == nil:
		return fail(fmt.Errorf("hotswap: pid %d was handed over without its output", p.PID))
	}
	proc, err := os.FindProcess(p.PID)
	if err != nil {
		return fail(err)
	}
	c := &Child{proc: proc, pid: p.PID, start: p.Start, drain: drain, done: make(chan struct{})}
	c.reap = func() (*os.ProcessState, error) {
		state, err := proc.Wait()
		if err == nil && !state.Success() {
			return state, &exec.ExitError{ProcessState: state}
		}
		return state, err
	}
	c.streams = [2]*stream{{r: p.Files[fileStdout], sink: stdout}, {r: p.Files[fileStderr], sink: stderr}}
	c.run()
	return c, nil
}

// Abandon ends a process nobody can take over: its descriptors are closed, and
// if it is provably still the one handed over it is killed, with its group,
// and reaped.
func Abandon(p Process) {
	closeAll(p.Files)
	if p.PID <= 0 {
		return // a handoff of something with no process
	}
	id, ok := osutil.IdentifyProcess(p.PID)
	if !ok || !id.Same(p.Start) || id.PPID != os.Getpid() {
		return
	}
	killGroup(p.PID, id.PGID)
	if proc, err := os.FindProcess(p.PID); err == nil {
		go func() { _, _ = proc.Wait() }()
	}
}

// PID is the command's process.
func (c *Child) PID() int { return c.pid }

// Process is the command's process, to signal. Never Wait on it: the child
// reaps itself.
func (c *Child) Process() *os.Process { return c.proc }

// Wait waits for the command and returns what exec.Cmd.Wait would, once every
// byte it wrote is in the sinks: nil, an *exec.ExitError, exec.ErrWaitDelay
// when it succeeded but its output was cut off after drain, or the error of
// the context it was started with. ErrFrozen when it was handed over instead.
// Any number of callers may wait.
func (c *Child) Wait() error {
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	<-done
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen {
		return ErrFrozen
	}
	return c.err
}

// State is how the command exited, with what it used, once Wait returned; nil
// when it was handed over instead.
func (c *Child) State() *os.ProcessState {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen {
		return nil
	}
	return c.state
}

func (c *Child) run() {
	for _, s := range c.streams {
		s.start()
	}
	go c.wait()
}

// wait is the child's one waiter.
func (c *Child) wait() {
	var reaped bool
	var state *os.ProcessState
	var err error
	if WaitExited(c.pid) != nil {
		// Its exit cannot be seen without reaping it, so it is reaped first,
		// and a freeze that comes meanwhile is refused.
		if !c.beginReap() {
			return
		}
		reaped = true
		state, err = c.reap()
	}
	// Its output, until every writer is gone or drain has passed.
	timeout := time.NewTimer(c.drain)
	defer timeout.Stop()
	cut := false
	for _, s := range c.streams {
		select {
		case <-s.stopped():
		case <-timeout.C:
			cut = true
		}
		if cut {
			break
		}
	}
	if !reaped {
		if !c.beginReap() {
			return // frozen: its next owner reaps it
		}
		state, err = c.reap()
	}
	for _, s := range c.streams {
		s.pause()
		_ = s.r.Close()
	}
	if cut && err == nil {
		err = exec.ErrWaitDelay
	}
	c.mu.Lock()
	c.err, c.state = err, state
	close(c.done)
	c.mu.Unlock()
}

// beginReap makes this image the one that collects the exit status, unless
// the child was frozen.
func (c *Child) beginReap() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen {
		return false
	}
	c.reaping = true
	return true
}

// Freeze stops this image reading and waiting for the command and returns its
// handoff. ok is false when the command is over, or about to be: this image
// has begun to collect its exit status, and Wait returns it. After a true, the
// sinks hold exactly what was read, every byte after that is in the pipes, and
// the handoff is the command's only owner: AdoptChild takes it in the next
// image, and Thaw takes it back in this one.
func (c *Child) Freeze() (p Process, ok bool) {
	c.mu.Lock()
	if c.reaping || c.frozen {
		c.mu.Unlock()
		return Process{}, false
	}
	c.frozen = true
	c.mu.Unlock()
	for _, s := range c.streams {
		s.pause()
	}
	close(c.done)
	return Process{PID: c.pid, Start: c.start, Files: map[string]*os.File{
		fileStdout: c.streams[0].r,
		fileStderr: c.streams[1].r,
	}}, true
}

// Thaw takes a frozen command back, because the exec failed or because it
// moves to another owner in this image: its output goes on into stdout and
// stderr, and the returned child waits for it.
func (c *Child) Thaw(stdout, stderr io.Writer) *Child {
	t := &Child{proc: c.proc, pid: c.pid, start: c.start, reap: c.reap, drain: c.drain, done: make(chan struct{})}
	t.streams = [2]*stream{{r: c.streams[0].r, sink: stdout}, {r: c.streams[1].r, sink: stderr}}
	t.run()
	return t
}

// stream copies one output pipe into its sink until the pipe's last writer is
// gone or it is paused.
type stream struct {
	r    *os.File
	sink io.Writer

	mu   sync.Mutex
	over chan struct{}
}

func (s *stream) start() {
	over := make(chan struct{})
	s.mu.Lock()
	s.over = over
	s.mu.Unlock()
	go func() {
		defer close(over)
		buf := make([]byte, 32<<10)
		for {
			// What Read returns is written before the next Read can see the
			// deadline a pause sets, so a pause loses nothing.
			n, err := s.r.Read(buf)
			if n > 0 {
				_, _ = s.sink.Write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
}

func (s *stream) stopped() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.over
}

// pause stops the copy and waits for it: a read deadline ends a blocked Read
// (the pipe is non-blocking, see adopt), and the rest stays in the pipe.
func (s *stream) pause() {
	_ = s.r.SetReadDeadline(time.Now())
	<-s.stopped()
	_ = s.r.SetReadDeadline(time.Time{})
}
