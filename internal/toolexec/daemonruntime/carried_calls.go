// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// Tool calls in flight across a self-update.
//
// A tool call is a goroutine of this image, and no goroutine survives the
// exec. What does is the command it runs (hotswap.Child) and the server's
// patience: a worker whose daemon drops its stream waits for it to come back,
// asks what became of each request (tool.status), and goes on waiting while
// the answer is "running". So the next image runs the same request again,
// under the same request id, and where the first run started the command, it
// takes over the running one (daemon.Carry).
//
// Two kinds of call cross: a foreground shell command and a shell_wait. The
// drain waits for every other (blockingWork), and for a credentials-none
// command whose sandbox cannot cross (hotswap.CanHandOver).

// toolCall is one tool request being executed.
type toolCall struct {
	session *gatewaySession // the stream it came in on; nil for a resumed one
	req     *reliantv1.ToolRequest
	ctx     context.Context
	cancel  context.CancelFunc
	carry   *daemon.Carry   // nil: it does not cross a self-update
	end     *daemon.CallEnd // who ends its command when the daemon is told to stop
	done    chan struct{}   // closed when its result is held, or it was handed over
	closing sync.Once       // closeCall
}

// openCalls are the tool calls being executed. The zero value is ready.
type openCalls struct {
	mu    sync.Mutex
	calls map[*toolCall]struct{}
}

func (o *openCalls) add(c *toolCall) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.calls == nil {
		o.calls = make(map[*toolCall]struct{})
	}
	o.calls[c] = struct{}{}
}

func (o *openCalls) remove(c *toolCall) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.calls, c)
}

func (o *openCalls) all() []*toolCall {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]*toolCall, 0, len(o.calls))
	for c := range o.calls {
		out = append(out, c)
	}
	return out
}

// openCall registers req as executing, so that a cancel reaches it from here
// on, before its goroutine has run.
func (d *daemonClient) openCall(s *gatewaySession, req *reliantv1.ToolRequest) *toolCall {
	var carry *daemon.Carry
	if req.GetRequestId() != "" && hotswap.Supported && d.autoUpdating() &&
		(req.GetToolName() == tools.ShellToolName || req.GetToolName() == tools.ShellWaitToolName) {
		carry = daemon.NewCarry()
	}
	return d.registerCall(s, req, carry)
}

func (d *daemonClient) registerCall(s *gatewaySession, req *reliantv1.ToolRequest, carry *daemon.Carry) *toolCall {
	ctx, cancel := context.WithCancel(dispatchContext(req))
	end := daemon.NewCallEnd(ctx, cancel)
	c := &toolCall{session: s, req: req, ctx: daemon.WithCallEnd(ctx, end), cancel: cancel, carry: carry, end: end, done: make(chan struct{})}
	// Registered under both ids. request_id is the transport's correlation key
	// (a fresh timestamp per dispatch, known only to the server that sent it);
	// tool_call_id is the LLM's identifier, and the only one a user cancelling
	// a specific tool from the UI can name. Cancelling one tool must reach
	// exactly that execution -- the alternative was cancelling the whole chat
	// workflow, which took every sibling tool down with it.
	d.registerCancel(req.RequestId, cancel)
	if req.ToolCallId != req.RequestId {
		d.registerCancel(req.ToolCallId, cancel)
	}
	d.calls.add(c)
	return c
}

// closeCall ends c's registration, once: a call given up on (HandOff) may have
// a successor under its ids by the time its goroutine ends.
func (d *daemonClient) closeCall(c *toolCall) {
	c.closing.Do(func() {
		c.cancel()
		d.unregisterCancel(c.req.RequestId)
		if c.req.ToolCallId != c.req.RequestId {
			d.unregisterCancel(c.req.ToolCallId)
		}
		d.calls.remove(c)
		close(c.done)
	})
}

// blockingWork is the work a self-update has to wait for: daemon commands, and
// the tool calls that cannot cross it.
func (d *daemonClient) blockingWork() int {
	n := d.runningWork()
	for _, c := range d.calls.all() {
		if c.carry.CanCross() {
			n--
		}
	}
	return max(n, 0)
}

// reserveStashes makes the files the handoff will keep output in, while the
// update can still be declined. The number is what each owner's HandOff would
// stash, counted beside it (daemon.Carry.Stashes,
// shell.BackgroundManager.HandOffStashes), not what the drain lets cross: a
// change to blockingWork or backgroundRunning needs none here. Call it while
// the daemon drains, which refuses every call and command that could add to
// the count (drain_commands.go).
func (d *daemonClient) reserveStashes() error {
	// The calls first: a command only ever moves from a call to the background,
	// so one that moves between the two counts is in both, never in neither.
	n := 0
	for _, c := range d.calls.all() {
		n += c.carry.Stashes()
	}
	if d.upgrade.onCallsCounted != nil {
		d.upgrade.onCallsCounted()
	}
	n += shell.GetBackgroundManager().HandOffStashes()
	if err := hotswap.ReserveStashes(n); err != nil {
		return fmt.Errorf("%d for the output of what is running and 1 for the handoff itself: %w", n, err)
	}
	return nil
}

// callHandoff is a tool call as the next image gets it.
type callHandoff struct {
	Request []byte    `json:"request"` // the ToolRequest
	Started time.Time `json:"started"`
	// Command is daemon.Carry's note on the command the call runs.
	Command json.RawMessage `json:"command,omitempty"`
}

// callEndWait bounds how long a handoff waits for a call that is just ending,
// so that its result is on disk for the next image: a command being stopped
// gets its grace (daemon.ExecGraceDelay) and its output drain. A variable for
// the tests.
var callEndWait = 20 * time.Second

// HandOff is hotswap.Owner for the calls in flight. With canTake false their
// commands are stopped and the previous binary answers for them, from their
// running markers: interrupted by a restart, outcome unknown.
func (d *daemonClient) HandOff(canTake bool) (procs []hotswap.Process, takeBack func()) {
	// A revert runs beside a live runtime: no call may start from here on. It
	// is refused, and sent again once the daemon is back.
	d.upgrade.mu.Lock()
	wasDraining := d.upgrade.draining
	d.upgrade.draining = true
	d.upgrade.mu.Unlock()

	ending, stopWaiting := context.WithTimeout(context.Background(), callEndWait)
	defer stopWaiting()
	wait := func(c *toolCall) {
		select {
		case <-c.done:
		case <-ending.Done():
			logging.Warn(logPrefix+" A tool call did not end before the update; it is reported interrupted",
				"request_id", c.req.GetRequestId(), "tool", c.req.GetToolName())
		}
	}
	calls := d.calls.all()
	// What ends here first: a frozen command's output is read by nobody until
	// the next image runs. A call that neither ends nor crosses is there only
	// when the update was forced, and is cut off as at any restart.
	for _, c := range calls {
		if c.carry.Ending() {
			wait(c)
		}
	}
	var handed, stopped []*toolCall
	for _, c := range calls {
		command, ok := c.carry.HandOff()
		if !ok {
			if c.carry.Ending() {
				wait(c)
			}
			continue
		}
		c.cancel() // its goroutine has nothing left to do
		handed = append(handed, c)
		if !canTake || command != nil && !hotswap.CanHandOver(command.PID) {
			stopped = append(stopped, c)
			if command != nil {
				hotswap.Abandon(*command)
			}
			continue
		}
		procs = append(procs, handOffCall(c, command))
	}
	if len(procs) > 0 {
		logging.Info(logPrefix+" Tool calls handed to the next daemon image", "count", len(procs))
	}
	return procs, func() {
		// Their goroutines have nothing left to do, but may be in a disk write
		// that hangs. One given up on starts nothing and answers nothing.
		letGo, stopWaiting := context.WithTimeout(context.Background(), callEndWait)
		defer stopWaiting()
		for _, c := range handed {
			select {
			case <-c.done:
			case <-letGo.Done():
				logging.Warn(logPrefix+" A tool call handed over has not let go; it goes on without waiting for it", "request_id", c.req.GetRequestId())
				d.closeCall(c)
			}
		}
		hotswap.Return(procs)
		if d.upgrade.exitRequested() {
			return // the runtime that starts next takes them
		}
		d.upgrade.mu.Lock()
		d.upgrade.draining = wasDraining
		d.upgrade.mu.Unlock()
		d.registerTaken(hotswap.Take(hotswap.KindCall)) // owned already, and the swap holds the owners' lock
		d.resumeCalls()
		// Not under the lock a swap holds: a result goes to disk first.
		go func() {
			for _, c := range stopped {
				d.sendToolResultFor(c.session, c.req, interruptedResult(c.req.GetRequestId()))
			}
		}()
	}
}

func handOffCall(c *toolCall, command *hotswap.Process) hotswap.Process {
	var p hotswap.Process
	if command != nil {
		p = *command
	}
	h := callHandoff{Started: c.carry.Started(), Command: p.Meta}
	h.Request, _ = proto.Marshal(c.req) // it was unmarshaled from the wire
	p.Kind, p.ID = hotswap.KindCall, c.req.GetRequestId()
	p.Meta, _ = json.Marshal(h) // bytes and a time: cannot fail
	return p
}

// takeCalls makes d the owner of the calls in flight and registers those the
// previous image handed over as running, before anyone can ask about them;
// resumeCalls goes on with them.
func (d *daemonClient) takeCalls() {
	hotswap.TakeAs(hotswap.KindCall, d, d.registerTaken)
}

func (d *daemonClient) registerTaken(procs []hotswap.Process) {
	for _, p := range procs {
		var h callHandoff
		req := &reliantv1.ToolRequest{}
		err := json.Unmarshal(p.Meta, &h)
		if err == nil {
			err = proto.Unmarshal(h.Request, req)
		}
		if err != nil {
			// Its running marker answers for it: interrupted by a restart.
			logging.Error(logPrefix+" Could not take over a tool call from the previous daemon image", "request_id", p.ID, "error", err)
			hotswap.Abandon(p)
			continue
		}
		var command *hotswap.Process
		if p.PID > 0 {
			p.Meta = h.Command
			command = &p
		}
		d.results.start(req.GetRequestId())
		c := d.registerCall(nil, req, daemon.ResumeCarry(h.Started, command))
		d.takenMu.Lock()
		d.takenCalls = append(d.takenCalls, c)
		d.takenMu.Unlock()
	}
}

// resumeCalls runs the calls takeCalls registered.
func (d *daemonClient) resumeCalls() {
	d.takenMu.Lock()
	taken := d.takenCalls
	d.takenCalls = nil
	d.takenMu.Unlock()
	for _, c := range taken {
		logging.Info(logPrefix+" Going on with a tool call from the previous daemon image",
			"request_id", c.req.GetRequestId(), "tool", c.req.GetToolName(), "started", c.carry.Started())
		end := d.chatCalls.begin(requestChatID(c.req))
		go func() {
			defer end()
			d.runCall(c)
		}()
	}
}

// callTimeoutMs is what is left of the time limit c's tool runs under: all of
// it, but for a resumed call.
func callTimeoutMs(c *toolCall, now time.Time) int {
	limit := int(c.req.GetTimeoutMs())
	if limit <= 0 || c.carry == nil {
		return limit
	}
	return max(limit-int(now.Sub(c.carry.Started()).Milliseconds()), 1) // 0 is no limit
}

// interruptedResult is interruptedByRestartResponse as a call's result.
func interruptedResult(requestID string) *toolexec.ExecutionResult {
	r := interruptedByRestartResponse(requestID).GetToolResponse()
	return &toolexec.ExecutionResult{IsError: true, Content: r.Content, ErrorMessage: r.ErrorMessage, ErrorCode: r.ErrorCode}
}
