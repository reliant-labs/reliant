// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/testcmd"
)

// The test binary stands in for a daemon that replaces its own image
// (runSwapImage): the test sends it one command a line, and it answers each
// with one line. Its inits are real ones, and so is every exec.
const swapImageEnv = "CREDSANDBOX_TEST_SWAP_IMAGE"

// withoutEnv, in a sandboxed command's environment, turns one of the two
// things that end its init off, to prove the other alone.
const (
	withoutEnv    = "CREDSANDBOX_TEST_WITHOUT"
	withoutSignal = "signal"
	withoutPipe   = "pipe"
)

func init() {
	if os.Getenv(swapImageEnv) != "" {
		runtime.LockOSThread() // as cmd/reliant's main does
	}
	if len(os.Args) > 1 && os.Args[1] == HelperArg {
		switch os.Getenv(withoutEnv) {
		case withoutSignal:
			parentDeathSignal = 0
		case withoutPipe:
			_ = os.Unsetenv(parentFDEnv)
		}
	}
}

// swapChild is one command of the stand-in daemon.
type swapChild struct {
	child *hotswap.Child // nil once it is known to be over
	out   *swapOutput
	code  int
}

// wait is the command's exit code.
func (c *swapChild) wait() int {
	if c.child != nil {
		var ee *exec.ExitError
		if err := c.child.Wait(); errors.As(err, &ee) {
			c.code = ee.ExitCode()
		} else if err != nil {
			c.code = -100
		}
		c.child = nil
	}
	return c.code
}

// swapEnded is a command that was over before an exec: the stand-in keeps its
// result in a file, as the daemon does in its journal.
type swapEnded struct {
	Out  string
	Code int
}

const swapEndedEnv = "CREDSANDBOX_TEST_SWAP_ENDED"

type swapOutput struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *swapOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *swapOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

// swapOwner owns them all.
type swapOwner struct{ byID map[string]*swapChild }

func (o *swapOwner) HandOff(canTake bool) (procs []hotswap.Process, takeBack func()) {
	var frozen []*swapChild
	for id, c := range o.byID {
		if c.child == nil || !canTake || !hotswap.CanHandOver(c.child.PID()) {
			continue
		}
		if p, ok := c.child.Freeze(); !ok {
			c.wait()
		} else {
			p.Kind, p.ID = hotswap.KindBackground, id
			p.Meta, _ = json.Marshal(c.out.String())
			procs, frozen = append(procs, p), append(frozen, c)
		}
	}
	ended := map[string]swapEnded{}
	for id, c := range o.byID {
		if c.child == nil {
			ended[id] = swapEnded{c.out.String(), c.code}
		}
	}
	b, _ := json.Marshal(ended)
	_ = os.WriteFile(os.Getenv(swapEndedEnv), b, 0o600)
	return procs, func() {
		for _, c := range frozen {
			c.child = c.child.Thaw(c.out, c.out)
		}
	}
}

func runSwapImage() {
	if os.Getenv(swapImageEnv) == "" {
		return
	}
	if err := hotswap.Receive(); err != nil {
		fmt.Println("error:", err)
		os.Exit(2)
	}
	hotswap.Main(swapImage)
	os.Exit(0)
}

func swapImage() {
	die := func(err error) {
		if err != nil {
			fmt.Println("error:", err)
			os.Exit(2)
		}
	}
	self, err := os.Executable()
	die(err)
	o := &swapOwner{byID: map[string]*swapChild{}}
	hotswap.SetOwner(hotswap.KindBackground, o)
	for _, p := range hotswap.Take(hotswap.KindBackground) {
		var had string
		die(json.Unmarshal(p.Meta, &had))
		c := &swapChild{out: &swapOutput{}}
		_, _ = c.out.Write([]byte(had))
		c.child, err = hotswap.AdoptChild(p, c.out, c.out, 10*time.Second)
		die(err)
		o.byID[p.ID] = c
	}
	if b, err := os.ReadFile(os.Getenv(swapEndedEnv)); err == nil {
		var ended map[string]swapEnded
		die(json.Unmarshal(b, &ended))
		for id, e := range ended {
			c := &swapChild{out: &swapOutput{}, code: e.Code}
			_, _ = c.out.Write([]byte(e.Out))
			o.byID[id] = c
		}
	}
	fmt.Println("image", os.Getenv(swapImageEnv))

	sandboxed := func(script, without string) *exec.Cmd {
		cmd := exec.Command("bash", "-c", script)
		cmd.Dir = os.Getenv("CREDSANDBOX_TEST_DIR")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), withoutEnv + "=" + without}
		return cmd
	}
	begin := func(cmd *exec.Cmd) *swapChild {
		pipes, err := hotswap.Attach(cmd)
		die(err)
		die(Start(cmd))
		Release(cmd)
		c := &swapChild{out: &swapOutput{}}
		c.child = pipes.Watch(cmd, c.out, c.out, 10*time.Second)
		return c
	}

	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			os.Exit(0)
		}
		verb, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch verb {
		case "burst": // <n> <hidden file>: n sandboxed commands, started at once
			f := strings.Fields(rest)
			n, err := strconv.Atoi(f[0])
			die(err)
			ids, children := make([]string, n), make([]*swapChild, n)
			var wg sync.WaitGroup
			for i := range n {
				ids[i] = "burst" + strconv.Itoa(i)
				wg.Go(func() {
					cmd := sandboxed(testcmd.Until("[ -e stop ]")+"; exit 9", "-")
					if refusal := Apply(cmd, self, Plan{Hide: []string{f[1]}}); refusal != "" {
						die(errors.New(refusal))
					}
					children[i] = begin(cmd)
				})
			}
			wg.Wait()
			for i, id := range ids {
				o.byID[id] = children[i]
			}
			fmt.Println(strings.Join(ids, " "))
		case "start", "plain": // <id> <without> <hidden file> <script>
			f := strings.SplitN(rest, " ", 4)
			cmd := sandboxed(f[3], f[1])
			if verb == "start" {
				if refusal := Apply(cmd, self, Plan{Hide: []string{f[2]}}); refusal != "" {
					die(errors.New(refusal))
				}
			}
			o.byID[f[0]] = begin(cmd)
			fmt.Println(cmd.Process.Pid)
		case "output":
			b, _ := json.Marshal(o.byID[rest].out.String())
			fmt.Println(string(b))
		case "wait":
			fmt.Println(o.byID[rest].wait())
		case "swap", "revert", "failed":
			do, path := hotswap.SwapExec, self
			if verb == "revert" {
				do = hotswap.RevertExec
			}
			if verb == "failed" {
				path = "/nonexistent/reliant"
			}
			n, _ := strconv.Atoi(os.Getenv(swapImageEnv))
			env := append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, swapImageEnv+"=") }),
				swapImageEnv+"="+strconv.Itoa(n+1))
			err := do(path, os.Args, env)
			if verb != "failed" || !errors.Is(err, os.ErrNotExist) {
				die(fmt.Errorf("%s: %v", verb, err))
			}
			fmt.Println("image", n)
		case "exit":
			os.Exit(0)
		}
	}
}

// standIn is a running stand-in daemon.
type standIn struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     io.Writer
	out    *bufio.Reader
	dir    string
	hidden string // a credential file the sandboxed commands must not see
	images int
}

func startStandIn(t *testing.T) *standIn {
	t.Helper()
	requireSandbox(t)
	d := &standIn{t: t, dir: t.TempDir(), images: 1}
	d.hidden = filepath.Join(d.dir, "secrets", "token")
	require.NoError(t, os.MkdirAll(filepath.Dir(d.hidden), 0o700))
	require.NoError(t, os.WriteFile(d.hidden, []byte("secret"), 0o600))
	d.cmd = exec.Command(selfPath(t))
	d.cmd.Env = []string{swapImageEnv + "=1", swapEndedEnv + "=" + filepath.Join(t.TempDir(), "ended.json"), "CREDSANDBOX_TEST_DIR=" + d.dir, "PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")} //nolint:forbidigo // the test's own PATH for the command under test
	d.cmd.Stderr = os.Stderr
	in, err := d.cmd.StdinPipe()
	require.NoError(t, err)
	out, err := d.cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, d.cmd.Start())
	t.Cleanup(func() { _ = d.cmd.Process.Kill(); _ = d.cmd.Wait() })
	d.in, d.out = in, bufio.NewReader(out)
	require.Equal(t, "image 1", d.answer())
	return d
}

func (d *standIn) answer() string {
	d.t.Helper()
	line, err := d.out.ReadString('\n')
	require.NoError(d.t, err)
	require.NotContains(d.t, line, "error:")
	return strings.TrimSpace(line)
}

func (d *standIn) ask(format string, a ...any) string {
	d.t.Helper()
	_, err := fmt.Fprintf(d.in, format+"\n", a...)
	require.NoError(d.t, err)
	return d.answer()
}

// replace has the stand-in exec: "swap", "revert", or "failed", which leaves
// the same image running.
func (d *standIn) replace(how string) {
	d.t.Helper()
	if how != "failed" {
		d.images++
	}
	require.Equal(d.t, "image "+strconv.Itoa(d.images), d.ask("%s", how))
}

// swapInit is a sandbox init of the stand-in's.
type swapInit struct {
	id    string
	pid   int
	ticks string
	pidfd int
}

// begin starts a command that may be over, and reaped, before begin returns:
// nothing but the stand-in's own record of it is there to ask for.
func (d *standIn) begin(verb, id, without, script string) (pid int) {
	d.t.Helper()
	pid, err := strconv.Atoi(d.ask("%s %s %s %s %s", verb, id, without, d.hidden, script))
	require.NoError(d.t, err)
	return pid
}

// start starts a command that runs until the test ends it, and returns its
// init. One that ends by itself needs begin: it can be gone before its pid is
// opened here ("no such process").
func (d *standIn) start(verb, id, without, script string) swapInit {
	d.t.Helper()
	pid := d.begin(verb, id, without, script)
	fd, err := unix.PidfdOpen(pid, 0)
	require.NoError(d.t, err)
	d.t.Cleanup(func() { _ = unix.Close(fd) })
	return swapInit{id: id, pid: pid, ticks: procStartTicks(d.t, pid), pidfd: fd}
}

func (d *standIn) output(id string) string {
	d.t.Helper()
	var out string
	require.NoError(d.t, json.Unmarshal([]byte(d.ask("output %s", id)), &out))
	// The init prints coverageWarning after the command's last line, but on
	// stderr: a pipe of its own, whose reader can be ahead of stdout's.
	return strings.Replace(out, coverageWarning, "", 1)
}

func (d *standIn) waitOutput(id, want string) {
	d.t.Helper()
	eventually(d.t, want+" from "+id, func() bool { return strings.Contains(d.output(id), want) })
}

// eventually is testkit.Eventually, whose failure also says when the wait was
// cut short because the package had used up its go test -timeout: what it
// waited for then had no time to happen.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	if cond() {
		return
	}
	if end, ok := t.Deadline(); ok && time.Until(end) < testkit.DefaultWaitTimeout {
		what += " (cut short: the package's time limit, go test -timeout, is nearly used up)"
	}
	testkit.Eventually(t, what, cond)
}

// Every way to an image the daemon can be running.
var swapPaths = map[string][]string{
	"before any swap":     nil,
	"after a swap":        {"swap"},
	"after two swaps":     {"swap", "swap"},
	"after a revert":      {"swap", "revert"},
	"after a failed exec": {"failed"},
	"after all of them":   {"failed", "swap", "failed", "revert", "swap"},
}

// A credentials-none command keeps its process, its sandbox, every line of its
// output and its exit code, whatever execs the daemon makes.
func TestSandbox_ACommandCrossesASwap(t *testing.T) {
	testkit.Slow(t, "execs a stand-in daemon several times")
	const sandbox = `(cat secrets/token 2>&1; readlink /proc/self/ns/mnt /proc/self/ns/pid /proc/self/ns/user; grep -E "NoNewPrivs|CapBnd|CapEff" /proc/self/status) | sort | tr "\n" ";"`
	script := sandbox + `; echo; i=0; while [ ! -e stop ] && [ $i -lt 30000 ]; do i=$((i+1)); echo "line $i"; sleep 0.01; done; ` + sandbox + `; echo; echo "end $i"; exit 7`
	for name, path := range swapPaths {
		t.Run(name, func(t *testing.T) {
			d := startStandIn(t)
			c := d.start("start", "c", "-", script)
			d.waitOutput("c", "line 5\n")
			for _, how := range path {
				had := strings.Count(d.output("c"), "\n")
				d.replace(how)
				require.True(t, procAlive(c.pid, c.ticks), "the init did not survive: %s", how)
				eventually(t, "output after "+how, func() bool { return strings.Count(d.output("c"), "\n") > had })
			}
			require.NoError(t, os.WriteFile(filepath.Join(d.dir, "stop"), nil, 0o600))
			require.Equal(t, "7", d.ask("wait c"))

			lines := strings.Split(strings.TrimSpace(d.output("c")), "\n")
			n := len(lines) - 3
			require.Positive(t, n)
			assert.Contains(t, lines[0], "No such file", "the credential file is in reach")
			assert.NotContains(t, lines[0], "secret;")
			assert.Contains(t, lines[0], "CapEff:\t0000000000000000")
			assert.Equal(t, lines[0], lines[n+1], "the sandbox changed")
			for i := 1; i <= n; i++ {
				require.Equal(t, "line "+strconv.Itoa(i), lines[i])
			}
			assert.Equal(t, "end "+strconv.Itoa(n), lines[n+2])
		})
	}
}

// Many at once, started at once, cross the same execs: each keeps its process,
// its own output and its own exit code, those that end right at the exec too.
func TestSandbox_ManyCommandsCrossASwapTogether(t *testing.T) {
	testkit.Slow(t, "execs a stand-in daemon several times")
	d := startStandIn(t)
	const n = 12
	var ids []string
	var lasting []swapInit
	for i := range n {
		id := "c" + strconv.Itoa(i)
		ids = append(ids, id)
		const script = `i=0; while %s; do i=$((i+1)); echo "%s line $i"; sleep 0.01; done; echo "end $i"; exit %d`
		if i%2 == 1 { // it ends by itself, somewhere around the execs
			d.begin("start", id, "-", fmt.Sprintf(script, fmt.Sprintf("[ $i -lt %d ]", 5+3*i), id, 10+i))
			continue
		}
		// It gives up after five minutes.
		lasting = append(lasting, d.start("start", id, "-", fmt.Sprintf(script, "[ ! -e stop ] && [ $i -lt 30000 ]", id, 10+i)))
	}
	d.waitOutput("c0", "c0 line 5\n")
	burst := strings.Fields(d.ask("burst 8 %s", d.hidden))
	require.Len(t, burst, 8)
	for _, how := range []string{"swap", "failed", "revert", "swap"} {
		d.replace(how)
		for _, c := range lasting {
			require.True(t, procAlive(c.pid, c.ticks), "%s did not survive: %s", c.id, how)
		}
	}
	require.NoError(t, os.WriteFile(filepath.Join(d.dir, "stop"), nil, 0o600))
	for i, id := range ids {
		require.Equal(t, strconv.Itoa(10+i), d.ask("wait %s", id), id)
		lines := strings.Split(strings.TrimSpace(d.output(id)), "\n")
		last := len(lines) - 1
		for j, line := range lines[:last] {
			require.Equal(t, fmt.Sprintf("%s line %d", id, j+1), line)
		}
		require.Equal(t, "end "+strconv.Itoa(last), lines[last])
	}
	for _, id := range burst {
		require.Equal(t, "9", d.ask("wait %s", id), id)
	}
}

// The init dies with the daemon however the daemon ends, in every image, and
// each of the two mechanisms does it without the other.
func TestSandbox_InitDiesWithTheDaemonInEveryImage(t *testing.T) {
	testkit.Slow(t, "execs a stand-in daemon several times")
	// It ignores SIGTERM and writes nothing: only its init's end can end it.
	const script = `trap "" TERM; echo up; exec sleep 600`
	for name, path := range swapPaths {
		for _, end := range []string{"exit", "SIGKILL"} {
			t.Run(name+"/"+end, func(t *testing.T) {
				d := startStandIn(t)
				start := func(tag string) (started []swapInit) {
					for _, without := range []string{"-", withoutSignal, withoutPipe} {
						started = append(started, d.start("start", tag+"-without-"+without, without, script))
					}
					for _, c := range started {
						d.waitOutput(c.id, "up\n")
					}
					return started
				}
				all := start("first")
				for _, how := range path {
					d.replace(how)
				}
				if len(path) > 0 {
					all = append(all, start("later")...)
				}
				for _, c := range all {
					require.True(t, procAlive(c.pid, c.ticks), "%s died before the daemon", c.id)
				}
				if end == "exit" {
					_, err := fmt.Fprintln(d.in, "exit")
					require.NoError(t, err)
				} else {
					require.NoError(t, d.cmd.Process.Kill())
				}
				_ = d.cmd.Wait()
				for _, c := range all {
					assert.True(t, waitExited(t, c.pidfd), "%s outlived the daemon", c.id)
				}
			})
		}
	}
}

// No command inherits a descriptor the daemon keeps for its inits, before or
// after an exec, and an init holds the read end of the liveness pipe only.
func TestSandbox_NoDescriptorLeaksAcrossASwap(t *testing.T) {
	testkit.Slow(t, "execs a stand-in daemon several times")
	// What the shell above go test left open is not the daemon's: bash keeps
	// 63 open in a loop that reads from <(...).
	require.NoError(t, closeInheritedOnExec())
	d := startStandIn(t)
	d.start("start", "kept", "-", `echo up; exec sleep 600`)
	d.waitOutput("kept", "up\n")
	check := func(when string) {
		for _, verb := range []string{"plain", "start"} {
			id := verb + strings.ReplaceAll(when, " ", "-")
			// 3 is ls's own.
			d.begin(verb, id, "-", `ls /proc/self/fd | tr "\n" " "; echo; env | grep -c -E "HOTSWAP|CRED_SANDBOX"; exit 0`)
			require.Equal(t, "0", d.ask("wait %s", id))
			assert.Equal(t, "0 1 2 3 \n0\n", d.output(id), "%s %s", verb, when)
		}
		// The daemon's own two ends, and nobody else's write end: the init is
		// undumpable, but its death with the daemon (the test above) proves it
		// holds none, since the pipe could not hang up otherwise.
		ends := 0
		fds := filepath.Join("/proc", strconv.Itoa(d.cmd.Process.Pid), "fd")
		entries, err := os.ReadDir(fds)
		require.NoError(t, err)
		for _, e := range entries {
			info, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(d.cmd.Process.Pid), "fdinfo", e.Name()))
			if err != nil {
				continue // closed since
			}
			n, _ := strconv.Atoi(e.Name())
			for _, line := range strings.Split(string(info), "\n") {
				if octal, ok := strings.CutPrefix(line, "flags:"); ok && n > 2 {
					flags, err := strconv.ParseInt(strings.TrimSpace(octal), 8, 64)
					require.NoError(t, err)
					target, _ := os.Readlink(filepath.Join(fds, e.Name()))
					assert.NotZero(t, flags&unix.O_CLOEXEC, "descriptor %d (%s) of the daemon is inheritable %s", n, target, when)
					if strings.HasPrefix(target, "pipe:") {
						ends++
					}
				}
			}
		}
		assert.Equal(t, 4, ends, "pipe ends the daemon holds %s: the liveness pipe's two, and the running command's output", when)
	}
	check("before a swap")
	d.replace("failed")
	check("after a failed exec")
	d.replace("swap")
	check("after a swap")
	d.replace("revert")
	check("after a revert")
}

// Every file that wraps a command starts it with Start (or proctree's
// Tree.Start, which does): a bare cmd.Start makes an init that dies at a swap.
func TestEveryWrappedCommandStartsOnTheRightThread(t *testing.T) {
	root := filepath.Join("..", "..")
	wraps := regexp.MustCompile(`credsandbox\.(Wrap|WrapNoNetwork|WrapSecret|WrapSecretOutsideDaemon|WrapTerminal|Apply)\(|= credsandbox\.(Wrap|WrapNoNetwork)\b`)
	starts := regexp.MustCompile(`credsandbox\.Start\(|tree\.Start\(`)
	found := 0
	for _, dir := range []string{"cmd", "internal"} {
		require.NoError(t, filepath.WalkDir(filepath.Join(root, dir), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err == nil && wraps.Match(src) {
				found++
				assert.Regexp(t, starts, string(src), path)
			}
			return err
		}))
	}
	assert.GreaterOrEqual(t, found, 6)
}
