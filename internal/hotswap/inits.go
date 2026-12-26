// Copyright (c) 2026 Reliant Labs

package hotswap

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/osutil"
)

// Credential-sandbox inits across a swap.
//
// A credentials-none command runs under an init (internal/credsandbox) that
// must die with the daemon, by two independent mechanisms. Both would also
// kill it at the exec that replaces the daemon's image, unless:
//
//   - its parent-death signal does not fire. The kernel sends it when the
//     THREAD that forked the init ends, and execve ends every thread but the
//     one that calls it, which becomes the process's main thread. So inits are
//     forked, and the exec is made, on the main thread of every image ([Main]).
//     Another fixed thread would do for one exec only: the inits it forked are
//     the main thread's afterwards, and the next exec, or a revert, would have
//     to come from there;
//   - its liveness pipe does not hang up. The write end crosses in the handoff,
//     so the inits of every image watch the same pipe ([Liveness]).
//
// Nothing else changes: when the process ends, however it ends, the main
// thread ends and the write end closes.
//
// Because neither mechanism fires at such an exec, an init that no owner hands
// over would run on with nobody to end it. The handoff therefore lists every
// init, and the next image ends those that came without an owner ([Receive]).
//
// When the next image does not say it does all this (a revert to an older
// binary), or the main thread is stuck in a start, the exec is made as it was
// before: from another thread, without the pipe. The pipe hangs up then, which
// ends every init. The signal ends those the main thread forked as well; one
// that a start forked on the very thread that makes the exec gets none. An init
// already handed over by then reaches the next image as an exited command: its
// owner reads the rest of its output and that it was killed.

// kindSandboxInit in Handoff.Kinds says the image that wrote it keeps the
// inits it is handed alive. It is no kind of process: an init is handed over
// under its owner's kind.
const kindSandboxInit = "sandbox-init"

// errStartThreadBusy means the exec could not be made in a way that keeps the
// inits alive; nothing has changed.
var errStartThreadBusy = errors.New("hotswap: a command start is blocking the main thread")

// startWait is how long a start or a swap waits for the main thread, which a
// start holds only while it forks. A variable for the tests.
var startWait = 10 * time.Second

// starter hands work to the main thread.
var starter = struct {
	work    chan func()
	running atomic.Bool
	// stuck: a wait for the thread ran out, and it has finished nothing since.
	// Nobody else waits then.
	stuck atomic.Bool
}{work: make(chan func())}

// initProc is one init: the process, and its start time.
type initProc struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
	// kept: forked by the main thread, so an exec there does not kill it.
	kept bool
}

var inits struct {
	mu    sync.Mutex
	procs map[int]initProc
	// loose counts the starts under way on other threads. An init that has
	// not asked for its parent-death signal yet can only be stopped by the
	// pipe, so while there are any the pipe does not cross.
	loose int
	// staying: the swap under way ends the inits.
	staying bool
	// The liveness pipe. The write end is this process's alone. Both are kept
	// here for the life of the process: an *os.File nobody refers to is closed
	// by its finalizer, which would end every init.
	r, w *os.File
}

// Main runs run, the program, on a goroutine of its own and keeps the calling
// goroutine, which must be main's, for starting inits and for the exec. The
// program calls runtime.LockOSThread in an init function, which is what puts
// main on the main thread. Without that, and where there are no inits, it just
// runs run, and no init crosses a swap.
func Main(run func()) {
	if !onMainThread() {
		runtime.UnlockOSThread()
		run()
		return
	}
	over := make(chan struct{})
	starter.running.Store(true)
	defer starter.running.Store(false)
	go func() {
		defer close(over)
		run()
	}()
	for {
		select {
		case f := <-starter.work:
			f()
			starter.stuck.Store(false)
		case <-over:
			return
		}
	}
}

// onStartThread runs f on the main thread and waits for it. It reports false,
// and f never runs, when the thread did not come free within startWait.
func onStartThread(f func()) bool {
	if !starter.running.Load() {
		return false
	}
	done := make(chan struct{})
	job := func() {
		defer close(done)
		f()
	}
	select {
	case starter.work <- job:
		<-done
		return true
	default:
	}
	if starter.stuck.Load() {
		return false
	}
	timeout := time.NewTimer(startWait)
	defer timeout.Stop()
	select {
	case starter.work <- job:
		<-done
		return true
	case <-timeout.C:
		starter.stuck.Store(true)
		return false
	}
}

// startThreadFree waits for the main thread to come free, and reports false
// when it does not.
func startThreadFree() bool { return onStartThread(func() {}) }

// setInitsStay says whether the swap under way ends the inits (CanHandOver).
func setInitsStay(v bool) {
	inits.mu.Lock()
	defer inits.mu.Unlock()
	inits.staying = v
}

// StartInit is cmd.Start for a sandbox init (credsandbox.Start calls it). When
// the main thread is not free in time the init is started on this one: it runs
// as ever, and does not cross a swap (CanHandOver).
func StartInit(cmd *exec.Cmd) error {
	var err error
	if onStartThread(func() {
		if err = cmd.Start(); err == nil {
			inits.mu.Lock()
			recordInit(cmd.Process.Pid, true)
			inits.mu.Unlock()
		}
	}) {
		return err
	}
	inits.mu.Lock()
	inits.loose++
	inits.mu.Unlock()
	err = cmd.Start()
	inits.mu.Lock()
	defer inits.mu.Unlock()
	inits.loose--
	if err == nil {
		recordInit(cmd.Process.Pid, false)
	}
	return err
}

// recordInit enters a started init, not reaped yet, and drops those that are
// gone. Must hold inits.mu.
func recordInit(pid int, kept bool) {
	for old, p := range inits.procs {
		if id, ok := osutil.IdentifyProcess(old); !ok || !id.Same(p.Start) {
			delete(inits.procs, old)
		}
	}
	id, ok := osutil.IdentifyProcess(pid)
	if !ok {
		return
	}
	if inits.procs == nil {
		inits.procs = map[int]initProc{}
	}
	inits.procs[pid] = initProc{PID: pid, Start: id.Start, kept: kept}
}

// CanHandOver reports whether pid, a child of this process, lives on in the
// next image if its owner hands it over. Only a sandbox init may not. An owner
// asks before an update to know whether the command would hold it back, and
// again in HandOff, where the answer is the one for the swap under way.
func CanHandOver(pid int) bool {
	inits.mu.Lock()
	defer inits.mu.Unlock()
	p, isInit := inits.procs[pid]
	if !isInit {
		return true
	}
	if id, ok := osutil.IdentifyProcess(pid); ok && !id.Same(p.Start) {
		return true // that init is gone, and its pid another command's
	}
	return p.kept && starter.running.Load() && !inits.staying
}

// Liveness is the read end of the pipe that hangs up when this process, not
// this image of it, is gone. Every init inherits it; it is never closed.
func Liveness() (*os.File, error) {
	inits.mu.Lock()
	defer inits.mu.Unlock()
	if inits.r == nil {
		r, w, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		inits.r, inits.w = r, w
	}
	return inits.r, nil
}

// handoffInits is what a handoff says about inits.
type handoffInits struct {
	r, w  *os.File
	procs []initProc
}

// execKeepingInits is Exec such that no init dies of it. On
// errStartThreadBusy nothing was attempted.
func execKeepingInits(path string, argv, env []string, h *Handoff) error {
	err := errStartThreadBusy
	onStartThread(func() {
		// Held across the exec: an init starting on another thread comes
		// before it, and is counted, or after it failed.
		inits.mu.Lock()
		defer inits.mu.Unlock()
		if inits.loose > 0 {
			return
		}
		if inits.r != nil {
			h.inits = &handoffInits{r: inits.r, w: inits.w}
			for _, p := range inits.procs {
				h.inits.procs = append(h.inits.procs, p)
			}
		}
		err = Exec(path, argv, env, h)
	})
	return err
}

// adoptInits takes over the previous image's liveness pipe and inits, and ends
// the inits nobody handed over.
func adoptInits(h *Handoff) {
	if h.inits == nil {
		return
	}
	owned := make(map[int]uint64, len(h.Processes))
	for _, p := range h.Processes {
		owned[p.PID] = p.Start
	}
	inits.mu.Lock()
	defer inits.mu.Unlock()
	inits.r, inits.w = h.inits.r, h.inits.w
	inits.procs = map[int]initProc{}
	for _, p := range h.inits.procs {
		if start, ok := owned[p.PID]; ok && start == p.Start {
			p.kept = true // the exec made this image's main thread its parent
			inits.procs[p.PID] = p
		} else {
			Abandon(Process{PID: p.PID, Start: p.Start})
		}
	}
}
