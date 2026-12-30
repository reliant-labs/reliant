// Copyright (c) 2026 Reliant Labs
//go:build linux

package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/credsandbox/credsandboxtest"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/procledger"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// The test binary is every daemon image of these tests: imageEnv names the
// part it plays, and TestMain runs that instead of the tests.
const (
	imageEnv  = "TERMINAL_TEST_IMAGE"
	reportEnv = "TERMINAL_TEST_REPORT" // what one image tells the next
	revertEnv = "TERMINAL_TEST_REVERT"
	workEnv   = "TERMINAL_TEST_WORK"
)

const lastNumber = 30000

// report is what the images saw, passed along and printed by the last.
type report struct {
	PID, LastPID     int
	IDs              map[string]string // name: session id
	Counting         string            // every byte of the counting session
	ReadBefore       int
	Unsent           int // chunks the first image could not deliver
	Shell            string
	CountingExit     int
	EarlyOut         string
	EarlyExit        int
	Gone             string // a subscribe to the session that cannot be adopted
	OpenFDs, ChildFD []string
	ShellPIDs        map[string]int
	ZombieLeft       bool
}

// runImage plays the image this process was exec'd as, if any.
func runImage() {
	switch os.Getenv(imageEnv) {
	case "first":
		firstImage()
	case "middle":
		middleImage()
	case "last":
		lastImage()
	}
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "image:", err)
		os.Exit(2)
	}
}

func until(what string, cond func() bool) {
	for deadline := time.Now().Add(30 * time.Second); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			must(fmt.Errorf("never: %s", what))
		}
	}
}

func execNext(image string, r report, how func(string, []string, []string) error) {
	b, err := json.Marshal(r)
	must(err)
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, imageEnv+"=") && !strings.HasPrefix(kv, reportEnv+"=") {
			env = append(env, kv)
		}
	}
	must(how(os.Args[0], os.Args, append(env, imageEnv+"="+image, reportEnv+"="+string(b))))
}

// firstImage opens the sessions and swaps in the middle of their output.
func firstImage() {
	work := os.Getenv(workEnv)
	m := NewManager()
	hotswap.SetOwner(hotswap.KindTerminal, m)
	r := report{PID: os.Getpid(), IDs: map[string]string{}, ShellPIDs: map[string]int{}}
	open := func(name string, on *screen, line string) *Session {
		s, err := m.CreateSession(work, "")
		must(err)
		r.IDs[name], r.ShellPIDs[name] = s.ID, s.Process().Pid
		must(m.Write(s.ID, []byte("stty -echo; PS1=\n")))
		if on != nil {
			_, err = m.Subscribe(s.ID, on.send, on.over)
			must(err)
		}
		must(m.Write(s.ID, []byte(line+"\n")))
		return s
	}
	counting := newScreen()
	counting.refuse = 40 // so a chunk is waiting for the next subscriber
	open("counting", counting, fmt.Sprintf("i=0; while [ $i -lt %d ]; do i=$((i+1)); echo n$i; done; exit 7", lastNumber))
	shell := newScreen()
	open("shell", shell, "cd /; export KEPT=yes; echo ready-$((1+1))")
	full := newScreen()
	script := filepath.Join(work, "screen.sh")
	must(os.WriteFile(script, []byte(fullScreen), 0o600))
	open("screen", full, "stty rows 24 cols 80; sh "+script)
	page := filepath.Join(work, "page")
	must(os.WriteFile(page, []byte("top of the page\n"+strings.Repeat("a line\n", 200)), 0o600))
	pager := newScreen()
	if _, err := exec.LookPath("less"); err == nil {
		open("less", pager, "LESS= less "+page)
	}
	early := newScreen()
	open("early", early, "echo early-$((1+1)); read x < "+filepath.Join(work, "gate")+"; exit 5")

	until("the first output", func() bool {
		counting.mu.Lock()
		refused := counting.chunks >= counting.refuse
		counting.mu.Unlock()
		return refused && strings.Contains(shell.String(), "ready-2") && strings.Contains(full.String(), "size 24 80") &&
			strings.Contains(early.String(), "early-2") && (r.IDs["less"] == "" || strings.Contains(pager.String(), "top of the page"))
	})
	r.Counting, r.ReadBefore, r.Unsent = counting.String(), strings.Count(counting.String(), "\n"), counting.chunks-counting.refuse+1
	r.EarlyOut = early.String()
	how := hotswap.SwapExec
	// It exits after it was frozen and before the exec: the next image has
	// to collect its exit code.
	hotswap.SetOwner(hotswap.KindTerminal, ownerFunc(func(canTake bool) ([]hotswap.Process, func()) {
		procs, back := m.HandOff(canTake)
		must(os.WriteFile(filepath.Join(work, "gate"), []byte("\n"), 0o600))
		must(hotswap.WaitExited(r.ShellPIDs["early"]))
		return append(procs, spoiled(work)), back
	}))
	if os.Getenv(revertEnv) == "1" {
		execNext("middle", r, how)
	}
	execNext("last", r, how)
}

type ownerFunc func(bool) ([]hotswap.Process, func())

func (f ownerFunc) HandOff(canTake bool) ([]hotswap.Process, func()) { return f(canTake) }

// spoiled is a session whose description the next image cannot read.
func spoiled(work string) hotswap.Process {
	m := NewManager()
	s, err := m.CreateSession(work, "")
	must(err)
	if !s.freeze() {
		must(errors.New("the spoiled session was over"))
	}
	p, err := s.describe(context.Background())
	must(err)
	p.ID, p.Meta = "spoiled", json.RawMessage(`"from a release this one has never seen"`)
	return p
}

// middleImage is an updated binary that never gets as far as serving: it takes
// the sessions over and hands them back.
func middleImage() {
	must(hotswap.Receive())
	var r report
	must(json.Unmarshal([]byte(os.Getenv(reportEnv)), &r))
	m := NewManager()
	hotswap.SetOwner(hotswap.KindTerminal, m)
	m.AdoptInherited()
	execNext("last", r, hotswap.RevertExec)
}

// fullScreen is a script that redraws on SIGWINCH and nothing else.
var fullScreen = `trap 'echo size $(stty size)' WINCH; echo size $(stty size); ` + testcmd.Idle()

// lastImage takes the sessions over and uses them.
func lastImage() {
	must(hotswap.Receive())
	var r report
	must(json.Unmarshal([]byte(os.Getenv(reportEnv)), &r))
	r.LastPID = os.Getpid()
	m := NewManager()
	m.AdoptInherited()

	// What a command of this image inherits, and what this image holds.
	out, err := exec.Command("ls", "-l", "/proc/self/fd").Output()
	must(err)
	r.ChildFD = ptmx(string(out))
	fds, err := os.ReadDir("/proc/self/fd")
	must(err)
	for _, fd := range fds {
		if to, err := os.Readlink("/proc/self/fd/" + fd.Name()); err == nil && strings.Contains(to, "ptmx") {
			r.OpenFDs = append(r.OpenFDs, fd.Name())
		}
	}

	on := map[string]*screen{}
	sessions := map[string]*Session{}
	for name, id := range r.IDs {
		s, ok := m.GetSession(id)
		if !ok {
			must(fmt.Errorf("session %s is gone", name))
		}
		on[name], sessions[name] = newScreen(), s
		_, err := m.Subscribe(id, on[name].send, on[name].over)
		must(err)
	}
	_, err = m.Subscribe("spoiled", newScreen().send, newScreen().over)
	r.Gone = fmt.Sprint(err)

	sees := func(name, want string) {
		until(name+" prints "+want, func() bool { return strings.Contains(on[name].String(), want) })
	}
	shell := r.IDs["shell"]
	must(m.Write(shell, []byte("echo $KEPT $PWD pid-$$\n")))
	sees("shell", "yes / pid-"+strconv.Itoa(r.ShellPIDs["shell"]))
	must(m.Resize(shell, 101, 33))
	must(m.Write(shell, []byte("stty size\n")))
	sees("shell", "33 101")
	must(m.Write(shell, []byte("sleep 60; echo status-$?\n"))) // Ctrl-C ends the line
	// The sleep itself in the foreground: a foreground that is only not the
	// shell may be the stty before it, not yet given back, or the sleep's
	// process before it took the terminal, and a Ctrl-C then reaches no
	// sleep, which the shell goes on to wait 60s for.
	until("sleep runs", func() bool { return command(foreground(sessions["shell"])) == "sleep" })
	must(m.Write(shell, []byte{3}))
	until("the shell is back", func() bool { return foreground(sessions["shell"]) == r.ShellPIDs["shell"] })
	must(m.Write(shell, []byte("echo back-$((1+1))\n")))
	sees("shell", "back-2")
	r.Shell = on["shell"].String()

	// The nudge the server half sends after a resubscribe.
	must(m.Resize(r.IDs["screen"], 80, 23))
	sees("screen", "size 23 80")
	must(m.Resize(r.IDs["screen"], 80, 24))
	sees("screen", "size 24 80")
	if less := r.IDs["less"]; less != "" {
		must(m.Resize(less, 80, 23))
		must(m.Resize(less, 80, 24))
		sees("less", "top of the page")
	}

	must(<-on["counting"].ended)
	must(<-on["early"].ended)
	r.Counting += on["counting"].String()
	r.EarlyOut += on["early"].String()
	r.CountingExit, r.EarlyExit = sessions["counting"].ExitCode(), sessions["early"].ExitCode()

	m.Cleanup()
	for name, s := range sessions {
		<-s.over
		if syscall.Kill(r.ShellPIDs[name], 0) == nil {
			r.ZombieLeft = true
		}
	}
	must(json.NewEncoder(os.Stdout).Encode(r))
	os.Exit(0)
}

func ptmx(listing string) (lines []string) {
	for _, l := range strings.Split(listing, "\n") {
		if strings.Contains(l, "ptmx") {
			lines = append(lines, l)
		}
	}
	return lines
}

var stat = regexp.MustCompile(`^\d+ \(.*\) \S+ \d+ \d+ \d+ \d+ (-?\d+) `)

// foreground is the process group in the foreground of the session's terminal.
func foreground(s *Session) int {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", s.Process().Pid))
	if err != nil {
		return -1
	}
	m := stat.FindSubmatch(b)
	if m == nil {
		return -1
	}
	pgrp, _ := strconv.Atoi(string(m[1]))
	return pgrp
}

// command is the program process pid runs, or "" when it cannot be read. The
// leader of a foreground job's process group is the job's first process.
func command(pid int) string {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/comm", pid))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func runImages(t *testing.T, env ...string) report {
	t.Helper()
	work := t.TempDir()
	require.NoError(t, syscall.Mkfifo(filepath.Join(work, "gate"), 0o600))
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(append(os.Environ(), "SHELL=/bin/sh", imageEnv+"=first", workEnv+"="+work), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, stderr.String())
	var r report
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

func requireCrossed(t *testing.T, r report) {
	t.Helper()
	assert.Equal(t, r.PID, r.LastPID)
	assert.Equal(t, 1, r.Unsent, "a chunk was to be waiting at the exec")
	assert.Less(t, r.ReadBefore, lastNumber, "the exec was to land in the middle of the output")
	assert.True(t, strings.HasSuffix(r.Counting, numbers(1, lastNumber)),
		"output lost, repeated or reordered (%d lines, %d before the exec)", strings.Count(r.Counting, "\n"), r.ReadBefore)
	assert.Equal(t, 7, r.CountingExit)
	assert.Equal(t, 5, r.EarlyExit, "the shell that exited during the exec")
	assert.Equal(t, 1, strings.Count(r.EarlyOut, "early-2"))
	assert.Equal(t, "session not found: spoiled", r.Gone)
	assert.Len(t, r.OpenFDs, len(r.IDs), "PTY masters the last image holds")
	assert.Empty(t, r.ChildFD, "a command inherited a PTY's master")
	assert.False(t, r.ZombieLeft, "a shell was left behind")
	assert.NotContains(t, r.Shell, "status-", "Ctrl-C did not interrupt the line")
}

// Sessions cross a real exec: the same shells under the same ids, with no byte
// of output lost, repeated or reordered, their environment and directory,
// their size and signals, and their exit codes.
func TestSessionsCrossAnExec(t *testing.T) {
	requireCrossed(t, runImages(t))
}

// So they do when the updated binary hands them back to the previous one.
func TestSessionsComeBackAtARevert(t *testing.T) {
	requireCrossed(t, runImages(t, revertEnv+"=1"))
}

// After an exec that failed this image has its sessions still: one that was
// subscribed goes on, with nothing lost, and new ones may start again.
func TestSessionsAreTakenBackWhenTheExecFails(t *testing.T) {
	m, s := startSession(t)
	hotswap.SetOwner(hotswap.KindTerminal, m)
	t.Cleanup(func() { hotswap.SetOwner(hotswap.KindTerminal, NewManager()) })
	const last = 20000
	before := newScreen()
	subscribe(t, m, s, before)
	typeLine(t, m, s, fmt.Sprintf("stty -echo; PS1=; i=0; while [ $i -lt %d ]; do i=$((i+1)); echo n$i; done; exit 6", last))
	testkit.Eventually(t, "it counts", func() bool { return strings.Contains(before.String(), "n100\r\n") })

	require.ErrorIs(t, hotswap.SwapExec("/nonexistent/reliant", []string{"reliant"}, nil), os.ErrNotExist)

	after := newScreen()
	subscribe(t, m, s, after)
	require.NoError(t, testkit.Receive(t, "the end of the session", after.ended))
	require.Equal(t, 6, s.ExitCode())
	require.True(t, strings.HasSuffix(before.String()+after.String(), numbers(1, last)), "output lost, repeated or reordered")
	_, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
}

// A credentials-none session crosses too, and the next image accounts its
// sandbox's init again: unaccounted, it holds every worktree reclaim on the
// machine for as long as the terminal is open.
func TestACredentialsNoneSessionCrosses(t *testing.T) {
	testkit.Slow(t, "starts a shell in the credential sandbox")
	credsandboxtest.Require(t)
	first := NewManager()
	t.Cleanup(first.Cleanup)
	s, err := first.CreateSessionWith(t.TempDir(), "", SessionOptions{CredentialsNone: true})
	require.NoError(t, err)
	require.True(t, credsandbox.IsInit(s.sandboxed), "the shell is not sandboxed")
	require.True(t, s.SurvivesSelfUpdate())
	pid := s.Process().Pid
	accounted, ok := procledger.Lookup(pid)
	require.True(t, ok)

	// Twice: the second image hands it on as the first did.
	for range 2 {
		procs, _ := first.HandOff(true)
		require.Len(t, procs, 1)
		procledger.Forget(pid, accounted.Start) // the exec empties this process's memory
		hotswap.Return(procs)
		next := NewManager()
		t.Cleanup(next.Cleanup)
		next.AdoptInherited()
		s, ok = next.GetSession(s.ID)
		require.True(t, ok)
		require.True(t, s.SurvivesSelfUpdate())
		again, ok := procledger.Lookup(pid)
		require.True(t, ok, "the next image does not account the init")
		require.Equal(t, accounted, again)
		first = next
	}
	on := newScreen()
	subscribe(t, first, s, on)
	typeLine(t, first, s, "echo ppid-$PPID; exit 4")
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	require.Contains(t, on.String(), "ppid-1\r\n")
	require.Equal(t, 4, s.ExitCode())
	_, ok = procledger.Lookup(pid)
	require.False(t, ok, "the ledger still has the ended init")
}

// What the next image does not take is closed, as before.
func TestSessionsTheNextImageDoesNotTakeAreClosed(t *testing.T) {
	m, s := startSession(t)
	on := newScreen()
	subscribe(t, m, s, on)
	procs, takeBack := m.HandOff(false)
	require.Empty(t, procs)
	require.NoError(t, testkit.Receive(t, "the end of the session", on.ended))
	_, err := m.CreateSession(t.TempDir(), "")
	require.ErrorIs(t, err, ErrRestartingForUpdate)
	takeBack()
	_, err = m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
}

// A session whose start is stuck does not hold up a handoff. It is refused when
// it gets there after all.
func TestAStuckStartDoesNotHoldUpAHandOff(t *testing.T) {
	wait := startingWait
	startingWait = 50 * time.Millisecond
	t.Cleanup(func() { startingWait = wait })
	m, open := startSession(t)
	m.createMu.Lock() // a start that is stuck

	handed := make(chan func(), 1)
	go func() {
		procs, takeBack := m.HandOff(true)
		assert.Len(t, procs, 1)
		handed <- takeBack
	}()
	takeBack := testkit.Receive(t, "the handoff", handed)
	refused := make(chan error, 1)
	go func() {
		_, err := m.CreateSession(t.TempDir(), "")
		refused <- err
	}()
	m.createMu.Unlock()
	require.ErrorIs(t, testkit.Receive(t, "the late start", refused), ErrRestartingForUpdate)
	require.Equal(t, []*Session{open}, m.ListSessions())
	takeBack()
	_, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
}

// Nor does a reader whose stream does not take what it sends: its session is
// closed.
func TestAStuckReaderDoesNotHoldUpAHandOff(t *testing.T) {
	wait := readersWait
	readersWait = 200 * time.Millisecond
	t.Cleanup(func() { readersWait = wait })
	m, s := startSession(t)
	sending, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	_, err := m.Subscribe(s.ID, func([]byte) error {
		once.Do(func() { close(sending) })
		<-release
		return errors.New("the stream is gone")
	}, func(*Session, error) {})
	require.NoError(t, err)
	typeLine(t, m, s, "echo hello")
	testkit.Receive(t, "the reader to be sending", sending)

	handed := make(chan int, 1)
	go func() {
		procs, _ := m.HandOff(true)
		handed <- len(procs)
	}()
	require.Zero(t, testkit.Receive(t, "the handoff", handed))
	require.Empty(t, m.ListSessions())
}

// Nor does it cost the other sessions anything: their readers are stopped while
// it is waited for, and they are handed over though the time is up by then.
func TestAStuckReaderDoesNotCostTheOtherSessions(t *testing.T) {
	m, stuck := startSession(t)
	sending, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	_, err := m.Subscribe(stuck.ID, func([]byte) error {
		once.Do(func() { close(sending) })
		<-release
		return errors.New("the stream is gone")
	}, func(*Session, error) {})
	require.NoError(t, err)
	typeLine(t, m, stuck, "echo hello")
	testkit.Receive(t, "the reader to be sending", sending)
	var healthy []*Session
	for range 6 {
		s, err := m.CreateSession(t.TempDir(), "")
		require.NoError(t, err)
		subscribe(t, m, s, newScreen())
		healthy = append(healthy, s)
	}

	ctx, timeIsUp := context.WithCancel(context.Background())
	defer timeIsUp()
	type result struct {
		procs          []hotswap.Process
		frozen, failed []*Session
	}
	done := make(chan result, 1)
	go func() {
		var r result
		r.procs, r.frozen, r.failed = freezeAll(ctx, append([]*Session{stuck}, healthy...)) // the stuck one first
		done <- r
	}()
	for _, s := range healthy {
		s.mu.Lock()
		r := s.reader
		s.mu.Unlock()
		testkit.Receive(t, "a healthy session's reader to stop meanwhile", r.done)
	}
	timeIsUp()
	r := testkit.Receive(t, "the sessions to be frozen", done)
	require.Equal(t, []*Session{stuck}, r.failed)
	require.Equal(t, healthy, r.frozen)
	require.Len(t, r.procs, len(healthy))
	for _, s := range healthy {
		s.thaw() // for the cleanup
	}
}

// CloseUnclaimed closes exactly the sessions that crossed a swap and have had
// no subscriber since.
func TestCloseUnclaimed(t *testing.T) {
	m, back := startSession(t)
	gone, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
	_, takeBack := m.HandOff(true)
	takeBack()
	fresh, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)

	require.True(t, m.HasUnclaimed())
	subscribe(t, m, back, newScreen())() // seen once is enough: its stream may drop again
	m.CloseUnclaimed()
	require.False(t, m.HasUnclaimed())
	testkit.Receive(t, "the abandoned shell reaped", gone.over)
	for _, s := range []*Session{back, fresh} {
		_, open := m.GetSession(s.ID)
		require.True(t, open)
	}
}

// A reader that reaches the end of the output while the session is handed over
// leaves the exit code to the next image.
func TestAFrozenSessionIsNotReaped(t *testing.T) {
	m, s := startSession(t)
	_, takeBack := m.HandOff(true)
	require.NoError(t, s.Process().Kill())
	testkit.Receive(t, "the shell's exit", s.exited)
	require.False(t, m.finish(s))
	require.NoError(t, hotswap.WaitExited(s.Process().Pid), "the shell was reaped")
	takeBack()
	require.True(t, m.finish(s))
}

// No shell holds another terminal's master: it could read what is typed there,
// and the terminal would outlive its session.
func TestAShellInheritsNoMaster(t *testing.T) {
	m, _ := startSession(t)
	second, err := m.CreateSession(t.TempDir(), "")
	require.NoError(t, err)
	on := newScreen()
	subscribe(t, m, second, on)
	typeLine(t, m, second, "ls -l /proc/$$/fd; echo listed-$((1+1))")
	testkit.Eventually(t, "the listing", func() bool { return strings.Contains(on.String(), "listed-2") })
	require.Contains(t, on.String(), "/dev/pts/")
	require.Empty(t, ptmx(on.String()))
}

// A revert that starts while the previous image's sessions are not taken yet
// passes them on: they are not taken into an image that is going away.
func TestAdoptionWaitsForAHandoff(t *testing.T) {
	m := NewManager()
	_, takeBack := m.HandOff(true)
	adopted := make(chan struct{})
	go func() { m.AdoptInherited(); close(adopted) }()
	select {
	case <-adopted:
		t.Fatal("sessions were taken during a handoff")
	case <-time.After(100 * time.Millisecond):
	}
	takeBack()
	testkit.Receive(t, "the adoption after a failed exec", adopted)
}
