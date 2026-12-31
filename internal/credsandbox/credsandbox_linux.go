// Copyright (c) 2025 Reliant Labs
//go:build linux

package credsandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Available reports why this machine cannot run the sandbox, or nil. The answer
// is cached for the life of the process. It waits for the probe that finds it
// out, at most probeLimit; a noAnswer error is none, and a later call asks
// again.
func Available(self string) error {
	p := startProbe(self)
	<-p.answered
	return p.err
}

// inForce reports whether every credentials-none command this process starts
// runs in the sandbox: false only once the machine has refused it. It waits at
// most signalWait for that answer. Without one, or without the helper binary
// (selfErr), it is true all the same: Apply then starts no such command.
func inForce(self string, selfErr error) bool {
	if selfErr != nil {
		return true
	}
	p := startProbe(self)
	timeout := time.NewTimer(signalWait)
	defer timeout.Stop()
	select {
	case <-p.answered:
	case <-timeout.C:
		select {
		case <-p.answered: // both at once: the answer counts
		default:
			return true
		}
	}
	return p.err == nil || noAnswer(p.err)
}

// StartProbe starts finding out, in the background, whether this machine allows
// the sandbox, so that the first command rarely waits for it. For a program that
// goes on to run commands, the daemon: any other leaves it to its first command.
func StartProbe() {
	if self, err := os.Executable(); err == nil && Enabled() {
		startProbe(self)
	}
}

// Apply rewrites cmd, which has not been started, to run inside the sandbox:
// cmd runs the binary at self as HelperArg, which builds the namespaces and then
// execs the original command with its path, arguments, directory and
// environment unchanged. A non-empty refusal means the command must not run;
// the caller reports it as the command's output.
//
// self is the program that dispatches HelperArg: os.Executable() in the daemon,
// the test binary's own path in a test.
func Apply(cmd *exec.Cmd, self string, plan Plan) (refusal string) {
	return apply(cmd, self, plan, hotswap.Liveness)
}

// apply is Apply with the liveness pipe as a parameter, so a test can hand the
// helper one whose starter is already gone.
func apply(cmd *exec.Cmd, self string, plan Plan, alive func() (*os.File, error)) (refusal string) {
	if !Enabled() {
		return ""
	}
	if cmd == nil || cmd.Process != nil || cmd.Err != nil || len(cmd.Args) == 0 {
		return ""
	}
	if self == "" {
		return Refusal(errors.New("the sandbox helper binary was not found"))
	}
	if _, err := os.Stat(self); err != nil {
		return Refusal(fmt.Errorf("the sandbox helper binary is gone: %w", err))
	}
	if err := Available(self); err != nil {
		return Refusal(err)
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ() //nolint:forbidigo // a command with no environment of its own inherits this process's; the helper needs it written down to add its descriptor
	}

	plan, err := prepareOverlays(plan)
	if err != nil {
		return Refusal(err)
	}
	runDir, runDirFile, err := newRunDir()
	if err != nil {
		return Refusal(fmt.Errorf("making the command's run directory: %w", err))
	}
	parentFD, err := unix.Open(filepath.Dir(runDir), unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		_ = runDirFile.Close()
		_ = removeTree(runDir)
		return Refusal(fmt.Errorf("opening the run directory's parent: %w", err))
	}
	parentFile := os.NewFile(uintptr(parentFD), filepath.Dir(runDir))
	abandon := func(cause error) string {
		_ = runDirFile.Close()
		_ = parentFile.Close()
		_ = removeTree(runDir)
		return Refusal(cause)
	}
	// From here the run directory is used through its descriptor only.
	ref := "/proc/self/fd/" + strconv.Itoa(int(runDirFile.Fd()))
	if err := makePrivateTmpDirs(ref); err != nil {
		return abandon(fmt.Errorf("making the command's private /tmp: %w", err))
	}
	cmd.Env = privateTmpEnv(cmd.Env)
	if len(plan.Overlay) > 0 {
		if overlayErr := overlayAvailable(); overlayErr != nil {
			var err error
			if plan, cmd.Env, err = withoutOverlays(plan, cmd.Env, ref); err != nil {
				return abandon(err)
			}
		}
	}

	aliveR, err := alive()
	if err != nil {
		return abandon(fmt.Errorf("making the sandbox's liveness pipe: %w", err))
	}
	// The run directory and its parent travel as descriptors the helper
	// inherits, after the caller's own ExtraFiles, then the spec's pipe, then
	// the liveness pipe (dieWithParent).
	first := 3 + len(cmd.ExtraFiles)
	payload, err := json.Marshal(spec{Plan: plan, Path: cmd.Path, Argv: cmd.Args, Dir: cmd.Dir,
		RunDir: runDir, RunDirFD: first, RunParentFD: first + 1, TmpRoot: os.TempDir()})
	if err != nil {
		return abandon(err)
	}
	// The spec travels on a pipe the helper inherits: not on the command line,
	// where ps would show it, and not in the environment, which the command
	// would inherit.
	r, w, err := os.Pipe()
	if err != nil {
		return abandon(err)
	}
	go func() {
		defer w.Close()
		_, _ = w.Write(payload)
	}()

	cmd.Path = self
	cmd.Args = []string{self, HelperArg}
	cmd.ExtraFiles = append(cmd.ExtraFiles, runDirFile, parentFile, r, aliveR)
	// The liveness pipe is this process's, shared by every init it starts and
	// by every image a self-update execs into: Release never closes it.
	sandboxFiles.Store(cmd, []*os.File{runDirFile, parentFile, r})
	cmd.Env = append(cmd.Env, specFDEnv+"="+strconv.Itoa(first+2), parentFDEnv+"="+strconv.Itoa(first+3))
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	namespaces(cmd.SysProcAttr)
	if plan.OwnNetwork {
		cmd.SysProcAttr.Cloneflags |= syscall.CLONE_NEWNET
		cmd.SysProcAttr.AmbientCaps = append(cmd.SysProcAttr.AmbientCaps, unix.CAP_NET_ADMIN)
	}
	return ""
}

func namespaces(a *syscall.SysProcAttr) {
	a.Cloneflags |= syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS | syscall.CLONE_NEWPID
	// One id maps to itself, so files keep their owner and the command keeps the
	// daemon's uid; no id is added, so there is nothing to escalate to.
	a.UidMappings = []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}}
	a.GidMappings = []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}}
	a.GidMappingsEnableSetgroups = false
	// The helper needs CAP_SYS_ADMIN inside its own user namespace to mount, and
	// CAP_SETPCAP to empty the bounding set; an overlay mount takes the
	// mounter's file capabilities for its copy-ups and work directory too
	// (they reach only the files of the one id mapped). It drops everything
	// before the command runs.
	a.AmbientCaps = append(a.AmbientCaps, unix.CAP_SYS_ADMIN, unix.CAP_SETPCAP,
		unix.CAP_DAC_OVERRIDE, unix.CAP_DAC_READ_SEARCH, unix.CAP_FOWNER, unix.CAP_CHOWN, unix.CAP_FSETID)
}

// specFDEnv names the file descriptor the helper reads its spec from. The
// helper removes it from the environment before the command starts.
const specFDEnv = "RELIANT_CRED_SANDBOX_FD"

// parentFDEnv names the descriptor of the starting process's liveness pipe
// the helper inherits (dieWithParent). The helper removes it from the
// environment before the command starts.
const parentFDEnv = "RELIANT_CRED_SANDBOX_PARENT_FD"

// parentDeathSignal is the signal the kernel sends an init whose starter is
// gone. A variable for the tests, which prove the pipe alone.
var parentDeathSignal = unix.SIGKILL

// dieWithParent makes this init die with the process that started it (the
// daemon, a test binary), so a sandbox is never left running with nobody to
// end it: an orphaned init is uninspectable (undumpable) and holds every
// worktree reclaim on the machine (Reliant bug e5c97001). A sandboxed command
// therefore survives neither a stop nor a crash of the daemon that started it
// (owner decision, 2026-11-10). It does survive the daemon replacing its own
// image in a self-update, which is the same process (owner decision,
// 2026-12-24; internal/hotswap's inits.go).
//
// Two mechanisms, each enough alone. The first is the parent-death signal. It
// is SIGKILL, not SIGTERM: this init forwards SIGTERM to its command and waits
// for it, so a command that ignores SIGTERM, or is stopped, would keep the
// orphan alive with no parent left to escalate (the orphan on 2026-11-10 was
// exactly that: its command stopped, SIGTERM forwarded and pending). Killing a
// PID namespace's init kills every process in it, and the daemon removes the
// run directory of a killed init (sweepRunDirs). The kernel sends the signal
// when the thread that forked this process ends: the daemon's main thread
// (Start), or one that lives as long as the daemon, since Go does not end
// unlocked threads (go.dev/issue/27505).
//
// The second is the liveness pipe (hotswap.Liveness): it hangs up when the
// process holding its write end is gone. It is checked here, for a starter
// that exited before the prctl took effect and so sends nothing (getppid()
// cannot tell: the starter is outside this PID namespace, where it reads as
// 0), and watched while the command runs (exitWithParent).
func dieWithParent() error {
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(parentDeathSignal), 0, 0, 0); err != nil {
		return fmt.Errorf("setting the parent-death signal: %w", err)
	}
	fd, ok := parentFD()
	if !ok {
		// The availability probe: run and waited for by its starter, so it
		// cannot outlive it; the prctl above still holds.
		return nil
	}
	unix.CloseOnExec(fd)
	gone, err := hungUp(fd, 0)
	if err != nil {
		return fmt.Errorf("checking that the process that started this sandbox is alive: %w", err)
	}
	if gone {
		return errors.New("the process that started this sandbox has exited")
	}
	return nil
}

// exitWithParent ends this init, and with it its whole PID namespace, when the
// liveness pipe hangs up. It leaves at once: the starter that would read the
// command's status is gone, and removes the run directory at its next start,
// as a killed init's.
func exitWithParent() {
	fd, ok := parentFD()
	if !ok {
		return
	}
	go func() {
		// An error leaves the parent-death signal alone in charge.
		if gone, err := hungUp(fd, -1); err == nil && gone {
			syscall.Exit(128 + int(unix.SIGKILL))
		}
	}()
}

// parentFD is the read end of the starter's liveness pipe.
func parentFD() (int, bool) {
	fd, err := strconv.ParseInt(os.Getenv(parentFDEnv), 10, 32) //nolint:forbidigo // the helper's private channel from its parent; not configuration
	return int(fd), err == nil && fd >= 3
}

// hungUp waits up to timeout milliseconds (-1: for good) for the pipe at fd to
// hang up. Nothing is ever written to it: any event is its hang-up.
func hungUp(fd, timeout int) (bool, error) {
	for {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return n > 0 && fds[0].Revents != 0, err
	}
}

type spec struct {
	Plan Plan
	Path string
	Argv []string
	Dir  string
	// RunDir holds the upper and work directories of the command's overlays;
	// the helper removes it when the command exits.
	RunDir string `json:",omitempty"`
	// RunDirFD and RunParentFD are the descriptors the helper inherits of the
	// run directory and the directory holding it. The helper reaches the run
	// directory only through RunDirFD, and removes it from RunParentFD only
	// while RunDir's name there is still that directory.
	RunDirFD    int `json:",omitempty"`
	RunParentFD int `json:",omitempty"`
	// TmpRoot is the daemon's temp directory (os.TempDir), which the command's
	// private /tmp covers when it is under /tmp (privateTmp).
	TmpRoot string `json:",omitempty"`
	// ProbeOverlay, in the probe only, is a directory to try an overlay mount
	// in. The helper prints the outcome as its one line of output.
	ProbeOverlay string `json:",omitempty"`
}

// probeSlow is how long a probe takes before the log says which step it is at,
// probeLimit how long before the commands waiting for it are refused, and
// probePause how long after one that could not run the next may start.
// Variables for the tests, as are the functions.
var (
	probeSlow      = 5 * time.Second
	probeLimit     = 2 * time.Minute
	probePause     = 5 * time.Second
	helperProbe    = runHelperProbe
	removeProbeDir = removeOwnedDir
	probeAfterFunc = func(d time.Duration, f func()) probeTimer { return time.AfterFunc(d, f) }
)

type probeTimer interface {
	Stop() bool
	Reset(time.Duration) bool
}

var (
	probeMu       sync.Mutex // guards lastProbe
	lastProbe     *hostProbe
	overlayResult error
	// probeCauses holds why probes could not run, each logged once.
	probeCauses sync.Map
)

// The steps of a probe, as the log names them.
const (
	probeMakesDir = "making the probe directory"
	probeRecords  = "recording the probe directory's owner"
	probeStarts   = "starting the helper"
	probeWaits    = "waiting for the helper"
	probeRemoves  = "removing the probe directory"
)

// hostProbe is one run of the helper to learn whether this machine allows the
// sandbox.
type hostProbe struct {
	// first says that this image made no probe before it.
	first bool
	// answered is closed once err and retryAt are set: the machine's answer,
	// or a noAnswer error and when the next probe may start.
	answered chan struct{}
	err      error
	retryAt  time.Time
	ended    chan struct{} // closed once its helper is gone
	removed  chan struct{} // closed once its directory is gone too

	mu      sync.Mutex // guards what follows
	step    string
	entered time.Time
	pid     int      // the helper's, while the probe waits for it
	took    []string // the steps before this one, each with its duration
}

// startProbe returns the probe whose answer holds for this process: the last
// one, or a new one when there is none or the last got no answer. A helper
// that outlives its kill (stuck in the kernel) is never joined by a second.
func startProbe(self string) *hostProbe {
	probeMu.Lock()
	defer probeMu.Unlock()
	if lastProbe != nil && !lastProbe.over() {
		return lastProbe
	}
	lastProbe = &hostProbe{first: lastProbe == nil, answered: make(chan struct{}), ended: make(chan struct{}), removed: make(chan struct{})}
	go lastProbe.run(self, probeSlow, probeLimit)
	return lastProbe
}

// over reports whether p got no answer, its helper is gone and another may start.
func (p *hostProbe) over() bool {
	select {
	case <-p.ended:
	default:
		return false
	}
	select {
	case <-p.answered:
		return noAnswer(p.err) && !time.Now().Before(p.retryAt)
	default:
		return false
	}
}

func (p *hostProbe) run(self string, slowAfter, limit time.Duration) {
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), limit) // kills the helper
	defer cancel()
	slow := probeAfterFunc(slowAfter, p.reportSlow)
	defer slow.Stop()

	type answer struct{ overlay, err error }
	answers := make(chan answer, 1)
	go func() {
		defer close(p.removed)
		p.enter(probeMakesDir, 0)
		dir, dirErr := os.MkdirTemp("", probeDirPrefix)
		var overlay, err error
		if dirErr != nil {
			err = notRun(probeMakesDir, dirErr)
		} else {
			p.enter(probeRecords, 0)
			_ = recordProbeOwner(dir) // for a sweep only: without it the directory may stay
			overlay, err = helperProbe(ctx, self, dir, p)
		}
		p.enter(probeRemoves, 0)
		answers <- answer{overlay, err}
		// A self-update keeps the pid and the start time, so to a sweep the
		// image before this one still runs. What is recorded as this process's
		// at its first probe, but for that probe's own, is that image's. Listed
		// before ended lets a second probe make one.
		var left []string
		if self := probeOwner(); p.first && self != "" {
			left = ownedDirs(os.TempDir(), probeDirPrefix, func(owner string) bool { return owner == self })
			left = slices.DeleteFunc(left, func(d string) bool { return d == dir })
		}
		close(p.ended)
		if dirErr == nil {
			_ = removeProbeDir(dir)
		}
		for _, dir := range left {
			_ = removeProbeDir(dir)
		}
	}()

	unfinished := func(at string) error { return fmt.Errorf("%w after %s, at %s", errProbeUnfinished, limit, at) }
	var a answer
	select {
	case a = <-answers:
	case <-ctx.Done():
		at := p.at()
		select {
		case a = <-answers: // both at once: the answer counts
		default:
			a.err = unfinished(at)
		}
	}
	if a.err != nil && ctx.Err() != nil && !errors.Is(a.err, errProbeUnfinished) {
		a.err = unfinished(probeWaits) // the kill's doing, not the machine's answer
	}
	p.err, overlayResult = a.err, a.overlay
	var failed *probeFailure
	if errors.As(a.err, &failed) {
		p.retryAt = time.Now().Add(probePause)
	}
	close(p.answered)
	switch {
	case failed != nil:
		if _, logged := probeCauses.LoadOrStore(failed.cause(), true); !logged {
			logging.Warn("credsandbox: the sandbox probe could not run; credentials-none commands are refused until one does, "+
				"and the next command starts another after a short pause. The same cause is not logged again", "reason", a.err.Error())
		}
	case errors.Is(a.err, errProbeUnfinished):
		logging.Warn("credsandbox: the sandbox probe ran out of time; credentials-none commands are refused until one finishes, "+
			"and the next command starts another once this one's helper is gone", "reason", a.err.Error())
	case a.err != nil:
		logging.Warn("credsandbox: this machine refused the sandbox, so every credentials-none command is refused "+
			"and credentialed commands get no "+SignalEnv, "reason", a.err.Error())
	case a.overlay != nil:
		logging.Warn("credsandbox: this kernel refused an unprivileged overlay mount, so credentials-none commands "+
			"get private, empty Go caches (seeded from the shared module cache) and the shared tool caches read-only; "+
			"builds in them start cold", "reason", a.overlay.Error())
	}

	// Nothing waits for the directory's removal.
	slow.Reset(slowAfter)
	<-p.removed
	if total := time.Since(began); total > slowAfter {
		p.enter("", 0)
		logging.Info("credsandbox: the slow sandbox probe is over", "took", total.Round(time.Millisecond).String(), "steps", strings.Join(p.took, ", "))
	}
}

// enter records that p is at step, with the helper pid if it waits for one.
func (p *hostProbe) enter(step string, pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.step != "" {
		p.took = append(p.took, p.step+" "+now.Sub(p.entered).Round(time.Millisecond).String())
	}
	p.step, p.entered, p.pid = step, now, pid
}

// at is the step p is at. For the helper it adds what the kernel says of it: a
// process that waits for the disk or a lock shows it there.
func (p *hostProbe) at() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pid == 0 {
		return p.step
	}
	dir := filepath.Join("/proc", strconv.Itoa(p.pid))
	state, wchan := "unknown", "unknown"
	if raw, err := os.ReadFile(filepath.Join(dir, "stat")); err == nil {
		if f := strings.Fields(string(raw[bytes.LastIndexByte(raw, ')')+1:])); len(f) > 0 {
			state = f[0]
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "wchan")); err == nil && len(raw) > 0 && string(raw) != "0" {
		wchan = string(raw)
	}
	return fmt.Sprintf("%s (pid %d, state %s, in the kernel at %s)", p.step, p.pid, state, wchan)
}

func (p *hostProbe) reportSlow() {
	waiting := true
	select {
	case <-p.answered:
		waiting = false
	default:
	}
	logging.Warn("credsandbox: the sandbox probe is slow", "step", p.at(), "commands_wait_for_it", waiting)
}

// overlayAvailable reports why the kernel refused the probe's unprivileged
// overlay mount, or nil. Only meaningful once Available returned nil.
func overlayAvailable() error { return overlayResult }

// overlayProbeOK is the probe's output when its overlay mount worked.
const overlayProbeOK = "overlay: ok"

// probeFailure is why a probe could not run: an errProbeNotRun.
type probeFailure struct {
	step string
	err  error
}

func notRun(step string, err error) error { return &probeFailure{step, err} }

func (f *probeFailure) Error() string {
	return fmt.Sprintf("%v, at %s: %v", errProbeNotRun, f.step, f.err)
}

func (f *probeFailure) Unwrap() []error { return []error{errProbeNotRun, f.err} }

// cause names the failure without what differs each time, as the name of the
// probe directory does.
func (f *probeFailure) cause() string {
	var errno syscall.Errno
	if errors.As(f.err, &errno) {
		return f.step + ": " + errno.Error()
	}
	return f.step + ": " + f.err.Error()
}

// willPass reports whether err is the machine being short of processes, memory
// or descriptors.
func willPass(err error) bool {
	return errors.Is(err, unix.EAGAIN) || errors.Is(err, unix.ENOMEM) || errors.Is(err, unix.EMFILE) || errors.Is(err, unix.ENFILE)
}

// startWillPass is willPass for the helper's start. There the binary may also
// just be replaced (ENOENT, ETXTBSY), and ENOSPC is a limit on the number of
// namespaces, which passes unless the limit allows none.
func startWillPass(err error) bool {
	return willPass(err) || errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ETXTBSY) ||
		errors.Is(err, unix.ENOSPC) && !namespacesForbidden()
}

// userLimits is where the kernel shows this user namespace's limits. A
// variable for the tests.
var userLimits = "/proc/sys/user"

// namespacesForbidden reports whether a limit allows no namespace of a kind
// the sandbox needs. A limit that cannot be read, or that is an outer
// namespace's, is not known to.
func namespacesForbidden() bool {
	for _, kind := range []string{"user", "mnt", "pid"} {
		if raw, err := os.ReadFile(filepath.Join(userLimits, "max_"+kind+"_namespaces")); err == nil && strings.TrimSpace(string(raw)) == "0" {
			return true
		}
	}
	return false
}

// probeCutShortExitCode is the helper's exit status, in the probe only, when it
// failed at something that will pass (EX_TEMPFAIL).
const probeCutShortExitCode = 75

// helperWasCutShort reports whether err, from waiting for the probe's helper,
// is no refusal of the machine's: the helper said so, was killed (the kernel
// does it when memory runs out), or its Go runtime gave up (exit status 2),
// which it does without memory or a thread.
func helperWasCutShort(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && (status.Signaled() && status.Signal() == syscall.SIGKILL ||
		status.Exited() && (status.ExitStatus() == probeCutShortExitCode || status.ExitStatus() == 2))
}

// helperExitCode is the helper's exit status after a step failed with one of
// a's errors.
func helperExitCode(probe bool, a []any) int {
	for _, v := range a {
		if err, ok := v.(error); ok && probe && (willPass(err) || errors.Is(err, unix.ENOSPC)) {
			return probeCutShortExitCode
		}
	}
	return RefusedExitCode
}

// runHelperProbe runs the helper once on /bin/true with an empty plan, to learn
// whether this machine allows the namespaces at all, and whether it allows an
// overlay mount inside them (the private caches; see withoutOverlays).
// It returns the overlay's refusal and the machine's. The end of ctx kills the
// helper.
func runHelperProbe(ctx context.Context, self, probeDir string, p *hostProbe) (overlay, err error) {
	payload, _ := json.Marshal(spec{Path: "/bin/true", Argv: []string{"true"}, Dir: "/", ProbeOverlay: probeDir})
	r, w, err := os.Pipe()
	if err != nil {
		return nil, notRun(probeStarts, err)
	}
	_, _ = w.Write(payload)
	_ = w.Close()

	cmd := exec.CommandContext(ctx, self)
	cmd.Args = []string{self, HelperArg}
	cmd.ExtraFiles = []*os.File{r}
	cmd.Env = []string{"PATH=/usr/bin:/bin", specFDEnv + "=3"}
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	namespaces(cmd.SysProcAttr)
	// The verdict is the helper's stdout alone. Its stderr is the refusal when
	// it fails, and otherwise noise the verdict must not read: the Go runtime
	// of a helper built with -cover prints "warning: GOCOVERDIR not set" there
	// as it exits, which once turned "overlay: ok" into a refusal and every
	// credentials-none command's caches read-only.
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	p.enter(probeStarts, 0)
	if err = cmd.Start(); err == nil {
		p.enter(probeWaits, cmd.Process.Pid)
		err = cmd.Wait()
	} else if startWillPass(err) {
		err = notRun(probeStarts, err)
	}
	_ = r.Close()
	if noAnswer(err) {
		return nil, err
	}
	if helperWasCutShort(err) {
		reason, _, _ := strings.Cut(strings.TrimSpace(errOut.String()), "\n")
		return nil, notRun(probeWaits, fmt.Errorf("%w: %s", err, reason))
	}
	if err != nil {
		msg := strings.TrimSpace(errOut.String() + "\n" + out.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	if got := strings.TrimSpace(out.String()); got != overlayProbeOK {
		if got == "" {
			got = strings.TrimSpace(errOut.String())
		}
		return errors.New(strings.TrimPrefix(got, "overlay: ")), nil
	}
	return nil, nil
}

// Dispatch runs this process as the sandbox helper and exits when its first
// argument is HelperArg, and returns at once otherwise. A program that runs
// credentials-none commands calls it first, before anything else.
func Dispatch() {
	dispatched.Store(true)
	if len(os.Args) < 2 || os.Args[1] != HelperArg {
		return
	}
	os.Exit(runHelper())
}

// runHelper is the sandbox's init (PID 1 of the new PID namespace). It reads the
// spec, rebuilds the filesystem view, drops every privilege, and runs the
// command as its only child until it exits.
func runHelper() int {
	// Capabilities, no_new_privs and the bounding set belong to a thread, and the
	// command inherits them from the thread that forks it: every step below, and
	// the fork, stay on this one.
	runtime.LockOSThread()

	var s spec
	fail := func(format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "credsandbox: "+format+"\n", a...)
		return helperExitCode(s.ProbeOverlay != "", a)
	}
	// First, before anything this init sets up could outlive its starter.
	if err := dieWithParent(); err != nil {
		return fail("%v", err)
	}

	fd, err := strconv.Atoi(os.Getenv(specFDEnv)) //nolint:forbidigo // the helper's private channel from its parent; not configuration
	if err != nil || fd < 3 {
		return fail("no spec")
	}
	f := os.NewFile(uintptr(fd), "spec")
	raw, err := io.ReadAll(f)
	_ = f.Close()
	if err != nil {
		return fail("reading spec: %v", err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return fail("decoding spec: %v", err)
	}
	if os.Getpid() != 1 {
		return fail("not the init of a PID namespace (pid %d)", os.Getpid())
	}

	if s.Dir == "" {
		// The command starts in this init's directory. Named by its path, so
		// the command's chdir resolves through the view built below: a
		// directory inherited as is stays on the mount it was on, and `..`
		// from there walks the filesystem the view covers.
		s.Dir, _ = os.Getwd()
	}
	runDir := "" // as this init reaches it: through its descriptor
	if s.RunDir != "" {
		// The run directory and its parent arrive as descriptors. Close-on-exec
		// first: the command must never inherit a way back into the daemon's
		// /tmp. Then the name RunDir must still be that directory, and the
		// directory still a private one of this user's (newRunDir).
		for _, fd := range []int{s.RunDirFD, s.RunParentFD} {
			if fd < 3 {
				return fail("no run directory descriptor")
			}
			unix.CloseOnExec(fd)
		}
		if err := checkRunDir(s.RunDirFD); err != nil {
			return fail("%v", err)
		}
		name := filepath.Base(s.RunDir)
		if !sameDirAt(s.RunDirFD, s.RunParentFD, name) {
			return fail("the run directory %s is no longer the one the daemon made", s.RunDir)
		}
		// The inherited descriptors belong to the daemon's mount namespace,
		// and the kernel binds nothing from a mount outside this one. So the
		// run directory is opened again here, and used only once it is proved
		// to be the very directory the daemon made and handed over.
		nsFD, err := unix.Open(s.RunDir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return fail("opening the run directory: %v", err)
		}
		if !sameDir(nsFD, s.RunDirFD) {
			return fail("the run directory %s is no longer the one the daemon made", s.RunDir)
		}
		runDir = "/proc/self/fd/" + strconv.Itoa(nsFD)
		// Removed when the command exits, by this init; the daemon removes the
		// run directory of an init that was killed first (sweepRunDirs), once
		// the process this names is gone. Recorded before the private /proc
		// goes on: there, this process is 1.
		defer removeRunDir(runDir, nsFD, s.RunParentFD, name)
		self, err := os.Readlink("/proc/self")
		if err != nil {
			return fail("reading this init's pid: %v", err)
		}
		if err := writeOwnerAt(s.RunDirFD, self); err != nil {
			return fail("recording the run directory's owner: %v", err)
		}
	}

	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fail("making mounts private: %v", err)
	}
	// A /proc of this namespace's own, or the command would see (and read the
	// environment and memory of) every process of the daemon's namespace.
	if err := unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fail("mounting a private /proc: %v", err)
	}
	if s.ProbeOverlay != "" {
		if err := probeOverlay(s.ProbeOverlay); err != nil {
			fmt.Printf("overlay: %v\n", err)
		} else {
			fmt.Println(overlayProbeOK)
		}
		return 0
	}
	if err := applyPlan(&s.Plan, runDir, s.Dir, s.TmpRoot); err != nil {
		return fail("%v", err)
	}
	var outputs []snapshotOutput
	defer func() { closeSnapshotOutputs(outputs) }()
	if err := installSnapshots(s.Plan.Snapshots, &outputs); err != nil {
		return fail("installing approved files: %v", err)
	}
	if s.Plan.OwnNetwork {
		if err := loopbackUp(); err != nil {
			return fail("bringing up the command's loopback: %v", err)
		}
	}
	if err := dropPrivileges(); err != nil {
		return fail("dropping privileges: %v", err)
	}
	// Again, after every change to this init's credentials and just before
	// the command starts: it re-asserts the signal and re-checks the starter
	// at the last moment it matters.
	if err := dieWithParent(); err != nil {
		return fail("%v", err)
	}
	exitWithParent()
	// Not on a terminal: an interactive shell is not a step, and the line
	// would sit above its prompt on every terminal an org's policy opens.
	if !s.Plan.Terminal {
		noticeDeprecatedReadable(s.Plan.DeprecatedReadable)
		_, _ = os.Stderr.WriteString(engineConflictNotice(s.Plan.EngineConflicts))
	}
	if s.Plan.View != nil {
		s.Plan.View.report()
	}
	code := superviseCommand(s)
	if err := publishSnapshotOutputs(outputs); err != nil {
		return fail("publishing approved command outputs: %v", err)
	}
	if s.RunDir != "" {
		reportDiscarded(s.Plan, runDir)
		reportDiscardedRecords(s.Plan, runDir)
		if s.Plan.View != nil {
			s.Plan.View.reportDiscarded(runDir, code)
		}
	}
	return code
}

// loopbackUp brings up "lo" in this init's own network namespace, so a command
// with no network still reaches the servers it starts itself.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(fd) }()
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return err
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr)
}

// superviseCommand starts the command as the init's only child, forwards the
// signals aimed at the init to the command's process group, reaps orphans, and
// returns the command's status.
func superviseCommand(s spec) int {
	args := s.Argv
	if len(args) == 0 {
		args = []string{s.Path}
	}
	// Subscribed before the command exists: PID 1 ignores a signal it has no
	// handler for, so a SIGTERM from the daemon's timeout would otherwise be lost.
	sigs := make(chan os.Signal, 16)
	signal.Notify(sigs, syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGUSR1, syscall.SIGUSR2)

	env := withoutSpecFD(os.Environ()) //nolint:forbidigo // hands the command the environment the daemon built for it, minus the helper's own variable
	if s.RunDir != "" {
		// Again here, not only in Apply: the daemon adds variables after it
		// (proctree gives every command a GOTMPDIR of its own, under the
		// machine's /tmp, which the command cannot see).
		env = privateTmpEnv(env)
	}
	// Read from the view built for the command: its mounts are the ones a
	// hard link from pnpm's store must not cross (pnpm_linux.go).
	if mounts, err := readMounts(); err == nil {
		var private []string
		for _, o := range s.Plan.Overlay {
			private = append(private, canonical(o.Path))
		}
		env = pnpmStoreEnv(env, s.Dir, mounts, private)
	}
	// An interactive shell on the helper's terminal (Plan.Terminal) runs in
	// the terminal's foreground: in a background process group it would stop
	// on SIGTTIN at its first read. The helper is the session leader and the
	// terminal is its stdin (descriptor 0, here as in the child).
	sys := &syscall.SysProcAttr{Setpgid: true}
	if s.Plan.Terminal {
		sys.Foreground, sys.Ctty = true, 0
	}
	if err := closeInheritedOnExec(); err != nil {
		fmt.Fprintf(os.Stderr, "credsandbox: %v\n", err)
		return RefusedExitCode
	}
	pid, err := syscall.ForkExec(s.Path, args, &syscall.ProcAttr{
		Dir:   s.Dir,
		Env:   env,
		Files: []uintptr{0, 1, 2},
		Sys:   sys,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "credsandbox: starting %s: %v\n", s.Path, err)
		if errors.Is(err, syscall.ENOENT) {
			return 127
		}
		return RefusedExitCode
	}
	go func() {
		for sig := range sigs {
			// ESRCH: the command is already gone and about to be reaped.
			_ = syscall.Kill(-pid, sig.(syscall.Signal))
		}
	}()
	code := reapUntil(pid)
	endNamespace()
	return code
}

// endNamespace kills every process left in this PID namespace once the
// command has exited, and reaps them, before the init does anything else.
// The kernel kills them only when the init itself exits, and the init still
// has work after the command: reporting what it discarded, removing the run
// directory (a large overlay's upper directory takes a while), and the Go
// runtime's own exit (a race-instrumented binary sleeps a second there). A
// process the command left in the background (`&`, setsid, nohup) could
// write a kept directory all that time, after its command had ended.
func endNamespace() {
	// From a PID namespace's init, -1 is every other process in it.
	_ = syscall.Kill(-1, syscall.SIGKILL)
	for {
		var ws syscall.WaitStatus
		if _, err := syscall.Wait4(-1, &ws, 0, nil); err != nil && !errors.Is(err, syscall.EINTR) {
			return // ECHILD: none left
		}
	}
}

// closeInheritedOnExec marks every descriptor above stderr close-on-exec, so
// the command inherits 0, 1 and 2 and nothing else. ForkExec passes on every
// descriptor that is not close-on-exec, and this init inherits whatever its
// starter's own ancestry left open without the flag: a shell's `exec 9>lock`
// above the daemon (the release gate's run lock) reached a sandboxed command
// as its descriptor 9.
func closeInheritedOnExec() error {
	if err := unix.CloseRange(3, math.MaxUint32, unix.CLOSE_RANGE_CLOEXEC); err == nil {
		return nil
	}
	// A kernel before 5.11: each descriptor this init has open, by name.
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return fmt.Errorf("listing the descriptors the command would inherit: %w", err)
	}
	for _, e := range entries {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > 2 {
			unix.CloseOnExec(fd)
		}
	}
	return nil
}

func withoutSpecFD(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, specFDEnv+"=") && !strings.HasPrefix(kv, parentFDEnv+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// applyPlan builds the command's view of the filesystem: with `files: own` the
// user's directories without what is not the command's (View.build); then the
// hidden paths (they rebuild directories, which would drop a mount made inside
// them earlier), then the read-only paths, the carve-outs inside them and the
// directories above them all (keepInPlace), the shallowest first, then the
// private overlays, and last the private /tmp and /var/tmp (privateTmp), which
// cover whatever the steps before did there.
func applyPlan(p *Plan, runDir, cwd, tmpRoot string) error {
	mounts, err := readMounts()
	if err != nil {
		return err
	}
	if p.View != nil {
		if err := p.View.build(runDir, mounts); err != nil {
			return err
		}
		if mounts, err = readMounts(); err != nil {
			return err
		}
	}
	masked, empty, err := hideAndSeal(p, mounts)
	if err != nil {
		return err
	}

	type op struct {
		path  string
		apply func(string) error
	}
	ro := readOnlyPaths(p.ReadOnly, mounts)
	fixed := append(append([]string(nil), ro...), masked...)
	for _, o := range p.Overlay {
		path := canonical(o.Path)
		fixed = append(append(fixed, path), overlayAliases(path, mounts)...)
	}
	// The directories to keep in place come first at each depth: one that is
	// also a carve-out is bound again, writable.
	var ops []op
	for _, d := range parentsOf(fixed) {
		ops = append(ops, op{d, keepInPlace})
	}
	for _, r := range ro {
		ops = append(ops, op{r, makeReadOnly})
	}
	for _, w := range p.Writable {
		ops = append(ops, op{canonical(w), makeWritable})
	}
	sort.SliceStable(ops, func(i, j int) bool { return depthOf(ops[i].path) < depthOf(ops[j].path) })
	for _, o := range ops {
		if err := o.apply(o.path); err != nil {
			return err
		}
	}

	overlaid, err := applyOverlays(*p, runDir, masked, mounts)
	if err != nil {
		return err
	}
	for _, d := range empty {
		if err := mountEmpty(d, overlaid); err != nil {
			return err
		}
	}
	if runDir == "" {
		return nil
	}
	return privateTmp(runDir, cwd, tmpRoot, mounts)
}

// mountEmpty puts an empty directory of the command's own at d. Where the host
// has none, the directory to mount it on is made in a private layer, never on
// the host: the overlay on the directory above d, or, where that has none (the
// disk's other mounts, a kernel without overlays), that directory rebuilt.
func mountEmpty(d string, overlaid []string) error {
	parent := filepath.Dir(d)
	if fi, err := os.Stat(parent); err != nil || !fi.IsDir() {
		return nil
	}
	if !slices.Contains(overlaid, parent) {
		if err := rebuildWithout(parent, []string{filepath.Base(d)}); err != nil {
			return err
		}
	}
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("making the command's own %s: %w", d, err)
	}
	if err := unix.Mount("tmpfs", d, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=32m,mode=0700"); err != nil {
		return fmt.Errorf("covering %s: %w", d, err)
	}
	return nil
}

// parentsOf is every directory above each of paths that exists, "/" excepted.
func parentsOf(paths []string) []string {
	var out []string
	for _, p := range paths {
		p = canonicalDir(p)
		if _, err := os.Lstat(p); err != nil {
			continue
		}
		for d := filepath.Dir(p); d != "/"; d = filepath.Dir(d) {
			out = append(out, d)
		}
	}
	return dedupe(out)
}

// keepInPlace binds dir onto itself: the kernel neither renames nor removes a
// mount point, so what the sandbox built below dir stays at its path. A
// directory whose parent the command cannot change needs nothing, nor does a
// mount point. The price is that a rename or a hard link between dir and what
// is outside it fails with EXDEV.
func keepInPlace(dir string) error {
	parent := filepath.Dir(dir)
	if err := unix.Access(parent, unix.W_OK); err != nil {
		// Its owner can make it writable first, except on a read-only mount.
		var st unix.Stat_t
		if errors.Is(err, unix.EROFS) || unix.Stat(parent, &st) != nil || int(st.Uid) != os.Getuid() {
			return nil
		}
	}
	// A kernel before 5.8 does not say whether dir is a mount point: bound
	// once more, which changes nothing.
	var st unix.Statx_t
	if err := unix.Statx(unix.AT_FDCWD, dir, unix.AT_SYMLINK_NOFOLLOW, 0, &st); err == nil && st.Attributes&unix.STATX_ATTR_MOUNT_ROOT != 0 {
		return nil
	}
	if err := unix.Mount(dir, dir, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("keeping %s in place: %w", dir, err)
	}
	return nil
}

// applyOverlays mounts the private overlays, the shallowest first; one inside
// another is private already and is skipped. Under each, the Passthrough
// directories are bound back as they are, from descriptors taken before the
// overlay covers them. Every other path the overlaid directory has (the disk
// mounted again at /mnt/workspace-disk) is made read-only, or a write there
// would reach the shared directory after all.
//
// An overlay ignores the mounts inside its lower directory, so it would show
// again what the sandbox hid in there (masked: the directories rebuilt without
// an entry, the sockets covered): such a directory is made read-only instead,
// with the Passthrough ones writable inside it. It returns the directories that
// did get an overlay.
func applyOverlays(p Plan, runDir string, masked []string, mounts []mountInfo) (overlaid []string, err error) {
	type entry struct {
		index int
		path  string
	}
	var entries []entry
	for i, o := range p.Overlay {
		entries = append(entries, entry{i, canonical(o.Path)})
	}
	sort.SliceStable(entries, func(a, b int) bool { return depthOf(entries[a].path) < depthOf(entries[b].path) })
	var done []string
	for _, e := range entries {
		path := e.path
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			continue
		}
		if under(path, done...) && !p.Overlay[e.index].Records {
			continue
		}
		done = append(done, path)
		var pass []string
		for _, w := range p.Passthrough {
			if p.Overlay[e.index].Records {
				break // records stay private after restoring an ancestor's passthroughs
			}
			if w = canonical(w); w != path && under(w, path) && !under(w, pass...) {
				pass = append(pass, w)
			}
		}
		readOnly := func(cause error) error {
			// Read-only is the safe half of private: the command cannot plant
			// anything there, it only cannot add to it either.
			if err := makeReadOnly(path); err != nil {
				if cause != nil {
					return fmt.Errorf("overlaying %s: %v; and making it read-only: %w", path, cause, err)
				}
				return err
			}
			for _, w := range pass {
				if _, err := os.Lstat(w); err != nil {
					return &passthroughError{path: w, err: err}
				}
				if err := makeWritable(w); err != nil {
					return err
				}
			}
			return nil
		}
		// The directory's other paths first, before its overlay exists: each
		// gets a read-only bind mount of its own in this namespace, which
		// changes that one mount's flag and nothing else (not the filesystem,
		// not the overlay's lower or upper layer, not any mount outside the
		// namespace). overlayAliases never names path itself.
		for _, alias := range overlayAliases(path, mounts) {
			if err := makeReadOnly(alias); err != nil {
				return nil, err
			}
		}
		hidesSomething := false
		for _, m := range masked {
			if under(m, path) {
				hidesSomething = true
			}
		}
		if runDir == "" || hidesSomething {
			if err := readOnly(nil); err != nil {
				return nil, err
			}
		} else if err := overlayWithPassthrough(path, filepath.Join(runDir, "o"+strconv.Itoa(e.index)), pass); err != nil {
			var pe *passthroughError
			if errors.As(err, &pe) {
				return nil, err
			}
			if err := readOnly(err); err != nil {
				return nil, err
			}
		} else {
			overlaid = append(overlaid, path)
		}
	}
	return overlaid, nil
}

// passthroughError is a directory the plan keeps real that the sandbox could
// not reach: the command is refused rather than run with it private.
type passthroughError struct {
	path string
	err  error
}

func (e *passthroughError) Error() string {
	return fmt.Sprintf("keeping %s real for the command: %v", e.path, e.err)
}

func (e *passthroughError) Unwrap() error { return e.err }

// overlayAliases are the other paths the directory path has through other
// mounts of its filesystem (aliasPaths), less any that is path itself or holds
// or lies inside it: a mount listed twice at path, or a mount of an enclosing
// directory, would otherwise make the overlay's own path, or its whole tree,
// read-only.
func overlayAliases(path string, mounts []mountInfo) []string {
	var out []string
	for _, a := range dedupe(aliasPaths([]string{path}, mounts)) {
		if under(a, path) || under(path, a) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// overlayWithPassthrough mounts the private overlay on dir and binds each of
// pass, real, back over it.
func overlayWithPassthrough(dir, work string, pass []string) error {
	var fds []int
	defer func() {
		for _, fd := range fds {
			_ = unix.Close(fd)
		}
	}()
	for _, w := range pass {
		// prepareOverlays made every one: one that cannot be opened now is
		// refused, never left private, which would discard what it declared.
		fd, err := unix.Open(w, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return &passthroughError{path: w, err: err}
		}
		fds = append(fds, fd)
	}
	if err := mountOverlay(dir, work); err != nil {
		return err
	}
	for i, w := range pass {
		if err := unix.Mount("/proc/self/fd/"+strconv.Itoa(fds[i]), w, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("keeping %s real inside the private %s: %w", w, dir, err)
		}
	}
	return nil
}

// noticeDeprecatedReadable writes DeprecatedReadableNotice for the paths that
// exist in the command's view on its stderr. Its stdout, which a step may
// parse, is untouched.
func noticeDeprecatedReadable(paths []string) {
	var existing []string
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			existing = append(existing, p)
		}
	}
	if msg := DeprecatedReadableNotice(existing); msg != "" {
		_, _ = os.Stderr.WriteString(msg)
	}
}

// reportDiscarded tells the command, on its stderr, what it wrote under each
// Notice overlay and lost when it exited. runDir is the run directory as the
// init still reaches it.
func reportDiscarded(p Plan, runDir string) {
	for i, o := range p.Overlay {
		if !o.Notice && !o.Tool {
			continue
		}
		upper := filepath.Join(runDir, "o"+strconv.Itoa(i), "u")
		n, first := 0, ""
		_ = filepath.WalkDir(upper, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if n == 0 {
				first, _ = filepath.Rel(upper, path)
			}
			n++
			return nil
		})
		if n == 0 {
			continue
		}
		if o.Tool {
			fmt.Fprintf(os.Stderr, "credsandbox: discarded %d file(s) this credentials-none command wrote under %s (%s, ...): "+
				"later commands run or build from that directory, so what a credentials-none command writes there is its own. Use credentials: inherit to keep it.\n",
				n, o.Path, filepath.Join(o.Path, first))
			continue
		}
		fmt.Fprintf(os.Stderr, "credsandbox: discarded %d file(s) this credentials-none command wrote under %s (%s, ...): "+
			"a credentials-none command's writes there are its own. A run node keeps a directory there by naming it in writable_checkouts.\n",
			n, o.Path, filepath.Join(o.Path, first))
	}
}

// reportDiscardedRecords names a record forge wrote in the command's own view
// (Overlay.Records). Lock files are not named: reading takes them too.
func reportDiscardedRecords(p Plan, runDir string) {
	for i, o := range p.Overlay {
		if !o.Records {
			continue
		}
		upper := filepath.Join(runDir, "o"+strconv.Itoa(i), "u")
		n, first := 0, ""
		_ = filepath.WalkDir(upper, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || d.Name() == "lock" || strings.HasSuffix(d.Name(), ".lock") {
				return nil
			}
			if n == 0 {
				first, _ = filepath.Rel(upper, path)
			}
			n++
			return nil
		})
		if n > 0 {
			fmt.Fprintf(os.Stderr, "credsandbox: discarded %d file(s) this credentials-none command wrote under %s (%s, ...): "+
				"only a command with credentials changes forge's records there. Use credentials: inherit to keep them.\n",
				n, o.Path, filepath.Join(o.Path, first))
		}
	}
}

// mountOverlay mounts an overlay on dir whose lower layer is dir itself and
// whose upper layer is under work, so the command reads what dir holds and
// what it writes there lands in work.
func mountOverlay(dir, work string) error {
	if strings.ContainsAny(dir+work, ",:\\") {
		return fmt.Errorf("%s: a path an overlay option cannot name", dir)
	}
	upper, wd := filepath.Join(work, "u"), filepath.Join(work, "w")
	for _, d := range []string{upper, wd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	opts := "lowerdir=" + dir + ",upperdir=" + upper + ",workdir=" + wd + ",userxattr"
	// volatile: what the command writes here is discarded when it exits, so
	// nothing is gained by syncing it. Without it, tearing the namespace down
	// unmounts each overlay with a syncfs of the whole UPPER filesystem —
	// every dirty page every other process on that disk has written — and the
	// command's init sits in D state until it finishes. On a busy build
	// machine that took longer than the command's timeout, so a command that
	// had finished came back exit 124 (TL-21). A kernel without volatile
	// (before 5.10) refuses the unknown option with EINVAL, and only that
	// falls back to the plain mount, on a work directory of its own, since a
	// refused volatile mount may have left the marker a plain mount refuses
	// (work/incompat/volatile). Any other failure is returned as it is: a
	// plain mount in its place would bring the syncfs teardown back on the
	// very hosts this is for, and hide why the volatile mount failed.
	verr := unix.Mount("overlay", dir, "overlay", 0, opts+",volatile")
	if verr == nil {
		return nil
	}
	if !errors.Is(verr, unix.EINVAL) {
		return fmt.Errorf("volatile overlay on %s: %w", dir, verr)
	}
	plainWD := filepath.Join(work, "wp")
	if err := os.MkdirAll(plainWD, 0o700); err != nil {
		return err
	}
	opts = "lowerdir=" + dir + ",upperdir=" + upper + ",workdir=" + plainWD + ",userxattr"
	if err := unix.Mount("overlay", dir, "overlay", 0, opts); err != nil {
		return fmt.Errorf("overlay on %s (plain, after volatile was refused: %v): %w", dir, verr, err)
	}
	return nil
}

// probeOverlay tries one overlay mount in dir and a write through it.
func probeOverlay(dir string) error {
	l, m := filepath.Join(dir, "l"), filepath.Join(dir, "m")
	for _, d := range []string{l, m} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(l, "f"), []byte("x"), 0o600); err != nil {
		return err
	}
	if err := unix.Mount(l, m, "", unix.MS_BIND, ""); err != nil {
		return err
	}
	if err := mountOverlay(m, filepath.Join(dir, "x")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(m, "f"), []byte("y"), 0o600); err != nil {
		return fmt.Errorf("writing through an overlay: %w", err)
	}
	if b, err := os.ReadFile(filepath.Join(l, "f")); err != nil || string(b) != "x" {
		return errors.New("a write through the overlay reached its lower layer")
	}
	return nil
}

// hideAndSeal makes Hide's paths absent and rebuilds the directory above each
// absent Seal path. It returns what it masked: the directories it rebuilt and
// the paths it covered. empty are Empty's paths, under every spelling, that it
// left to the caller (mountEmpty), which mounts them once the overlays are on.
// It adds to EngineConflicts the sockets another mount shows inside Outputs.
func hideAndSeal(p *Plan, mounts []mountInfo) (masked, empty []string, err error) {
	isEmpty := map[string]bool{}
	for _, d := range p.Empty {
		d = canonical(d)
		for _, s := range append(aliasPaths([]string{d}, mounts), d) {
			if fi, err := os.Lstat(s); err != nil || fi.IsDir() {
				isEmpty[s] = true
				empty = append(empty, s)
			}
		}
	}
	empty = dedupe(empty)

	var runtime []string
	if p.Runtime != "" {
		d := canonicalDir(p.Runtime)
		runtime = dedupe(append([]string{d}, aliasPaths([]string{d}, mounts)...))
	}
	for _, d := range runtime {
		for _, rel := range []string{"", "systemd"} {
			dir := filepath.Join(d, rel)
			if err := rebuildKeeping(dir, func(e os.DirEntry) bool {
				return keepsRuntime(filepath.Join(rel, e.Name()), e.Type()&os.ModeSymlink != 0)
			}); err != nil {
				return nil, nil, err
			}
			masked = append(masked, dir)
		}
	}

	// Every spelling the same thing has: its real path, and its path through
	// every other mount of the same filesystem. The workspace disk is mounted at
	// /home/workspace and again at /mnt/workspace-disk, so a file hidden under
	// one is otherwise one `cat` away under the other.
	// An engine's socket is looked for as socketPaths does, and one left to
	// Hide (EngineConflicts) is covered in place, whatever is there now.
	isSocket := map[string]bool{}
	for _, s := range append(append([]string(nil), p.Sockets...), p.EngineConflicts...) {
		isSocket[canonical(s)] = true
	}
	inPlace := map[string]bool{}
	var targets []string
	for _, h := range p.Hide {
		h = canonical(h)
		if !isSocket[h] {
			targets = append(append(targets, h), aliasPaths([]string{h}, mounts)...)
			continue
		}
		for _, s := range socketPaths([]string{h}, mounts) {
			targets, inPlace[s] = append(targets, s), true
		}
	}
	targets = dedupe(targets)

	rebuild := map[string][]string{}
	var cover []string
	// Sockets, whether they are there or not. One directly in Runtime or in a
	// scratch directory is out of view already (above, and privateTmp).
	engine, engineDir := map[string]bool{}, map[string]bool{}
	for _, s := range socketPaths(p.Sockets, mounts) {
		d := nearestDir(s)
		if d == "/" || scratchDirs[d] || slices.Contains(runtime, d) {
			continue
		}
		if under(d, p.Outputs...) {
			// Another mount shows the socket's directory where what the
			// command creates must persist: as a conflict (engineConflict).
			engine[s] = true
			p.EngineConflicts = append(p.EngineConflicts, s)
			if fi, err := os.Lstat(s); err == nil && !isNullDevice(fi) {
				cover = append(cover, s)
			}
			continue
		}
		engine[s], engineDir[d] = true, true
		if _, ok := rebuild[d]; !ok {
			rebuild[d] = nil
		}
		if d == filepath.Dir(s) {
			rebuild[d] = append(rebuild[d], filepath.Base(s))
		}
	}
	for _, t := range targets {
		if isEmpty[t] || engine[t] {
			continue
		}
		fi, err := os.Lstat(t)
		if err != nil {
			continue // nothing there to hide
		}
		parent := filepath.Dir(t)
		if isNullDevice(fi) {
			continue // covered already, by an enclosing sandbox or the host: it hides nothing
		}
		if fi.Mode()&os.ModeSocket != 0 || inPlace[t] || scratchDirs[parent] {
			cover = append(cover, t)
			continue
		}
		rebuild[parent] = append(rebuild[parent], filepath.Base(t))
	}
	var sealed []string
	for _, s := range p.Seal {
		sealed = append(sealed, canonical(s))
	}
	for _, s := range dedupe(append(sealed, aliasPaths(sealed, mounts)...)) {
		if _, err := os.Lstat(s); err == nil {
			continue // it exists: ReadOnly freezes it
		}
		d := filepath.Dir(s)
		for d != "/" {
			if _, err := os.Lstat(d); err == nil {
				break
			}
			d = filepath.Dir(d)
		}
		// Never "/" or a top-level directory but the home, and never a shared
		// scratch directory (sealable). prepareOverlays refused a plan with
		// one the daemon's user could write (checkSeals).
		if !sealable(d) {
			continue
		}
		if _, ok := rebuild[d]; !ok {
			rebuild[d] = nil
		}
	}
	// A directory holding a link to a trusted path is rebuilt whole: the link
	// is recreated in the tmpfs, so replacing it changes nothing outside the
	// command, and its target is made read-only below.
	for _, d := range dedupe(append(append([]string(nil), p.LinkParents...), aliasPaths(p.LinkParents, mounts)...)) {
		if !sealable(d) {
			continue // checkLinkParents refused one the command could write
		}
		if _, ok := rebuild[d]; !ok {
			rebuild[d] = nil
		}
	}

	// Shallowest first: a directory rebuilt inside one that was already rebuilt
	// is rebuilt from the bind mounts the outer rebuild made.
	parents := make([]string, 0, len(rebuild))
	for d := range rebuild {
		parents = append(parents, d)
	}
	sort.Slice(parents, func(i, j int) bool { return len(parents[i]) < len(parents[j]) })
	for _, d := range parents {
		err := rebuildWithout(d, rebuild[d])
		if engineDir[d] && errors.Is(err, os.ErrPermission) {
			// The command may not list it (0711), so nothing beside the
			// socket can be carried over: empty.
			err = unix.Mount("tmpfs", d, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=32m,mode=0755")
		}
		if err != nil {
			return nil, nil, err
		}
	}
	for _, c := range cover {
		var err error
		if fi, lerr := os.Lstat(c); lerr == nil && fi.IsDir() {
			// A directory (GH_CONFIG_DIR in /tmp) is covered by an empty,
			// read-only tmpfs: the null device cannot be mounted on one.
			err = unix.Mount("tmpfs", c, "tmpfs", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "size=4k,mode=000")
		} else {
			err = unix.Mount("/dev/null", c, "", unix.MS_BIND, "")
		}
		if err != nil {
			// Gone, or the null device by now (a host without the socket, or
			// one that covered it itself): there is nothing to hide. Anything
			// else still there is refused.
			if fi, lerr := os.Lstat(c); errors.Is(lerr, os.ErrNotExist) || (lerr == nil && isNullDevice(fi)) {
				continue
			}
			return nil, nil, fmt.Errorf("covering %s: %w", c, err)
		}
	}
	return append(append(masked, parents...), cover...), empty, nil
}

// socketPaths are sockets under every path they can appear at: their names in
// every view of their directory, there or not, and every place the socket
// itself is mounted at. Only a socket counts there: a sandbox around this one
// may have put something else over it, and that thing's other places (such as
// /dev/null) are not the socket's.
func socketPaths(sockets []string, mounts []mountInfo) []string {
	var out []string
	for _, s := range sockets {
		dir, name := canonicalDir(filepath.Dir(s)), filepath.Base(s)
		s = filepath.Join(dir, name)
		out = append(out, s)
		for _, d := range aliasPaths([]string{dir}, mounts) {
			out = append(out, filepath.Join(d, name))
		}
		for _, a := range aliasPaths([]string{s}, mounts) {
			if fi, err := os.Lstat(a); err == nil && fi.Mode()&os.ModeSocket != 0 {
				out = append(out, a)
			}
		}
	}
	return dedupe(out)
}

// isNullDevice reports whether fi is the null device: something already put
// over a path to hide it.
func isNullDevice(fi os.FileInfo) bool {
	if fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	null, err := os.Stat("/dev/null")
	if !ok || err != nil {
		return false
	}
	nst, ok := null.Sys().(*syscall.Stat_t)
	return ok && st.Rdev == nst.Rdev
}

// canonical resolves the symlinks in path's directory (a hidden file named
// through /var/run is /run's), but not path itself: a link that is the thing to
// hide is hidden, not what it points at.
func canonical(path string) string {
	path = filepath.Clean(path)
	dir, base := filepath.Split(path)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(real, base)
	}
	return path
}

// readOnlyPaths is every path the read-only entries must be made read-only
// through: each entry as named (canonical), what it resolves to when it is a
// link, and the paths both have through other mounts of their filesystem.
// makeReadOnly follows a link to its target, so the target is what a write
// reaches: its aliases are computed from its own path, not the link's (a
// ~/.config/git/config linked to /srv/git.conf is also
// /mnt/workspace-disk/srv/git.conf when /srv is a mount of that disk). The
// link's own spelling and its aliases stay, as before; its directory is
// rebuilt as a LinkParent (hideAndSeal).
func readOnlyPaths(readOnly []string, mounts []mountInfo) []string {
	var ro []string
	for _, r := range readOnly {
		c := canonical(r)
		ro = append(ro, c)
		if real, err := filepath.EvalSymlinks(c); err == nil && real != c {
			ro = append(ro, real)
		}
	}
	return dedupe(append(ro, aliasPaths(ro, mounts)...))
}

// rebuildWithout replaces directory dir with a tmpfs holding a bind mount of
// every entry of the original except names. The entries are absent, not covered,
// so a file the daemon replaces by rename later does not appear through a mount
// that still pointed at the old one.
func rebuildWithout(dir string, names []string) error {
	return rebuildKeeping(dir, func(e os.DirEntry) bool { return !slices.Contains(names, e.Name()) })
}

// rebuildKeeping is rebuildWithout for the entries keep refuses.
func rebuildKeeping(dir string, keep func(os.DirEntry) bool) error {
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return nil
	}
	// Opened before the cover goes on: /proc/self/fd/N keeps naming the original
	// directory after dir shows the tmpfs.
	src, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	defer func() { _ = unix.Close(src) }()
	orig := "/proc/self/fd/" + strconv.Itoa(src)

	entries, err := os.ReadDir(orig)
	if err != nil {
		return fmt.Errorf("listing %s: %w", dir, err)
	}
	if err := unix.Mount("tmpfs", dir, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "size=32m,mode=0755"); err != nil {
		return fmt.Errorf("masking %s: %w", dir, err)
	}
	for _, e := range entries {
		if !keep(e) {
			continue
		}
		from := filepath.Join(orig, e.Name())
		to := filepath.Join(dir, e.Name())
		info, err := os.Lstat(from)
		if err != nil {
			continue
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(from)
			if err != nil {
				continue
			}
			if err := os.Symlink(target, to); err != nil {
				return fmt.Errorf("recreating link %s: %w", to, err)
			}
		case info.IsDir():
			if err := os.Mkdir(to, 0o755); err != nil {
				return fmt.Errorf("recreating %s: %w", to, err)
			}
			if err := unix.Mount(from, to, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
				return fmt.Errorf("binding %s: %w", to, err)
			}
		default:
			f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return fmt.Errorf("recreating %s: %w", to, err)
			}
			_ = f.Close()
			if err := unix.Mount(from, to, "", unix.MS_BIND, ""); err != nil {
				if !errors.Is(err, unix.ENOENT) || !deleted(from) {
					return fmt.Errorf("binding %s: %w", to, err)
				}
				// Deleted since it was listed; or this sandbox runs inside
				// another one (a PR check's tests do) whose bind still holds a
				// file the host has replaced by rename, and the kernel binds
				// no deleted file. The command goes without the entry.
				if err := os.Remove(to); err != nil {
					return fmt.Errorf("leaving out %s: %w", to, err)
				}
			}
		}
	}
	return nil
}

// deleted reports whether the file at path is gone: nothing is there, or only a
// mount still holds it and it has no name left on its filesystem, which a stat
// of it does not fail on.
func deleted(path string) bool {
	var st unix.Stat_t
	err := unix.Lstat(path, &st)
	return errors.Is(err, unix.ENOENT) || (err == nil && st.Nlink == 0)
}

// makeReadOnly remounts path read-only, keeping the flags its mount already has
// (the kernel refuses to loosen a flag a user namespace inherited). A path that
// does not exist is skipped.
func makeReadOnly(path string) error {
	if _, err := os.Lstat(path); err != nil {
		return nil
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	if err := unix.Mount(path, path, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("binding %s read-only: %w", path, err)
	}
	mounts, err := readMounts()
	if err != nil {
		return err
	}
	// Every mount at or below path, not only the top one: a directory the
	// sandbox rebuilt to hide an entry (~/.config/forge without its
	// credentials file) is a tmpfs holding a bind mount per entry, and a bind
	// is read-only only when it is remounted so itself. The last entry for a
	// mount point is the one on top, which the remount reaches. Not a covered
	// one: no path reaches it (uncovered).
	options := map[string]string{}
	var points []string
	for _, m := range uncovered(mounts) {
		if !under(m.mountPoint, path) {
			continue
		}
		if _, seen := options[m.mountPoint]; !seen {
			points = append(points, m.mountPoint)
		}
		options[m.mountPoint] = m.options
	}
	if len(points) == 0 {
		points, options[path] = []string{path}, ""
	}
	for _, mp := range points {
		flags := uintptr(unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY) | mountFlags(options[mp])
		if err := unix.Mount("", mp, "", flags, ""); err != nil {
			return fmt.Errorf("remounting %s read-only: %w", mp, err)
		}
	}
	return nil
}

func mountFlags(options string) uintptr {
	var f uintptr
	for _, o := range strings.Split(options, ",") {
		switch o {
		case "nosuid":
			f |= unix.MS_NOSUID
		case "nodev":
			f |= unix.MS_NODEV
		case "noexec":
			f |= unix.MS_NOEXEC
		case "noatime":
			f |= unix.MS_NOATIME
		case "nodiratime":
			f |= unix.MS_NODIRATIME
		case "relatime":
			f |= unix.MS_RELATIME
		}
	}
	return f
}

type mountInfo struct {
	id, parent string // the mount's ID and the ID of the mount it is mounted on
	devMajMin  string
	root       string
	mountPoint string
	options    string
}

// readMounts is the namespace's mount table, in mount order.
func readMounts() ([]mountInfo, error) {
	raw, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, fmt.Errorf("reading the mount table: %w", err)
	}
	return parseMounts(string(raw)), nil
}

func parseMounts(raw string) []mountInfo {
	var out []mountInfo
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		out = append(out, mountInfo{
			id:         f[0],
			parent:     f[1],
			devMajMin:  f[2],
			root:       unescapeMount(f[3]),
			mountPoint: unescapeMount(f[4]),
			options:    f[5],
		})
	}
	return out
}

// uncovered is mounts, in order, less the ones the table proves covered: a
// later mount took over a directory above the mount point, or above one of the
// mounts it is inside, on the mount that directory is on. A path lookup turns
// off there, so the covered mount stays in the table while its mount point
// names whatever the covering mount has, and remounting that path fails or
// reaches something else. A sandbox started inside another sees them where the
// outer one put an overlay over directories it had already mounted in.
//
// Another mount on the very same point covers nothing here: the one path names
// both and reaches the top one. Nor does a mount on "/": lookups start below it.
func uncovered(mounts []mountInfo) []mountInfo {
	byID := make(map[string]mountInfo, len(mounts))
	on := make(map[[2]string]bool, len(mounts)) // parent ID and mount point
	for _, m := range mounts {
		byID[m.id] = m
		on[[2]string{m.parent, m.mountPoint}] = true
	}
	covered := func(m mountInfo) bool {
		// m, then each mount it is inside; the bound is for a table that
		// names a mount its own ancestor.
		for range mounts {
			for d := filepath.Dir(m.mountPoint); d != "/" && d != "."; d = filepath.Dir(d) {
				if on[[2]string{m.parent, d}] {
					return true
				}
			}
			parent, listed := byID[m.parent]
			if !listed {
				return false
			}
			m = parent
		}
		return false
	}
	var out []mountInfo
	for _, m := range mounts {
		if !covered(m) {
			out = append(out, m)
		}
	}
	return out
}

// unescapeMount undoes mountinfo's \040-style octal escapes.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// aliasPaths returns, for each path, the other paths the same file or directory
// has through other mounts of the same filesystem: a path under mount M (root R)
// is at offset (path - M.mountPoint) from R inside the filesystem, which every
// other mount M2 of the device shows at M2.mountPoint + (offset - M2.root) when
// M2's root contains it.
func aliasPaths(paths []string, mounts []mountInfo) []string {
	var out []string
	for _, p := range paths {
		m, ok := owningMount(p, mounts)
		if !ok {
			continue
		}
		inFS := filepath.Join(m.root, strings.TrimPrefix(p, strings.TrimSuffix(m.mountPoint, "/")))
		for _, o := range mounts {
			if o.devMajMin != m.devMajMin || o == m {
				continue
			}
			rootPrefix := strings.TrimSuffix(o.root, "/")
			if inFS != o.root && !strings.HasPrefix(inFS, rootPrefix+"/") {
				continue
			}
			out = append(out, filepath.Join(o.mountPoint, strings.TrimPrefix(inFS, rootPrefix)))
		}
	}
	return out
}

// owningMount is the topmost mount with the longest mount point that contains p.
func owningMount(p string, mounts []mountInfo) (mountInfo, bool) {
	var best mountInfo
	found := false
	for _, m := range mounts {
		mp := strings.TrimSuffix(m.mountPoint, "/")
		if p != m.mountPoint && !strings.HasPrefix(p, mp+"/") {
			continue
		}
		if !found || len(m.mountPoint) >= len(best.mountPoint) {
			best, found = m, true
		}
	}
	return best, found
}

// dropPrivileges removes every capability and the ability to gain one, and makes
// the init unreadable through /proc and ptrace to the command it starts.
func dropPrivileges() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("making the init undumpable: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil {
		return fmt.Errorf("clearing ambient capabilities: %w", err)
	}
	for c := 0; c <= lastCap(); c++ {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(c), 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) {
			return fmt.Errorf("dropping capability %d from the bounding set: %w", c, err)
		}
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	if err := unix.Capset(&hdr, &data[0]); err != nil {
		return fmt.Errorf("clearing capabilities: %w", err)
	}
	return nil
}

func lastCap() int {
	raw, err := os.ReadFile("/proc/sys/kernel/cap_last_cap")
	if err != nil {
		return 63
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		return 63
	}
	return n
}

// reapUntil waits for children until pid exits, collecting every orphan the
// kernel reparents to the init, and returns the status the init exits with.
func reapUntil(pid int) int {
	for {
		var ws syscall.WaitStatus
		got, err := syscall.Wait4(-1, &ws, 0, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case err != nil:
			return 1
		case got == pid:
			if ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return ws.ExitStatus()
		}
	}
}
