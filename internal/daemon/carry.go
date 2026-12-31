// Copyright (c) 2026 Reliant Labs
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// Carry is one tool call's part in a self-update. The daemon runtime makes one
// for each call that may cross (a shell command, a shell_wait) and puts it on
// the call's context; the next image makes one from the handoff and runs the
// same request again, and RunCommand takes the running command over instead of
// starting one.
//
// Its lock decides who answers the call: this image, once the call has settled
// (Settle), or the next one, once it is handed over (HandOff). Never both. A
// nil Carry is a call that does not cross.
type Carry struct {
	started time.Time
	resumed bool // by a previous image

	mu sync.Mutex
	// ctx is the call's (WithCarry). A call that is cancelled ends here.
	ctx context.Context
	// waiting: the call only observes, and starts over in the next image.
	waiting bool
	cmd     *foreground // the command, while it runs
	ending  bool        // it is over, and this image is about to answer
	settled bool
	handed  bool
	// resume is the command a previous image started for this call, until it
	// is taken over; lost says it could not be.
	resume *hotswap.Process
	lost   bool
}

// foreground is a running foreground command that can cross.
type foreground struct {
	ctx            context.Context // the caller's
	child          *hotswap.Child
	deadline       *ExecDeadline
	stdout, stderr *bytes.Buffer // read only once the child is frozen
	meta           carriedCommand
}

// carriedCommand is what the next image needs of a command besides its
// descriptors.
type carriedCommand struct {
	Start     time.Time `json:"start"`
	Heavy     bool      `json:"heavy,omitempty"`
	Cgroup    string    `json:"cgroup,omitempty"`
	Footprint []string  `json:"footprint,omitempty"`
	// PRReceipt is where it reports its pull requests (ghshim).
	PRReceipt string `json:"pr_receipt,omitempty"`
}

// The names of the descriptors holding the output read so far.
const (
	fileReadStdout = "read_stdout"
	fileReadStderr = "read_stderr"
)

// NewCarry is the part of a call that starts now.
func NewCarry() *Carry { return &Carry{started: ExecWallClock()} }

// ResumeCarry is the part of a call a previous image started and handed over.
// command is what it was running, nil for a call that only waits.
func ResumeCarry(started time.Time, command *hotswap.Process) *Carry {
	if command != nil {
		var meta carriedCommand
		if json.Unmarshal(command.Meta, &meta) == nil {
			proctree.ReserveCgroup(meta.Cgroup)
		}
	}
	return &Carry{started: started, resumed: true, resume: command, waiting: command == nil}
}

type carryKeyType struct{}

var carryKey carryKeyType

// WithCarry returns ctx, the call's context, carrying c.
func WithCarry(ctx context.Context, c *Carry) context.Context {
	if c == nil {
		return ctx
	}
	c.mu.Lock()
	c.ctx = ctx
	c.mu.Unlock()
	return context.WithValue(ctx, carryKey, c)
}

func carryFrom(ctx context.Context) *Carry {
	c, _ := ctx.Value(carryKey).(*Carry)
	return c
}

// CallStarted is when the call on ctx started, if a previous image started it;
// now otherwise.
func CallStarted(ctx context.Context, now time.Time) time.Time {
	if c := carryFrom(ctx); c != nil && c.resumed {
		return c.started
	}
	return now
}

// ResumesCommand reports whether the call on ctx has a command that already
// runs: it was checked and approved when it started, and is not checked again.
func ResumesCommand(ctx context.Context) bool {
	c := carryFrom(ctx)
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resume != nil
}

// MarkWaiting says that from here on the call on ctx only waits for something
// that itself survives a self-update, so the next image can run it again for
// the time it has left.
func MarkWaiting(ctx context.Context) {
	if c := carryFrom(ctx); c != nil {
		c.mu.Lock()
		c.waiting = true
		c.mu.Unlock()
	}
}

// Started is when the call started, in wall time: a monotonic reading does not
// cross an exec.
func (c *Carry) Started() time.Time { return c.started }

// CanCross reports whether the call could be handed over now.
func (c *Carry) CanCross() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.settled || c.handed || c.cancelled():
		return false
	case c.waiting || c.resume != nil:
		return true
	}
	// A command being stopped is stopped by the image that began to.
	return c.cmd != nil && c.cmd.deadline.Err() == nil && hotswap.CanHandOver(c.cmd.child.PID())
}

// Resuming reports whether the call has a command of a previous image that is
// not taken over yet.
func (c *Carry) Resuming() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resume != nil
}

// Ending reports whether this image is about to answer the call.
func (c *Carry) Ending() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.settled || c.ending || c.cancelled() || c.cmd != nil && c.cmd.deadline.Err() != nil
}

// cancelled reports whether somebody cancelled the call. Must hold c.mu.
func (c *Carry) cancelled() bool { return c.ctx != nil && c.ctx.Err() != nil }

// Settle ends the call in this image: true when its result is this image's to
// report, false when the call was handed over and what it returned means
// nothing.
func (c *Carry) Settle() bool {
	if c == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handed {
		return false
	}
	c.settled = true
	return true
}

// HandedOver reports whether the next image answers the call.
func (c *Carry) HandedOver() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.handed
}

// Close ends a command the call never took over, and reports whether the
// command a previous image left is lost: its outcome is unknown.
func (c *Carry) Close() (lost bool) {
	if c == nil {
		return false
	}
	if p := c.takeResume(); p != nil {
		hotswap.Abandon(*p)
		c.lose()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lost
}

func (c *Carry) lose() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lost = true
}

// takeOver has adopt take over the command a previous image left for the call.
// found is false when there is none. It holds the lock throughout: a handoff
// finds the command not taken over yet or running here. A call that was handed
// on before gets hotswap.ErrFrozen, and must not start its command again. When
// adopt fails, it has ended the command.
func (c *Carry) takeOver(adopt func(*hotswap.Process) (*foreground, error)) (found bool, err error) {
	if c == nil {
		return false, nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handed {
		return true, hotswap.ErrFrozen
	}
	p := c.resume
	if p == nil {
		return false, nil
	}
	c.resume = nil
	c.cmd, err = adopt(p)
	c.lost = err != nil
	return true, err
}

func (c *Carry) takeResume() *hotswap.Process {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.resume
	c.resume = nil
	return p
}

// Stashes is how many files HandOff would stash the call's output in now
// (hotswap.ReserveStashes): its cases are HandOff's.
func (c *Carry) Stashes() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.settled || c.handed || c.cancelled():
		return 0
	case c.resume != nil: // running here by the time of the handoff, perhaps
		return 2
	case c.waiting || c.cmd == nil:
		return 0
	}
	return 2 // stdout and stderr
}

// HandOff hands the call to the next image. ok is false when it cannot cross,
// or is just ending here: this image answers it. p is its command, frozen, for
// the caller to name; nil for a call that only waits.
func (c *Carry) HandOff() (p *hotswap.Process, ok bool) {
	if c == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.settled || c.handed || c.cancelled():
		return nil, false
	case c.resume != nil: // not taken over yet: passed on as it came
		p, c.resume, c.handed = c.resume, nil, true
		return p, true
	case c.waiting:
		c.handed = true
		return nil, true
	case c.cmd == nil:
		return nil, false
	}
	f := c.cmd
	// The timeout and the caller's cancel are the next image's from here. One
	// that came already is this image's to carry out, to its end.
	f.deadline.Release()
	<-f.deadline.watched
	if f.deadline.Err() == nil && f.ctx.Err() != nil {
		f.deadline.cancel(f.ctx.Err())
	}
	if f.deadline.Err() != nil {
		return nil, false
	}
	frozen, ok := f.child.Freeze()
	if !ok {
		c.ending = true
		return nil, false
	}
	c.handed = true
	frozen.Meta, _ = json.Marshal(f.meta) // strings and times: cannot fail
	// Where one cannot be stored, an update is not made and the command comes
	// back (hotswap.ErrNotHandedOver).
	frozen.Stash(fileReadStdout, f.stdout.Bytes())
	frozen.Stash(fileReadStderr, f.stderr.Bytes())
	return &frozen, true
}

// carriedRun is a foreground command run as a hotswap.Child.
type carriedRun struct {
	carry          *Carry
	child          *hotswap.Child
	cmd            *exec.Cmd
	tree           *proctree.Tree
	stdout, stderr *bytes.Buffer
	activity       *shell.OutputActivity
	meta           carriedCommand
	// cancelled is what stopping the command reported, for an adopted one;
	// os/exec keeps its own for a command this image started.
	cancelled func() error
}

func newCarriedRun(c *Carry) *carriedRun {
	return &carriedRun{carry: c, stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, activity: shell.NewOutputActivity(nil)}
}

// adopt takes over the command p a previous image was running. ctx stops it, as
// the context of a started command does.
func (r *carriedRun) adopt(ctx context.Context, p *hotswap.Process, owner proctree.Owner) (stopGrace func(), err error) {
	for name, buf := range map[string]*bytes.Buffer{fileReadStdout: r.stdout, fileReadStderr: r.stderr} {
		read, err := p.ReadStash(name)
		if err != nil {
			// Never a result with a gap in it: a workflow reads it as data.
			hotswap.Abandon(*p)
			return nil, fmt.Errorf("reading the command's output so far: %w", err)
		}
		buf.Write(read)
	}
	r.tree = proctree.Default().Reattach(p.PID, r.meta.Cgroup, owner)
	r.tree.Reaccount(r.meta.Footprint)
	r.child, err = hotswap.AdoptChild(*p, r.activity.Writer(r.stdout), r.activity.Writer(r.stderr), ExecWaitDelay)
	if err != nil {
		r.tree.Release()
		return nil, err
	}
	r.cmd = &exec.Cmd{Process: r.child.Process()}
	stopGrace = osutil.ApplyGracefulCancelIn(r.cmd, ExecGraceDelay, r.tree)
	stopped, over := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-ctx.Done():
			if r.cmd.Cancel() == nil {
				stopped <- context.Cause(ctx)
			}
		case <-over:
		}
	}()
	r.cancelled = func() error { close(over); return <-stopped }
	return stopGrace, nil
}

// foreground is the running command as HandOff needs it.
func (r *carriedRun) foreground(ctx context.Context, deadline *ExecDeadline) *foreground {
	return &foreground{ctx: ctx, child: r.child, deadline: deadline, stdout: r.stdout, stderr: r.stderr, meta: r.meta}
}

// wait waits for the command, or until the user asks for it to go on in the
// background: detached is then its result. hotswap.ErrFrozen means the next
// image waits for it.
func (r *carriedRun) wait(ctx context.Context, deadline *ExecDeadline, opts shell.AdoptChildOptions) (detached *CommandResult, err error) {
	r.carry.mu.Lock()
	if r.carry.cmd == nil { // set already for a command that was taken over
		r.carry.cmd = r.foreground(ctx, deadline)
	}
	r.carry.mu.Unlock()

	over := make(chan error, 1)
	go func() { over <- r.child.Wait() }()
	ticker := time.NewTicker(BackgroundPollInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-over:
			if errors.Is(err, hotswap.ErrFrozen) {
				return nil, err
			}
			r.carry.end()
			if r.cancelled != nil {
				if stopped := r.cancelled(); err == nil {
					err = stopped
				}
			}
			return nil, err
		case <-ticker.C:
			if ctx.Err() != nil || deadline.Err() != nil {
				continue // being stopped: no longer the user's to detach
			}
			toolCallID, asked := backgroundRequested(ctx)
			if !asked {
				continue
			}
			process, record, err := r.detach(opts)
			if err != nil {
				// Still this call's command: go on waiting for it.
				logging.WarnContext(ctx, "[exec] Failed to move the command to the background; continuing in foreground",
					"error", err, "toolCallID", toolCallID)
				continue
			}
			// Nothing here stops it any more, however long its journal takes.
			deadline.Release()
			if r.cancelled != nil {
				_ = r.cancelled()
			}
			record()
			return detachedResult(process.ID, opts.Command, r.meta.Start), nil
		}
	}
}

// end says the command is over and this image answers the call.
func (c *Carry) end() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cmd, c.ending = nil, true
}

// detach makes the command a background process, which crosses a self-update as
// any other does. record journals it (shell.BackgroundManager.AdoptChild), after
// the lock is released: the drain and HandOff need it, and a disk can hang.
func (r *carriedRun) detach(opts shell.AdoptChildOptions) (process *shell.BackgroundProcess, record func(), err error) {
	// Under the lock HandOff freezes the command with: one of the two has it.
	r.carry.mu.Lock()
	defer r.carry.mu.Unlock()
	if r.carry.handed {
		return nil, nil, hotswap.ErrFrozen
	}
	if r.carry.cancelled() { // since wait looked; Stashes counts on it staying here
		return nil, nil, r.carry.ctx.Err()
	}
	opts.Child, opts.Cmd, opts.Tree = r.child, r.cmd, r.tree
	opts.Stdout, opts.Stderr, opts.Activity, opts.StartTime = r.stdout, r.stderr, r.activity, r.meta.Start
	opts.PRReceipt = r.meta.PRReceipt
	process, record, err = shell.GetBackgroundManager().AdoptChild(opts)
	if err != nil {
		return nil, nil, err
	}
	r.carry.cmd, r.carry.ending = nil, true
	return process, record, nil
}

// resumeCommand is RunCommand for a command a previous image started: it goes
// on for the rest of its timeout. resumed is false when there is none.
func (c *LocalClient) resumeCommand(ctx context.Context, req *RunCommandRequest, carry *Carry, timeout time.Duration) (res *CommandResult, resumed bool, err error) {
	run := newCarriedRun(carry)
	var oomSnap cgroupmem.OOMSnapshot
	var deadline *ExecDeadline
	var stopGrace func()
	var running *openCommand
	defer func() { running.End() }()
	resumed, err = carry.takeOver(func(p *hotswap.Process) (*foreground, error) {
		if err := json.Unmarshal(p.Meta, &run.meta); err != nil {
			hotswap.Abandon(*p)
			return nil, fmt.Errorf("reading what the previous daemon left of the command: %w", err)
		}
		// Never zero, which is no timeout at all.
		left := max(run.meta.Start.Add(timeout).Sub(ExecWallClock()), time.Millisecond)
		deadline = StartExecDeadline(ctx, left)
		// One that a stop came before is taken over all the same: ctx is
		// cancelled then, which ends it.
		running, _ = openOn(ctx, deadline)
		oomSnap = localMemReader.SnapshotOOMKills()
		var err error
		if stopGrace, err = run.adopt(deadline.Context(), p, treeOwner(req)); err != nil {
			deadline.Release()
			return nil, fmt.Errorf("taking over the running command after the daemon updated itself: %w", err)
		}
		running.Started(run.child.Process())
		logging.InfoContext(ctx, "Took over a running command from the previous daemon image", "pid", p.PID, "time_left", left.Round(time.Second))
		return run.foreground(ctx, deadline), nil
	})
	if !resumed || err != nil {
		return nil, resumed, err
	}
	defer deadline.Release()
	detached, err := run.wait(ctx, deadline, detachOptions(req))
	if detached != nil || errors.Is(err, hotswap.ErrFrozen) {
		return detached, true, err
	}
	run.tree.Release()
	deadline.Release()
	stopGrace()
	return commandResult(commandEnd{
		err: err, deadline: deadline, stdout: run.stdout.String(), stderr: run.stderr.String(),
		oomSnap: oomSnap, heavy: run.meta.Heavy, tree: run.tree, state: run.child.State(), duration: ExecWallClock().Sub(run.meta.Start),
		prReceipt: run.meta.PRReceipt,
	}), true, nil
}

func treeOwner(req *RunCommandRequest) proctree.Owner {
	return proctree.Owner{ChatID: req.ChatID, Command: req.Command, CPUWeight: req.CPUWeight, CPUTier: req.CPUTier}
}

func detachOptions(req *RunCommandRequest) shell.AdoptChildOptions {
	// The command runs, so its mode was parsed before: this only spells it as
	// a process scope compares it.
	credentials, _ := daemonpolicy.ParseCredentials(req.Credentials)
	return shell.AdoptChildOptions{
		Command: req.Command, WorkingDir: req.WorkingDir,
		ChatID: req.ChatID, ThreadID: req.ThreadID, Credentials: credentials, KeepAlive: req.KeepAlive,
	}
}
