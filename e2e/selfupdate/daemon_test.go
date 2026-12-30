// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/cliupdate"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// swapWait bounds a swap: staging, draining and exec'ing copy, hash and sync a
// 400 MB binary several times, on a disk other builds may be using.
const swapWait = 3 * time.Minute

// kernelWait bounds the kernel's part in the end of a credentials-none command.
// It takes the sandbox's mounts down before anyone can see the exit, and on a
// busy machine that waits for work of the whole machine: 38s were measured. That
// is not the daemon's time, so what the daemon has to do is timed after it.
const kernelWait = 3 * time.Minute

// maxDaemons is how many daemons run at once, whatever -parallel says: it is
// the CPU count where nothing sets it, and on a machine with 48 up to 24 tests
// copied, hashed and synced their binaries at the same time. 13 of them waited
// in vain for swapWait.
const maxDaemons = 4

// daemonPlaces holds one element for each daemon that runs.
var daemonPlaces = make(chan struct{}, maxDaemons)

// takeDaemonPlace waits, outside every bound of the test, until another daemon
// may run, and gives the place back at the test's end, passed or failed. A
// test takes one at most: two that each wait for a second would wait for ever.
func takeDaemonPlace(t *testing.T) {
	t.Helper()
	began := time.Now()
	daemonPlaces <- struct{}{}
	t.Cleanup(func() { <-daemonPlaces })
	t.Logf("waited %s for one of the %d places for a daemon", time.Since(began).Round(time.Second), maxDaemons)
}

// daemonOpts are what a scenario changes about the daemon it starts.
type daemonOpts struct {
	// confirmWithin is how long a swapped-in build has to register before it
	// is reverted; zero is long enough never to matter.
	confirmWithin time.Duration
	// installWithin is how long a staged release waits for a quiet moment
	// before it installs while busy (RELIANT_DAEMON_AUTO_UPDATE_WITHIN);
	// zero is a second.
	installWithin time.Duration
	// token gives the credential with --token, on stdin, instead of the
	// stored one.
	token bool
	// oldTakesNoCalls makes oldVersion a build from before running tool calls
	// crossed an update (#5119).
	oldTakesNoCalls bool
}

// daemon is one daemon under test, across its swaps and restarts.
//
// It can reach nothing of this machine's own daemon or its owner's: its
// environment is written here, not inherited. HOME, the data and XDG
// directories, TMPDIR (credsandbox's and go's scratch, which the daemon
// prunes) and forge's slot directory are under root; the gateway and server
// are the stub's loopback URL; docker's socket is a path that does not exist;
// the storage reaper, worktree reclaim and idle reclaim are off. Its cgroup is
// the one thing the environment cannot redirect: the selfupdate_e2e build
// turns per-command cgroups off.
type daemon struct {
	t        *testing.T
	root     string // everything of this daemon's is under it
	home     string
	work     string // the project directory commands run in
	exe      string // the install: a copy of the old build
	dataDir  string
	env      []string
	args     []string
	stdin    string
	gateway  *gateway
	releases *releases
	run      *daemonRun
}

// daemonRun is one process: a swap keeps it, a restart makes another.
type daemonRun struct {
	process *os.Process
	pid     int
	start   uint64 // its start time, which tells it from a later holder of pid
	exited  chan struct{}
	code    int // valid once exited is closed
}

// startDaemon starts a daemon of the old build and waits until its first
// stream is registered. The test's end stops it, and everything it started.
func startDaemon(t *testing.T, opts daemonOpts) *daemon {
	t.Helper()
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			t.Skipf("needs a host outside a container: forge refuses every swap in one (%s exists)", marker)
		}
	}
	buildOnce(t)
	if opts.confirmWithin == 0 {
		opts.confirmWithin = 5 * time.Minute
	}
	if opts.installWithin == 0 {
		opts.installWithin = time.Second
	}

	takeDaemonPlace(t) // before TempDir, so given back once the binaries in it are gone
	root := t.TempDir()
	d := &daemon{t: t, root: root, home: filepath.Join(root, "home"), exe: filepath.Join(root, "bin", cliupdate.Binary),
		dataDir: filepath.Join(root, "data"), gateway: startGateway(t), releases: startReleases(t)}
	d.work = filepath.Join(d.home, "work")
	tmp, run := filepath.Join(root, "tmp"), filepath.Join(root, "run")
	for _, dir := range []string{d.work, filepath.Join(d.home, ".reliant"), filepath.Dir(d.exe), d.dataDir, tmp, run} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := copyExecutable(built.old, d.exe); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(root, "ca.pem")
	if err := d.releases.writeCA(ca); err != nil {
		t.Fatal(err)
	}

	d.args = []string{"daemon", "start", "--verbose", "--auto-update", "--non-interactive", "--no-preview-tunnel", "--no-trace-relay",
		"--data-dir", d.dataDir, "--grpc-url", d.gateway.url}
	if opts.token {
		d.args, d.stdin = append(d.args, "--token"), testToken+"\n"
	} else {
		d.signIn()
	}
	d.env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin", "SHELL=/bin/bash", "LANG=C.UTF-8",
		"HOME=" + d.home, "TMPDIR=" + tmp,
		"XDG_CONFIG_HOME=" + filepath.Join(d.home, ".config"), "XDG_CACHE_HOME=" + filepath.Join(d.home, ".cache"),
		"XDG_DATA_HOME=" + filepath.Join(d.home, ".local", "share"), "XDG_RUNTIME_DIR=" + run,
		"DOCKER_HOST=unix://" + filepath.Join(run, "no-docker.sock"),
		"FORGE_SLOTS_DIR=" + filepath.Join(root, "slots"), "FORGE_TELEMETRY=off", "DO_NOT_TRACK=1",
		"RELIANT_SERVER_URL=" + d.gateway.url, "RELIANT_GATEWAY_URL=" + d.gateway.url,
		"RELIANT_STORAGE_REAPER=off", "RELIANT_WORKTREE_RECLAIM=off", "RELIANT_IDLE_RECLAIM=off",
		"RELIANT_DAEMON_AUTO_UPDATE_SOAK=0s", "RELIANT_DAEMON_AUTO_UPDATE_WITHIN=" + opts.installWithin.String(),
		"SELFUPDATE_E2E_MANIFEST_URL=" + d.releases.manifestURL(), "SELFUPDATE_E2E_CA_FILE=" + ca,
		"SELFUPDATE_E2E_CRASH_FILE=" + d.crashFile(), "SELFUPDATE_E2E_FULL_FILE=" + d.fullFile(),
		"SELFUPDATE_E2E_REVERT_FILE=" + d.revertFile(),
		"SELFUPDATE_E2E_CONFIRM_WITHIN=" + opts.confirmWithin.String(),
	}
	if opts.oldTakesNoCalls {
		d.env = append(d.env, "SELFUPDATE_E2E_NO_CALLS_VERSION="+oldVersion)
	}
	t.Cleanup(d.cleanup)
	d.start()
	d.waitStream(1)
	return d
}

// testToken is well formed, which --token checks, and nobody's.
var testToken = accesstoken.Prefix + strings.Repeat("0", accesstoken.TokenLen-len(accesstoken.Prefix))

// signIn stores a sign-in for the daemon, as the desktop app does.
func (d *daemon) signIn() {
	d.t.Helper()
	cred := map[string]any{"pat": testToken, "server_url": d.gateway.url, "gateway_url": d.gateway.url, "registered_at": time.Now().UTC(), "sub": testUserID}
	store, err := json.Marshal(map[string]any{
		"origins":          map[string]any{d.gateway.url: map[string]any{testUserID: cred}},
		"default_accounts": map[string]string{d.gateway.url: testUserID},
	})
	if err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d.home, ".reliant", "daemon.json"), store, 0o600); err != nil {
		d.t.Fatal(err)
	}
}

func (d *daemon) crashFile() string { return filepath.Join(d.root, "crash") }

// fullFile, while it exists, lets the daemon write down nothing it hands over.
func (d *daemon) fullFile() string { return filepath.Join(d.root, "full") }

// revertFile, once it exists, makes a build that is not confirmed revert.
func (d *daemon) revertFile() string { return filepath.Join(d.root, "revert") }

func copyExecutable(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// start runs the installed binary, whatever a swap or a revert left there.
func (d *daemon) start() {
	d.t.Helper()
	log, err := os.OpenFile(d.logPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		d.t.Fatal(err)
	}
	defer log.Close()
	run := &daemonRun{exited: make(chan struct{})}
	started := make(chan error, 1)
	go func() {
		// Pdeathsig fires when the thread that forked ends, not the process:
		// this one is kept until the daemon has exited. It is for a test
		// binary that dies without its cleanups (a -timeout panic).
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var cmd *exec.Cmd
		for attempt := 0; ; attempt++ {
			cmd = exec.Command(d.exe, d.args...)
			cmd.Dir, cmd.Env = d.work, d.env
			cmd.Stdin = strings.NewReader(d.stdin)
			cmd.Stdout, cmd.Stderr = log, log
			cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
			err := cmd.Start()
			// ETXTBSY: a parallel test forked while this one wrote exe, and
			// its child still holds it open (golang/go#22315).
			if errors.Is(err, syscall.ETXTBSY) && attempt < 100 {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if err != nil {
				started <- err
				return
			}
			break
		}
		run.process, run.pid = cmd.Process, cmd.Process.Pid
		if id, ok := osutil.IdentifyProcess(run.pid); ok {
			run.start = id.Start
		}
		started <- nil
		_ = cmd.Wait()
		run.code = cmd.ProcessState.ExitCode()
		close(run.exited)
	}()
	if err := testkit.Receive(d.t, "the daemon's start", started); err != nil {
		d.t.Fatal(err)
	}
	d.run = run
}

// cleanup stops the daemon, then whatever it left running.
func (d *daemon) cleanup() {
	if d.run != nil {
		// Through os.Process, which signals nothing once Wait reaped it.
		_ = d.run.process.Signal(syscall.SIGTERM)
		select {
		case <-d.run.exited:
		case <-time.After(20 * time.Second): // it force-exits itself after 10
			d.t.Errorf("the daemon ignored SIGTERM; killing it")
			_ = d.run.process.Kill()
			<-d.run.exited
		}
	}
	if d.t.Failed() { // after the stop, whose lines may be what explains it
		d.t.Logf("the end of the daemon's log:\n%s", tail(d.logs(), 150))
	}
	testkit.Eventually(d.t, "every process the daemon started is gone", func() bool {
		left := d.processes()
		for _, p := range left {
			_ = p.Kill()
		}
		return len(left) == 0
	})
	d.openRunDirs()
}

// openRunDirs makes what a killed sandbox or probe leaves removable: the
// directories an overlay works in have no permissions. The next daemon removes
// the sandboxes' (credsandbox's sweepRunDirs); a test's daemon has none.
// It removes them, again until none is left: a probe's helper is no process
// processes finds (its environment has no HOME), and one the stopped daemon
// left may still be mounting, and making a work directory, after a walk.
func (d *daemon) openRunDirs() {
	testkit.Eventually(d.t, "the sandboxes' and probes' directories are removed", func() bool {
		runs, err := filepath.Glob(filepath.Join(d.root, "tmp", "reliant-credsandbox-*"))
		if err != nil {
			d.t.Fatal(err)
		}
		for _, run := range runs {
			// WalkDir calls this before it reads the directory.
			_ = filepath.WalkDir(run, func(path string, e fs.DirEntry, err error) error {
				if err == nil && e.IsDir() {
					_ = os.Chmod(path, 0o700)
				}
				return nil
			})
			_ = os.RemoveAll(run)
		}
		return len(runs) == 0
	})
}

// processes are the live processes with this daemon's HOME in their
// environment: its own and all it started, which no other process can have.
// A probe's helper has no HOME, and outlives a daemon that crashed or was
// killed: it is the one whose program is one of the builds under root. Left
// running, it makes its probe's directory again after openRunDirs removed it.
// Each is opened before it is checked, so a pid reused since is never one.
func (d *daemon) processes() []*os.Process {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		d.t.Fatal(err)
	}
	marker := []byte("HOME=" + d.home)
	program := []byte(d.root + string(filepath.Separator))
	var out []*os.Process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		p, err := os.FindProcess(pid)
		if err != nil {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		cmdline, cmdErr := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline"))
		if err == nil && slices.ContainsFunc(bytes.Split(env, []byte{0}), func(kv []byte) bool { return bytes.Equal(kv, marker) }) ||
			cmdErr == nil && bytes.HasPrefix(cmdline, program) {
			out = append(out, p)
		} else {
			_ = p.Release()
		}
	}
	return out
}

func (d *daemon) logPath() string { return filepath.Join(d.root, "daemon.log") }

// logs is everything the daemon printed, every image and restart of it.
func (d *daemon) logs() string {
	b, err := os.ReadFile(d.logPath())
	if err != nil {
		return err.Error()
	}
	return string(b)
}

func tail(s string, lines int) string {
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(all[max(0, len(all)-lines):], "\n")
}

// pid is the daemon's process, after checking it still is the one that was
// started: an exec keeps the pid and the start time.
func (d *daemon) pid() int {
	d.t.Helper()
	id, ok := osutil.IdentifyProcess(d.run.pid)
	if !ok || id.Exited || !id.Same(d.run.start) {
		d.t.Fatalf("the daemon started as pid %d is gone", d.run.pid)
	}
	return d.run.pid
}

// waitExit waits for the daemon to exit by itself and returns its code.
func (d *daemon) waitExit() int {
	d.t.Helper()
	testkit.Receive(d.t, "the daemon's exit", d.run.exited, testkit.Within(swapWait))
	return d.run.code
}

// stayStopped is how long requireStopped watches: an image that comes back
// registers about three seconds after the exec.
const stayStopped = 10 * time.Second

// requireStopped checks that a daemon that exited does not come back by itself:
// nothing it left runs `daemon start`, and nothing registers with the gateway.
// No test here has a launcher (systemd, the desktop app), so what one does
// about the exit code is not checked.
func (d *daemon) requireStopped() {
	d.t.Helper()
	registered := func() int {
		return len(d.gateway.all(func(r received) bool { return r.msg.GetRegister() != nil }))
	}
	before := registered()
	for end := time.Now().Add(stayStopped); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		for _, p := range d.processes() {
			cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.Pid))
			if err == nil && bytes.Contains(cmdline, []byte("\x00daemon\x00start\x00")) {
				d.t.Fatalf("pid %d is a daemon again after the daemon exited", p.Pid)
			}
			_ = p.Release()
		}
	}
	if n := registered(); n != before {
		d.t.Fatalf("%d registrations after the daemon exited", n-before)
	}
}

func (d *daemon) wait(what string, within time.Duration, pick func(received) bool) received {
	d.t.Helper()
	r, err := d.gateway.wait(what, within, d.run.exited, pick)
	if err != nil {
		d.t.Fatal(err)
	}
	return r
}

// waitStream waits for the daemon's nth registered stream and returns its
// registration.
func (d *daemon) waitStream(n int) *reliantv1.DaemonRegister {
	d.t.Helper()
	began := time.Now()
	r := d.wait(fmt.Sprintf("stream %d", n), swapWait, func(r received) bool {
		return r.stream == n && r.msg.GetRegister() != nil
	})
	d.t.Logf("stream %d arrived after %s, of at most %s", n, time.Since(began).Round(100*time.Millisecond), swapWait)
	return r.msg.GetRegister()
}

// requireImage waits for stream n and checks who opened it: the build of
// version, as the same daemon, in the same process.
func (d *daemon) requireImage(n int, version string) {
	d.t.Helper()
	reg := d.waitStream(n)
	if reg.GetVersion() != version || reg.GetDaemonId() != testDaemonID {
		d.t.Fatalf("stream %d is version %q, daemon %q; want %q, %q", n, reg.GetVersion(), reg.GetDaemonId(), version, testDaemonID)
	}
	state, err := daemonstate.Read(d.dataDir)
	if err != nil || state.PID != d.pid() {
		d.t.Fatalf("the daemon on stream %d is pid %d (%v), not %d: the swap did not keep the process", n, state.PID, err, d.pid())
	}
}

// toolOpts are a tool call's rarely changed parts.
type toolOpts struct {
	timeout time.Duration // the request's; zero is 5 minutes
}

// tool sends a tool call and returns its request id.
func (d *daemon) tool(name string, input map[string]any, opts toolOpts) string {
	d.t.Helper()
	msg := d.toolRequest(name, input, opts)
	d.gateway.send(d.t, msg)
	return msg.GetToolRequest().GetRequestId()
}

// toolRequest is a tool call from an agent's chat in the work directory.
func (d *daemon) toolRequest(name string, input map[string]any, opts toolOpts) *reliantv1.ServerMessage {
	d.t.Helper()
	if opts.timeout == 0 {
		opts.timeout = 5 * time.Minute
	}
	in, err := json.Marshal(input)
	if err != nil {
		d.t.Fatal(err)
	}
	callContext, err := json.Marshal(map[string]any{
		"chat_id": "chat-selfupdate-e2e", "user_id": testUserID,
		"project": map[string]any{"id": "project-selfupdate-e2e", "name": "work", "path": d.work},
	})
	if err != nil {
		d.t.Fatal(err)
	}
	id := d.gateway.requestID("tool")
	return &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_ToolRequest{ToolRequest: &reliantv1.ToolRequest{
		RequestId: id, ToolName: name, ToolInput: string(in), ToolCallId: "call-" + id,
		ContextJson: string(callContext), TimeoutMs: int32(opts.timeout.Milliseconds()),
	}}}
}

// askUntilAnswered makes one tool call as a worker does across a restart: it
// sends the same request again when the daemon refused it as updating, or when
// the stream it went out on ended. It returns the stream the answer came on.
func (d *daemon) askUntilAnswered(name string, input map[string]any) int {
	d.t.Helper()
	msg := d.toolRequest(name, input, toolOpts{})
	id := msg.GetToolRequest().GetRequestId()
	seen, sentOn := 0, 0
	for deadline := time.Now().Add(swapWait); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		results := d.gateway.all(isResultOf(id))
		if n := len(results); n > seen {
			if last := results[n-1]; last.msg.GetToolResponse().GetErrorCode() != toolexec.ErrorCodeDaemonUpdating {
				return last.stream
			}
			seen, sentOn = n, 0
		}
		if n := d.gateway.openStream(); n != 0 && n != sentOn {
			sentOn = d.gateway.trySend(msg)
		}
	}
	d.t.Fatalf("%s was not answered within %s", id, swapWait)
	return 0
}

// cancel sends a ToolCancel for a request.
func (d *daemon) cancel(id string) {
	d.t.Helper()
	d.gateway.send(d.t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_ToolCancel{
		ToolCancel: &reliantv1.ToolExecutionCancel{RequestId: id, Reason: "the test cancelled it"},
	}})
}

// result waits for the request's result, on whichever stream it comes.
func (d *daemon) result(id string, within time.Duration) *reliantv1.ToolResponse {
	d.t.Helper()
	return d.wait("the result of "+id, within, isResultOf(id)).msg.GetToolResponse()
}

func isResultOf(id string) func(received) bool {
	return func(r received) bool { return r.msg.GetToolResponse().GetRequestId() == id }
}

// requireOneResult checks the gateway was sent exactly one result for id.
func (d *daemon) requireOneResult(id string) {
	d.t.Helper()
	d.command(toolexec.LinkProbeCommand, nil) // anything sent before its answer has arrived
	if n := len(d.gateway.all(isResultOf(id))); n != 1 {
		d.t.Fatalf("%d results for %s, want one", n, id)
	}
}

// command sends a DaemonCommand and returns its answer's payload.
func (d *daemon) command(name string, payload any) []byte {
	d.t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		d.t.Fatal(err)
	}
	id := d.gateway.requestID("command")
	d.gateway.send(d.t, commandMessage(id, name, body))
	resp := d.wait("the answer to "+name, testkit.DefaultWaitTimeout, func(r received) bool {
		return r.msg.GetDaemonCommandResponse().GetRequestId() == id
	}).msg.GetDaemonCommandResponse()
	if !resp.GetSuccess() {
		d.t.Fatalf("%s failed: %s", name, resp.GetErrorMessage())
	}
	return resp.GetPayload()
}

// status is what the daemon says became of a request (tool.status).
func (d *daemon) status(id string) toolexec.ToolRequestState {
	d.t.Helper()
	var resp toolexec.ToolStatusResponse
	if err := json.Unmarshal(d.command(toolexec.ToolStatusCommand, toolexec.ToolStatusRequest{RequestID: id}), &resp); err != nil {
		d.t.Fatal(err)
	}
	return resp.State
}

// terminalInput types data into a terminal session.
func (d *daemon) terminalInput(session, data string) {
	d.t.Helper()
	d.gateway.send(d.t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_TerminalInput{
		TerminalInput: &reliantv1.TerminalInputMessage{SessionId: session, Data: []byte(data)},
	}})
}

// terminalSubscribe asks for a terminal session's output.
func (d *daemon) terminalSubscribe(session string) {
	d.t.Helper()
	d.gateway.send(d.t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_TerminalOutputSubscribe{
		TerminalOutputSubscribe: &reliantv1.TerminalOutputSubscribeMessage{SessionId: session},
	}})
}
