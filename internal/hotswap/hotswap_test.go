// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package hotswap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// The test binary is every image of these tests: imageEnv names the part it
// plays, and TestMain runs that instead of the tests.
const imageEnv = "HOTSWAP_TEST_IMAGE"

func TestMain(m *testing.M) {
	switch os.Getenv(imageEnv) {
	case "first":
		firstImage()
	case "second":
		secondImage()
	case "inits":
		dieIf(Receive())
		Main(imageOf["inits"])
	case "inits-next":
		dieIf(Receive())
		imageOf["inits-next"]()
	default:
		os.Exit(m.Run())
	}
}

// imageOf are the images only some platforms have.
var imageOf = map[string]func(){}

const testDrain = 5 * time.Second

// buffer is a sink two streams and a test may share.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func startChild(cmd *exec.Cmd) (*Child, *buffer, *buffer, error) {
	pipes, err := Attach(cmd)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		pipes.Close()
		return nil, nil, nil, err
	}
	stdout, stderr := &buffer{}, &buffer{}
	return pipes.Watch(cmd, stdout, stderr, testDrain), stdout, stderr, nil
}

func sh(script string) *exec.Cmd { return exec.Command("bash", "-c", script) }

// counting never pauses, so an exec always lands in the middle of its output.
const countingLines = 60000

var counting = fmt.Sprintf(`for ((i=1; i<=%d; i++)); do echo "line $i"; done; echo done >&2; exit 7`, countingLines)

type report struct {
	Err      string
	SamePID  bool
	Version  int
	StateEnv string
	Leaked   []int
	Before   int
	Stdout   string
	Stderr   string
	Code     int
	Early    int // the exit code of the command that exited before the exec
	EarlyOut string
}

func dieIf(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "image:", err)
		os.Exit(2)
	}
}

type carried struct{ Stdout, Stderr string }

func firstImage() {
	running, out, errOut, err := startChild(sh(counting))
	dieIf(err)
	earlyCmd := sh(`echo early; read _; exit 5`)
	gate, err := earlyCmd.StdinPipe()
	dieIf(err)
	early, earlyOut, _, err := startChild(earlyCmd)
	dieIf(err)
	for !strings.Contains(out.String(), "line 100\n") {
		time.Sleep(time.Millisecond)
	}
	h := &Handoff{}
	add := func(id string, c *Child, stdout, stderr *buffer) {
		p, ok := c.Freeze()
		if !ok {
			dieIf(fmt.Errorf("%s was over", id))
		}
		p.Kind, p.ID = "test", id
		p.Meta, err = json.Marshal(carried{stdout.String(), stderr.String()})
		dieIf(err)
		h.Processes = append(h.Processes, p)
	}
	// Frozen while it runs, so its exit falls in the window.
	add("early", early, earlyOut, &buffer{})
	dieIf(gate.Close())
	dieIf(WaitExited(early.PID()))
	add("running", running, out, errOut)
	env := append(withoutEnv(os.Environ(), imageEnv), imageEnv+"=second", "HOTSWAP_TEST_PID="+strconv.Itoa(os.Getpid()))
	dieIf(Exec(os.Args[0], os.Args, env, h))
}

func secondImage() {
	h, err := Restore()
	r := report{SamePID: os.Getenv("HOTSWAP_TEST_PID") == strconv.Itoa(os.Getpid()), StateEnv: os.Getenv(StateEnv)}
	if err != nil || h == nil {
		dieIf(fmt.Errorf("restore: %v (handoff %v)", err, h))
	}
	r.Version = h.Version
	for _, p := range h.Processes {
		for _, f := range p.Files {
			fd, err := rawFD(f)
			dieIf(err)
			if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err != nil || flags&unix.FD_CLOEXEC == 0 {
				r.Leaked = append(r.Leaked, fd)
			}
		}
		var had carried
		dieIf(json.Unmarshal(p.Meta, &had))
		out, errOut := &buffer{}, &buffer{}
		_, _ = out.Write([]byte(had.Stdout))
		_, _ = errOut.Write([]byte(had.Stderr))
		c, err := AdoptChild(p, out, errOut, testDrain)
		dieIf(err)
		code := exitCode(c.Wait())
		if p.ID == "early" {
			r.Early, r.EarlyOut = code, out.String()
			continue
		}
		r.Before, r.Stdout, r.Stderr, r.Code = strings.Count(had.Stdout, "\n"), out.String(), errOut.String(), code
	}
	dieIf(json.NewEncoder(os.Stdout).Encode(r))
	os.Exit(0)
}

func exitCode(err error) int {
	var ee *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ee):
		return ee.ExitCode()
	}
	return -100
}

func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

// A command writing as fast as it can crosses a real exec: every byte once,
// in order, its own exit status, under the same pid. So does one that exits
// between the freeze and the exec.
func TestCommandsCrossAnExec(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), imageEnv+"=first")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, stderr.String())
	var r report
	require.NoError(t, json.Unmarshal(out, &r), string(out))

	assert.True(t, r.SamePID)
	assert.Equal(t, Version, r.Version)
	assert.Empty(t, r.StateEnv, "commands of the new image must not inherit it")
	assert.Empty(t, r.Leaked, "handed-over descriptors a command would inherit")
	assert.Less(t, r.Before, countingLines, "the exec was to land in the middle of the output")
	assert.True(t, numbered(countingLines) == r.Stdout, "output lost, repeated or reordered (%d lines, %d read before the exec)", strings.Count(r.Stdout, "\n"), r.Before)
	assert.Equal(t, "done\n", r.Stderr)
	assert.Equal(t, 7, r.Code)
	assert.Equal(t, 5, r.Early)
	assert.Equal(t, "early\n", r.EarlyOut)
}

// An exec that fails leaves everything with the caller, which takes the
// command back: nothing lost, the exit status its own.
func TestFailedExecIsTakenBack(t *testing.T) {
	c, out, errOut, err := startChild(sh(counting))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(out.String(), "line 100\n") }, 20*time.Second, time.Millisecond)
	p, ok := c.Freeze()
	require.True(t, ok)
	require.ErrorIs(t, c.Wait(), ErrFrozen)
	_, again := c.Freeze()
	require.False(t, again, "a handoff has one owner")

	require.ErrorIs(t, Exec("/nonexistent/reliant", []string{"reliant"}, nil, &Handoff{Processes: []Process{p}}), os.ErrNotExist)
	for name, f := range p.Files {
		fd, err := rawFD(f)
		require.NoError(t, err)
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		require.NoError(t, err)
		require.NotZero(t, flags&unix.FD_CLOEXEC, "%s would leak into a command", name)
	}

	require.Equal(t, 7, exitCode(c.Thaw(out, errOut).Wait()))
	require.True(t, numbered(countingLines) == out.String(), "output lost, repeated or reordered")
	require.Equal(t, "done\n", errOut.String())
}

// A command that is over is not handed over: this image has its result.
func TestFreezeAfterTheExit(t *testing.T) {
	c, out, _, err := startChild(sh(`echo hi; exit 3`))
	require.NoError(t, err)
	require.Equal(t, 3, exitCode(c.Wait()))
	_, ok := c.Freeze()
	require.False(t, ok)
	require.Equal(t, "hi\n", out.String())
}

// Output a command leaves open behind it is cut off after the drain, as
// exec.Cmd.WaitDelay does, and the command still succeeded.
func TestOutputHeldOpenByALeftoverIsCutOff(t *testing.T) {
	cmd := sh(`sleep 60 & echo hi`)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pipes, err := Attach(cmd)
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	out := &buffer{}
	c := pipes.Watch(cmd, out, &buffer{}, 50*time.Millisecond)
	require.ErrorIs(t, c.Wait(), exec.ErrWaitDelay)
	require.Equal(t, "hi\n", out.String())
}

// A pid that now belongs to another process is never taken over.
func TestAdoptRefusesAReusedPID(t *testing.T) {
	c, _, _, err := startChild(sh(`exec sleep 60`))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(c.PID(), syscall.SIGKILL) })
	p, ok := c.Freeze()
	require.True(t, ok)
	p.Start++
	_, err = AdoptChild(p, &buffer{}, &buffer{}, testDrain)
	require.ErrorContains(t, err, "another process now")
}

// A handoff of a version this image does not know is refused whole, and its
// descriptors are closed rather than leaked.
func TestRestoreRefusesAnUnknownVersion(t *testing.T) {
	r, w, err := os.Pipe()
	require.NoError(t, err)
	defer w.Close()
	// Duplicates, for Restore to own as an exec'd image would.
	dup := func(f *os.File) int {
		fd, err := rawFD(f)
		require.NoError(t, err)
		d, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 3)
		require.NoError(t, err)
		return d
	}
	handed := dup(r)
	require.NoError(t, r.Close())
	state, err := Stash([]byte(fmt.Sprintf(`{"version":%d,"fds":[%d],"processes":"a shape this image has never seen"}`, Version+1, handed)))
	require.NoError(t, err)
	defer state.Close()
	t.Setenv(StateEnv, strconv.Itoa(dup(state)))

	h, err := Restore()
	require.ErrorIs(t, err, ErrUnknownVersion)
	require.Nil(t, h)
	_, set := os.LookupEnv(StateEnv)
	require.False(t, set)
	_, err = w.Write([]byte("x"))
	require.ErrorIs(t, err, syscall.EPIPE, "the read end handed over is still open")
}
