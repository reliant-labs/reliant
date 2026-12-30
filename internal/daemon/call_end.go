// Copyright (c) 2026 Reliant Labs
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"syscall"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// ErrStopping is a command that was not started, because the daemon was told to
// stop.
var ErrStopping = errors.New("the machine's daemon is stopping, so this command was not started")

// CallEnd decides who ends the command of one call when the daemon is told to
// stop: the command itself, whose result then stands, or the stop, and then the
// call has no result. Its lock makes that one of the two. The daemon runtime
// makes one for each tool call and exec.run and puts it on the call's context;
// both paths that run a command report to it. A nil CallEnd is a call that no
// stop ends.
type CallEnd struct {
	ctx    context.Context // the call's
	cancel context.CancelFunc

	mu       sync.Mutex
	stopping bool // no command starts any more
	stopped  bool // the stop ends the call
	settled  bool // the call has its own result
	ran      bool // it ran a command, or runs one
	open     map[*openCommand]struct{}
}

// openCommand is a command from before its start until its result is read.
type openCommand struct {
	end      *CallEnd
	deadline *ExecDeadline
	process  *os.Process // nil until it has started
}

// NewCallEnd is the CallEnd of the call that runs under ctx, which cancel ends.
func NewCallEnd(ctx context.Context, cancel context.CancelFunc) *CallEnd {
	return &CallEnd{ctx: ctx, cancel: cancel, open: map[*openCommand]struct{}{}}
}

type callEndKeyType struct{}

var callEndKey callEndKeyType

// WithCallEnd returns ctx, the call's context, carrying e.
func WithCallEnd(ctx context.Context, e *CallEnd) context.Context {
	return context.WithValue(ctx, callEndKey, e)
}

// BeginCommand registers a command that is about to start under deadline with
// the call on ctx, and refuses it with ErrStopping once the daemon is stopping.
// The caller reports Started, and End when it has the result.
func BeginCommand(ctx context.Context, deadline *ExecDeadline) (*openCommand, error) {
	c, stopping := openOn(ctx, deadline)
	if stopping {
		c.End()
		return nil, ErrStopping
	}
	return c, nil
}

// openOn registers a command with the call on ctx. A stop that came before it
// ends the call here: it found no command to end.
func openOn(ctx context.Context, deadline *ExecDeadline) (c *openCommand, stopping bool) {
	e, _ := ctx.Value(callEndKey).(*CallEnd)
	if e == nil {
		return nil, false
	}
	c = &openCommand{end: e, deadline: deadline}
	e.mu.Lock()
	e.ran = true
	e.open[c] = struct{}{}
	if stopping = e.stopping; stopping {
		e.stopped = true
	}
	e.mu.Unlock()
	if stopping {
		e.cancel()
	}
	return c, stopping
}

// Started says which process the command is.
func (c *openCommand) Started(p *os.Process) {
	if c == nil {
		return
	}
	c.end.mu.Lock()
	defer c.end.mu.Unlock()
	c.process = p
}

// End says the command is over, or no longer the call's.
func (c *openCommand) End() {
	if c == nil {
		return
	}
	c.end.mu.Lock()
	defer c.end.mu.Unlock()
	delete(c.end.open, c)
}

// runs reports whether nothing has ended the command yet: not itself, not its
// timeout. Must hold the CallEnd's lock.
func (c *openCommand) runs() bool {
	return c.deadline.Err() == nil && !exited(c.process)
}

// exited reports whether p, a child of this process, is over, even while its
// output is still being read.
func exited(p *os.Process) bool {
	if p == nil {
		return false
	}
	if errors.Is(p.Signal(syscall.Signal(0)), os.ErrProcessDone) {
		return true
	}
	if id, ok := osutil.IdentifyProcess(p.Pid); ok {
		return id.Exited
	}
	// A child can be looked up until it is reaped, so this one is gone, even if
	// it still took the signal on its way out. Unless nothing can be looked up
	// here: then it counts as running.
	_, able := osutil.IdentifyProcess(os.Getpid())
	return able
}

// Stop ends the call's command, unless it has ended by itself or somebody else
// is ending it: then the call keeps its result. From here on it starts none.
// pending says that a command of a previous image, which this one has not taken
// over yet, belongs to the call. wait reports whether the call ran a command, so
// that its end is worth waiting for.
func (e *CallEnd) Stop(pending bool) (ended, wait bool) {
	if e == nil {
		return false, false
	}
	e.mu.Lock()
	e.stopping = true
	if !e.settled && !e.stopped && e.ctx.Err() == nil {
		e.stopped = pending || e.runsLocked()
	}
	ended, wait = e.stopped, e.stopped || e.ran
	e.mu.Unlock()
	if ended {
		e.cancel()
	}
	return ended, wait
}

// Settle gives the call its own result: false when a stop ended it, and what it
// returned means nothing.
func (e *CallEnd) Settle() bool {
	if e == nil {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return false
	}
	e.settled = true
	return true
}

// Running reports whether a command of the call runs now.
func (e *CallEnd) Running() bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for c := range e.open {
		if !exited(c.process) {
			return true
		}
	}
	return false
}

func (e *CallEnd) runsLocked() bool {
	for c := range e.open {
		if c.runs() {
			return true
		}
	}
	return false
}

// EndCommand ends a call's command that an update handed over and nobody took
// over, as a cancel would, and returns once it is gone. p.Meta is Carry's note.
func EndCommand(p hotswap.Process) {
	run := newCarriedRun(nil)
	_ = json.Unmarshal(p.Meta, &run.meta) // without it the command has no cgroup to be ended through
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stopGrace, err := run.adopt(ctx, &p, proctree.Owner{})
	if err != nil {
		return // adopt ended it
	}
	_ = run.child.Wait()
	_ = run.cancelled()
	run.tree.Release()
	stopGrace()
}
