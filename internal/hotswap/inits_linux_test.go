// Copyright (c) 2026 Reliant Labs
//go:build linux

package hotswap

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/osutil"
)

// Real sandbox inits are internal/credsandbox's tests. Here an init is a
// command that ends as they do: on its parent-death signal, or when the
// liveness pipe hangs up.
func fakeInit() *exec.Cmd {
	alive, err := Liveness()
	dieIf(err)
	cmd := exec.Command("cat")
	cmd.Stdin = alive
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd
}

func init() {
	switch os.Getenv(imageEnv) {
	case "inits", "inits-next":
		runtime.LockOSThread()
	}
	imageOf["inits"], imageOf["inits-next"] = initsImage, initsNextImage
}

// oneInit owns one process, if it has one.
type oneInit struct {
	child *Child
	could []bool
	// then runs once the init is handed off.
	then func()
}

func (o *oneInit) HandOff(bool) ([]Process, func()) {
	if o.child == nil {
		return nil, nil
	}
	ok := CanHandOver(o.child.PID())
	o.could = append(o.could, ok)
	if !ok {
		return nil, nil
	}
	p, _ := o.child.Freeze()
	p.Kind, p.ID = KindBackground, "init"
	if o.then != nil {
		o.then()
	}
	return []Process{p}, func() { o.child = o.child.Thaw(&buffer{}, &buffer{}) }
}

type initsReport struct {
	Swapped bool
	Alive   map[string]bool
	Taken   int
}

// initsImage starts one init its owner hands over and one nobody does, and
// swaps; with HOTSWAP_TEST_STUCK the main thread is stuck in a start.
func initsImage() {
	owner := &oneInit{}
	SetOwner(KindBackground, owner)
	start := func() *Child {
		cmd := fakeInit()
		pipes, err := Attach(cmd)
		dieIf(err)
		dieIf(StartInit(cmd))
		return pipes.Watch(cmd, &buffer{}, &buffer{}, testDrain)
	}
	owner.child = start()
	stray := start()
	pids := fmt.Sprintf("%d %d", owner.child.PID(), stray.PID())
	stick := func() {
		startWait = 50 * time.Millisecond
		entered := make(chan struct{})
		go onStartThread(func() { close(entered); select {} })
		<-entered
	}
	switch os.Getenv("HOTSWAP_TEST_STUCK") {
	case "late":
		owner.then = stick
	case "early":
		stick()
		late := start()
		if CanHandOver(late.PID()) {
			dieIf(fmt.Errorf("an init started off the main thread is said to cross"))
		}
		pids += fmt.Sprintf(" %d", late.PID())
	}
	env := append(withoutEnv(os.Environ(), imageEnv), imageEnv+"=inits-next", "HOTSWAP_TEST_INITS="+pids)
	dieIf(SwapExec(os.Args[0], os.Args, env))
}

func initsNextImage() {
	r := initsReport{Swapped: Swapped(), Alive: map[string]bool{}}
	r.Taken = len(Take(KindBackground))
	var owned, stray, late int
	_, _ = fmt.Sscan(os.Getenv("HOTSWAP_TEST_INITS"), &owned, &stray, &late)
	running := func(pid int) bool {
		id, ok := osutil.IdentifyProcess(pid)
		return ok && !id.Exited
	}
	for name, pid := range map[string]int{"owned": owned, "stray": stray, "late": late} {
		if pid == 0 {
			continue
		}
		wantAlive := name == "owned" && os.Getenv("HOTSWAP_TEST_STUCK") == ""
		for deadline := time.Now().Add(10 * time.Second); !wantAlive && running(pid) && time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
		}
		r.Alive[name] = running(pid)
	}
	dieIf(json.NewEncoder(os.Stdout).Encode(r))
}

func runInits(t *testing.T, env ...string) initsReport {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), imageEnv+"=inits"), env...)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	require.NoError(t, err)
	var r initsReport
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

// An init its owner hands over lives on, and one nobody hands over is ended by
// the next image: neither of its own mechanisms fired at the exec.
func TestAnInitNobodyHandsOverIsEnded(t *testing.T) {
	r := runInits(t)
	require.True(t, r.Swapped)
	require.Equal(t, 1, r.Taken)
	require.Equal(t, map[string]bool{"owned": true, "stray": false}, r.Alive)
}

// A start that never returns does not hold the swap back: the exec is made
// without the main thread, and every init ends, as before inits could cross.
func TestAStuckStartDoesNotBlockTheSwap(t *testing.T) {
	r := runInits(t, "HOTSWAP_TEST_STUCK=early")
	require.True(t, r.Swapped)
	require.Zero(t, r.Taken)
	require.Equal(t, map[string]bool{"owned": false, "stray": false, "late": false}, r.Alive)
}

// Nor does one that gets stuck once the owners have handed over: the next
// image gets the init, ended.
func TestAStartStuckDuringTheHandOffDoesNotBlockTheSwap(t *testing.T) {
	r := runInits(t, "HOTSWAP_TEST_STUCK=late")
	require.True(t, r.Swapped)
	require.Equal(t, 1, r.Taken)
	require.Equal(t, map[string]bool{"owned": false, "stray": false}, r.Alive)
}

// A revert to a binary that does not say it keeps inits is given none.
func TestARevertToAnOlderBinaryHandsOverNoInit(t *testing.T) {
	for name, tc := range map[string]struct {
		kinds []string
		could bool
	}{
		"one that keeps them": {takes(), true},
		"one that does not":   {[]string{KindBackground}, false},
	} {
		t.Run(name, func(t *testing.T) {
			done := make(chan struct{})
			defer close(done)
			starter.running.Store(true)
			defer starter.running.Store(false)
			go func() {
				runtime.LockOSThread()
				for {
					select {
					case f := <-starter.work:
						f()
					case <-done:
						return
					}
				}
			}()
			cmd := fakeInit()
			pipes, err := Attach(cmd)
			require.NoError(t, err)
			require.NoError(t, StartInit(cmd))
			o := &oneInit{child: pipes.Watch(cmd, &buffer{}, &buffer{}, testDrain)}
			defer func() { _ = o.child.Process().Kill(); _ = o.child.Wait() }()
			require.True(t, CanHandOver(cmd.Process.Pid))

			inherited.version, inherited.kinds = Version, tc.kinds
			SetOwner(KindBackground, o)
			defer func() {
				inherited.version, inherited.kinds = 0, nil
				owners.byKind = nil
			}()
			require.ErrorIs(t, RevertExec("/nonexistent/reliant", []string{"reliant"}, nil), os.ErrNotExist)
			require.Equal(t, []bool{tc.could}, o.could)
			require.True(t, CanHandOver(cmd.Process.Pid), "the failed exec changed what can cross")
		})
	}
}

// A pid given to another command after its init was reaped says nothing about
// that command.
func TestCanHandOverIgnoresAReusedPID(t *testing.T) {
	inits.mu.Lock()
	inits.procs = map[int]initProc{os.Getpid(): {PID: os.Getpid(), Start: 1}}
	inits.mu.Unlock()
	t.Cleanup(func() { inits.procs = nil })
	require.True(t, CanHandOver(os.Getpid()), strconv.Itoa(os.Getpid()))
}

// A fork that never ends fails the exec instead of holding it back: this image
// runs on with everything it has.
func TestAStuckForkFailsTheExec(t *testing.T) {
	old := startWait
	startWait = 20 * time.Millisecond
	defer func() { startWait = old }()
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	require.ErrorContains(t, Exec("/nonexistent/reliant", []string{"reliant"}, nil, &Handoff{}), "stuck")
}
