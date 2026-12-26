// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

func slow(t *testing.T) {
	t.Helper()
	testkit.Slow(t, "builds reliant twice and runs a daemon that replaces itself",
		testkit.Inputs("cmd/reliant/**", "internal/**/*.go", "gen/**/*.go", "pkg/**/*.go", "go.mod"))
	t.Parallel()
}

// notYet skips a scenario the daemon does not pass yet.
// SELFUPDATE_E2E_ALL=1 runs it anyway.
func notYet(t *testing.T, why string) {
	t.Helper()
	if os.Getenv("SELFUPDATE_E2E_ALL") != "1" {
		t.Skip("not supported yet: " + why)
	}
}

// counter is a command that prints "line 1", "line 2", ... until its stop file
// exists, then "end <lines>", and exits 7. The test ends it when it has seen
// what it needs, so nothing depends on how long a swap takes; it gives up by
// itself after about five minutes. All it can print fits in one shell result
// (tools.MaxShellOutputLength), which would cut the middle out of a longer one.
type counter struct {
	d    *daemon
	file string
}

const counterExit = 7

func (d *daemon) counter(name string) counter {
	return counter{d: d, file: filepath.Join(d.work, name+".stop")}
}

func (c counter) command() string {
	return fmt.Sprintf(`i=0; while [ ! -e '%s' ] && [ $i -lt 1500 ]; do i=$((i+1)); echo "line $i"; sleep 0.2; done; echo "end $i"; exit %d`,
		c.file, counterExit)
}

func (c counter) stop() {
	c.d.t.Helper()
	if err := os.WriteFile(c.file, nil, 0o600); err != nil {
		c.d.t.Fatal(err)
	}
}

// requireCounterOutput checks out is everything a finished counter printed:
// every line once, in order.
func requireCounterOutput(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	last := len(lines) - 1
	for i, line := range lines[:last] {
		if want := fmt.Sprintf("line %d", i+1); line != want {
			t.Fatalf("output line %d is %q, want %q; all of it:\n%s", i+1, line, want, out)
		}
	}
	if want := fmt.Sprintf("end %d", last); lines[last] != want {
		t.Fatalf("the output ends with %q, want %q; all of it:\n%s", lines[last], want, out)
	}
}

// background starts c with run_in_background and returns its process id.
func (c counter) background() string {
	c.d.t.Helper()
	return c.d.background(c.command(), nil)
}

// background starts command with run_in_background and input added to the
// call, and returns its process id.
func (d *daemon) background(command string, input map[string]any) string {
	d.t.Helper()
	call := map[string]any{"command": command, "run_in_background": true}
	maps.Copy(call, input)
	r := d.result(d.tool(tools.ShellToolName, call, toolOpts{}), testkit.DefaultWaitTimeout)
	var out tools.BashBackgroundOutput
	if err := json.Unmarshal([]byte(r.GetContent()), &out); err != nil || out.ProcessID == "" {
		d.t.Fatalf("no background process: %v", r)
	}
	return out.ProcessID
}

// output reads a background process's whole output with shell_output, and its
// state after.
func (d *daemon) output(process string) (string, tools.ShellOutputResponseMetadata) {
	d.t.Helper()
	var out strings.Builder
	for {
		r := d.result(d.tool(tools.ShellOutputToolName, map[string]any{"process_id": process, "offset": out.Len()}, toolOpts{}), testkit.DefaultWaitTimeout)
		var meta tools.ShellOutputResponseMetadata
		if err := json.Unmarshal([]byte(r.GetMetadata()), &meta); err != nil || meta.BytesRead > len(r.GetContent()) {
			d.t.Fatalf("shell_output of %s: %v (%v)", process, r, err)
		}
		out.WriteString(r.GetContent()[:meta.BytesRead])
		if !meta.HasMore {
			return out.String(), meta
		}
	}
}

// waitOutput waits until a background process printed at least n lines.
func (d *daemon) waitOutput(process string, n int) {
	d.t.Helper()
	testkit.Eventually(d.t, fmt.Sprintf("%d lines from %s", n, process), func() bool {
		out, _ := d.output(process)
		return lineCount(out) >= n
	})
}

func lineCount(out string) int { return strings.Count(out, "\n") }

// shellWait waits for a background process with shell_wait.
func (d *daemon) shellWait(process string) tools.ShellWaitResponseMetadata {
	d.t.Helper()
	return waitMetadata(d.t, d.result(d.tool(tools.ShellWaitToolName, map[string]any{"process_id": process}, toolOpts{}), time.Minute))
}

func waitMetadata(t *testing.T, r *reliantv1.ToolResponse) tools.ShellWaitResponseMetadata {
	t.Helper()
	var meta tools.ShellWaitResponseMetadata
	if err := json.Unmarshal([]byte(r.GetMetadata()), &meta); err != nil {
		t.Fatalf("shell_wait: %v (%v)", r, err)
	}
	return meta
}

// requireFinishes ends c, running as process, and checks its exit code and all
// of its output.
func (c counter) requireFinishes(process string) {
	c.d.t.Helper()
	c.requireEnds(process, c.end(process))
}

// end has c, running as process, end by itself, and returns what ran it.
func (c counter) end(process string) journaled {
	c.d.t.Helper()
	child := c.d.journaled(process)
	if !child.running() {
		c.d.t.Fatalf("%s is not running before its end: %+v", process, child)
	}
	c.stop()
	return child
}

// requireEnds is requireFinishes for a counter told to end already.
func (c counter) requireEnds(process string, child journaled) {
	d := c.d
	d.t.Helper()
	answered := false
	defer func() {
		if !answered {
			d.reportEnd(process, child)
		}
	}()
	child.waitExited(d.t, process)
	meta := d.shellWait(process)
	answered = true
	if meta.ExitCode == nil || *meta.ExitCode != counterExit {
		d.t.Fatalf("the process ended %+v, want exit code %d", meta, counterExit)
	}
	out, _ := d.output(process)
	requireCounterOutput(d.t, out)
}

// reportEnd logs where the end of process, which ran as child, got to: not
// finished by the kernel (a thread in another state than Z), not collected by
// the daemon (Z, the daemon its parent), or collected and not reported (gone).
func (d *daemon) reportEnd(process string, child journaled) {
	d.t.Helper()
	d.reportProcess(process, child)
	record, err := os.ReadFile(d.journalPath(process))
	d.t.Logf("the daemon's record of it (%v): %s", err, record)
	// Last: it asks the daemon, which may not answer either.
	out, meta := d.output(process)
	d.t.Logf("the daemon calls it %q, and its output ends:\n%s", meta.Status, tail(out, 3))
}

// reportProcess is reportEnd's part for any command, named what.
func (d *daemon) reportProcess(what string, child journaled) {
	d.t.Helper()
	id, ok := osutil.IdentifyProcess(child.PID)
	if ok && id.Same(child.StartTicks) {
		d.t.Logf("%s is there, child of pid %d (the daemon is %d):\n%s", what, id.PPID, d.run.pid, threads(child.PID))
	} else {
		d.t.Logf("%s is gone: pid %d was collected", what, child.PID)
	}
}

// journaled is a process the daemon started, as its journal records a
// background one.
type journaled struct {
	PID        int    `json:"pid"`
	StartTicks uint64 `json:"start_ticks"`
}

func (d *daemon) journalPath(process string) string {
	return filepath.Join(d.dataDir, "background-processes", process+".json")
}

func (d *daemon) journaled(process string) journaled {
	d.t.Helper()
	b, err := os.ReadFile(d.journalPath(process))
	if err != nil {
		d.t.Fatal(err)
	}
	var j journaled
	if err := json.Unmarshal(b, &j); err != nil {
		d.t.Fatal(err)
	}
	return j
}

func (j journaled) running() bool {
	id, ok := osutil.IdentifyProcess(j.PID)
	return ok && !id.Exited && id.Same(j.StartTicks)
}

// exited reports whether the kernel is done with the process: it is collected,
// or a zombie with no other thread left, which would still hold its exit up.
func (j journaled) exited() bool {
	id, ok := osutil.IdentifyProcess(j.PID)
	if !ok || !id.Same(j.StartTicks) {
		return true
	}
	left, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", j.PID))
	return id.Exited && err == nil && len(left) == 1
}

// waitExited waits for the kernel's part of the end of j, named what (kernelWait).
func (j journaled) waitExited(t *testing.T, what string) {
	t.Helper()
	testkit.Eventually(t, what+"'s exit", j.exited, testkit.Within(kernelWait))
}

// identify is the process pid as it is now.
func identify(t *testing.T, pid int) journaled {
	t.Helper()
	id, ok := osutil.IdentifyProcess(pid)
	if !ok {
		t.Fatalf("pid %d is gone", pid)
	}
	return journaled{PID: pid, StartTicks: id.Start}
}

// threads is what every thread of pid and of its children does: its state and
// the kernel function it waits in. For a credentials-none command pid is the
// sandbox's init.
func threads(pid int) string {
	var b strings.Builder
	dirs, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*", pid))
	if len(dirs) == 0 {
		return fmt.Sprintf("pid %d is gone\n", pid)
	}
	for _, dir := range dirs {
		stat, err := os.ReadFile(filepath.Join(dir, "stat"))
		if err != nil {
			continue // ended since the listing
		}
		wchan, _ := os.ReadFile(filepath.Join(dir, "wchan"))
		// "pid (name) state ...", and the name may hold anything.
		end := strings.LastIndexByte(string(stat), ')')
		fmt.Fprintf(&b, "%s state %.1s in %s\n", stat[:end+1], strings.TrimSpace(string(stat[end+1:])), wchan)
		children, _ := os.ReadFile(filepath.Join(dir, "children"))
		for _, child := range strings.Fields(string(children)) {
			if c, err := strconv.Atoi(child); err == nil {
				b.WriteString(threads(c))
			}
		}
	}
	return b.String()
}

// With no swap, the checks of the scenarios that are skipped below pass: what
// fails when one is enabled is the swap, not the harness.
func TestWithoutASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	nothing := func() {}
	d.counter("foreground").requireForeground(nil, nothing)
	d.requireTerminal(nothing, 1)

	// Cancelled only once it runs: a ToolCancel that overtakes the daemon's
	// registering of the call (executeTool, after a disk write) is dropped,
	// and the command runs on.
	id, _ := d.counter("cancelled").foreground(nil)
	d.cancel(id)
	if r := d.result(id, testkit.DefaultWaitTimeout); r.GetErrorCode() != "CANCELLED" {
		t.Fatalf("a cancelled command answered %v", r)
	}
	d.requireOneResult(id)

	t.Run("credentials none", func(t *testing.T) {
		requireSandbox(t)
		d.counter("credentials-none").requireForeground(map[string]any{"credentials": "none"}, nothing)
	})
}

// A background process runs on across a good swap: the new image has its every
// line once, in order, and its real exit code.
func TestBackgroundProcessCrossesASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	c := d.counter("background")
	process := c.background()
	d.waitOutput(process, 5)
	before, _ := d.output(process)

	d.swap()
	d.waitOutput(process, lineCount(before)+20)
	c.requireFinishes(process)
}

// A release that passes its probe and cannot be exec'd changes nothing: the
// same process, on the build it had, still serves and still has its process.
func TestAFailedExecKeepsServing(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	c := d.counter("noexec")
	process := c.background()
	d.waitOutput(process, 5)
	before, _ := d.output(process)

	d.publish(noexec)
	d.requireImage(2, oldVersion)
	if logs := d.logs(); !strings.Contains(logs, "The update could not be installed") || !strings.Contains(logs, "no such file or directory") {
		t.Fatal("the daemon did not report a failed exec")
	}
	d.waitOutput(process, lineCount(before)+5)
	c.requireFinishes(process)
}

// When a command's output cannot be written down for the next image, the update
// is not made: the command goes on in the same process and image. The daemon
// tells the gateway that the new build waits for a restart, and its next start
// runs it.
func TestAnUpdateThatWouldLoseOutputWaitsForARestart(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	if err := os.WriteFile(d.fullFile(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.counter("kept").requireForeground(nil, func() {
		d.publish(good)
		d.requireImage(2, oldVersion)
	})
	st := d.wait("the upgrade status", time.Minute, func(r received) bool {
		return r.stream == 2 && r.msg.GetHeartbeat().GetUpgrade().GetState() == reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_FAILED
	}).msg.GetHeartbeat().GetUpgrade()
	if st.GetTargetVersion() != newVersion || !strings.Contains(st.GetDetail(), "runs once this daemon is restarted") {
		t.Fatalf("the daemon reports %v", st)
	}
	if state, err := daemonstate.Read(d.dataDir); err != nil || state.Upgrade == nil || state.Upgrade.Detail != st.GetDetail() {
		t.Fatalf("`daemon status` reads %+v (%v)", state.Upgrade, err)
	}

	if err := os.Remove(d.fullFile()); err != nil {
		t.Fatal(err)
	}
	if err := d.run.process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := d.waitExit(); code != 0 {
		t.Fatalf("the daemon exited %d", code)
	}
	d.start()
	d.requireImage(3, newVersion)
}

// A build the gateway never accepts is put back by the watchdog, in the same
// process, and the previous build serves. It takes the background process back
// with every line and its real exit code.
func TestAHungBuildIsReverted(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	c := d.counter("hang")
	process := c.background()
	d.waitOutput(process, 5)
	before, _ := d.output(process)

	d.publish(hang)
	d.requireImage(2, oldVersion)
	if !strings.Contains(d.logs(), newVersion+" did not confirm within its deadline") {
		t.Fatal("the watchdog did not revert the new build")
	}
	r := d.result(d.tool(tools.ShellToolName, map[string]any{"command": "echo served"}, toolOpts{}), testkit.DefaultWaitTimeout)
	if !strings.Contains(r.GetContent(), "served") {
		t.Fatalf("the reverted daemon does not serve: %v", r)
	}
	d.waitOutput(process, lineCount(before)+20)
	c.requireFinishes(process)
}

// credentialsNone is the input of a command that runs without the daemon's
// credentials, in the credential sandbox.
var credentialsNone = map[string]any{"credentials": "none"}

// sandboxedCounter starts c as a credentials-none background process, which
// checks that it cannot read the daemon's credential when it starts and again
// when it ends, on stderr.
func (c counter) sandboxedCounter() string {
	c.d.t.Helper()
	hidden := fmt.Sprintf(`if [ -e '%s' ]; then echo CREDENTIAL IN REACH >&2; exit 99; fi; `, filepath.Join(c.d.home, ".reliant", "daemon.json"))
	return c.d.background(hidden+strings.Replace(c.command(), `echo "end`, hidden+`echo "end`, 1), credentialsNone)
}

// sandboxReady waits until the image that serves has tried the sandbox. Its
// first credentials-none command or terminal waits for that probe, whose helper
// ends the way such a command does (kernelWait). A command that does nothing
// takes that wait here, and one for its own end, so what comes after it is
// timed without them.
func (d *daemon) sandboxReady() {
	d.t.Helper()
	const limit = 2 * kernelWait // the shell tool's own default is shorter
	call := map[string]any{"command": "true", "credentials": "none", "timeout": limit.Milliseconds()}
	id := d.tool(tools.ShellToolName, call, toolOpts{timeout: limit})
	if out := shellOutput(d.t, d.result(id, limit)); out.ExitCode != 0 {
		d.t.Fatalf("a credentials-none command that does nothing ended %+v", out)
	}
}

// requireDiesWithTheDaemon SIGKILLs the daemon and checks its credentials-none
// commands go with it. They ignore SIGTERM and write nothing, so only their
// sandbox ends them. started are the ones started before the daemon's last
// swap or revert; one more is started now.
func (d *daemon) requireDiesWithTheDaemon(started ...string) {
	d.t.Helper()
	d.sandboxReady()
	started = append(started, d.silent())
	var procs []journaled
	for _, id := range started {
		j := d.journaled(id)
		if !j.running() {
			d.t.Fatalf("%s is not running: %+v", id, j)
		}
		procs = append(procs, j)
	}
	if err := d.run.process.Kill(); err != nil {
		d.t.Fatal(err)
	}
	d.waitExit()
	for i, j := range procs {
		testkit.Eventually(d.t, started[i]+" ends with the daemon", func() bool { return !j.running() }, testkit.Within(kernelWait))
	}
}

// silent is a credentials-none background process that never ends by itself.
func (d *daemon) silent() string {
	d.t.Helper()
	id := d.background(`trap '' TERM; echo up; exec sleep 3600`, credentialsNone)
	d.waitOutput(id, 1)
	return id
}

// requireSandboxedCross runs several credentials-none background processes,
// calls during, and checks each ran on in its own process and sandbox, and
// that such processes still die with the daemon.
func (d *daemon) requireSandboxedCross(during func()) {
	d.t.Helper()
	d.sandboxReady()
	silent := d.silent()
	type running struct {
		counter
		process string
		child   journaled
		lines   int
	}
	var all []running
	for i := range 4 {
		c := d.counter(fmt.Sprintf("none-%d", i))
		all = append(all, running{counter: c, process: c.sandboxedCounter()})
	}
	for i := range all {
		r := &all[i]
		d.waitOutput(r.process, 5)
		out, _ := d.output(r.process)
		r.child, r.lines = d.journaled(r.process), lineCount(out)
	}

	during()
	for _, r := range all {
		if after := d.journaled(r.process); after != r.child || !after.running() {
			d.t.Fatalf("the process was %+v and is %+v", r.child, after)
		}
		d.waitOutput(r.process, r.lines+20)
	}
	for _, r := range all {
		r.end(r.process) // all at once, so the kernel's part passes once
	}
	for _, r := range all {
		r.requireEnds(r.process, r.child)
	}
	d.requireDiesWithTheDaemon(silent)
}

// Credentials-none background processes run on across a good swap in the same
// sandbox, and still die with the daemon when it is killed.
func TestCredentialsNoneBackgroundProcessCrossesASwap(t *testing.T) {
	slow(t)
	requireSandbox(t)
	d := startDaemon(t, daemonOpts{})
	d.requireSandboxedCross(d.swap)
}

// So it does across a swap that is reverted.
func TestCredentialsNoneBackgroundProcessCrossesARevert(t *testing.T) {
	slow(t)
	requireSandbox(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	d.requireSandboxedCross(func() {
		d.publish(hang)
		d.requireImage(2, oldVersion)
		if !strings.Contains(d.logs(), newVersion+" did not confirm within its deadline") {
			t.Fatal("the watchdog did not revert the new build")
		}
	})
}

// What a build that crashes at its start does. Nothing restarts an
// unsupervised daemon, so it stays down, and the process it was handed ends at
// its next line of output: a crash closes the pipes it writes to. Two starts
// later (a supervisor's, here the test's) the boot-loop guard puts the
// previous build back, which has no exit code for the process.
func TestACrashingBuildTakesTheDaemonDown(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	process := d.counter("crash").background()
	d.waitOutput(process, 5)
	child := d.journaled(process)

	d.publish(crash)
	if code := d.waitExit(); code != 3 {
		t.Fatalf("the daemon exited %d, want the crashing build's 3", code)
	}
	testkit.Eventually(t, "the process ends with its reader", func() bool { return !child.running() })

	d.start()
	if code := d.waitExit(); code != 3 {
		t.Fatalf("the second start exited %d, want 3", code)
	}
	d.start()
	d.requireImage(2, oldVersion)
	if _, meta := d.output(process); meta.Status != "stale" || meta.ExitCode != nil {
		t.Fatalf("the process is %+v, want a stale record with no exit code", meta)
	}
}

// The scenarios below are not supported yet.

// A daemon given its credential with --token comes back too. The exec repeats
// the arguments, and the token was read from stdin, which is at its end.
func TestADaemonStartedWithATokenCrossesASwap(t *testing.T) {
	slow(t)
	notYet(t, "the new image reads --token from a stdin the old one already read, and exits")
	d := startDaemon(t, daemonOpts{token: true})
	d.publish(good)
	d.requireImage(2, newVersion)
}

// shellOutput is a foreground command's result.
func shellOutput(t *testing.T, r *reliantv1.ToolResponse) tools.ShellOutput {
	t.Helper()
	var out tools.ShellOutput
	if err := json.Unmarshal([]byte(r.GetContent()), &out); err != nil {
		t.Fatalf("shell: %v (%v)", r, err)
	}
	return out
}

// foregroundLimit is a foreground command's own time limit, the most the shell
// tool takes (tools.MaxShellTimeout). It covers a swap, its revert and the
// command's end (twice swapWait, and kernelWait), so it cuts none of them off.
const foregroundLimit = 10 * time.Minute

// foreground starts c in the foreground with input added to the call, and
// returns the request, and what runs it, once the command runs.
func (c counter) foreground(input map[string]any) (id string, child journaled) {
	d := c.d
	d.t.Helper()
	started := filepath.Join(d.work, filepath.Base(c.file)+".started")
	call := map[string]any{"command": "touch '" + started + "'; " + c.command(), "timeout": foregroundLimit.Milliseconds()}
	for k, v := range input {
		call[k] = v
	}
	id = d.tool(tools.ShellToolName, call, toolOpts{timeout: foregroundLimit})
	testkit.Eventually(d.t, "the command runs", func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	return id, c.child()
}

// child is the daemon's own child that runs c: its shell, or the init of the
// sandbox that shell is in.
func (c counter) child() journaled {
	d := c.d
	d.t.Helper()
	pid := 0
	for _, p := range d.processes() {
		if cmdline, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p.Pid)); err == nil && bytes.Contains(cmdline, []byte(c.file)) {
			pid = p.Pid
		}
		_ = p.Release()
	}
	for up := pid; up > 1; {
		id, ok := osutil.IdentifyProcess(up)
		if !ok {
			break
		}
		if id.PPID == d.run.pid {
			return identify(d.t, up)
		}
		up = id.PPID
	}
	d.t.Fatalf("no child of the daemon (pid %d) runs %s; found pid %d", d.run.pid, c.file, pid)
	return journaled{}
}

// requireForeground runs c in the foreground with input added to the call,
// calls during while it runs, and checks the daemon still says it is running
// and then sends its one result.
func (c counter) requireForeground(input map[string]any, during func()) {
	d := c.d
	d.t.Helper()
	if input["credentials"] == "none" {
		d.sandboxReady()
	}
	id, child := c.foreground(input)
	during()
	if got := d.status(id); got != toolexec.ToolRequestRunning {
		d.t.Fatalf("tool.status says %q, want %q", got, toolexec.ToolRequestRunning)
	}
	answered := false
	defer func() {
		if !answered {
			d.reportProcess("the command", child)
		}
	}()
	c.stop()
	child.waitExited(d.t, "the command")
	r := d.result(id, time.Minute)
	answered = true
	out := shellOutput(d.t, r)
	if out.ExitCode != counterExit || out.Stderr != "" {
		d.t.Fatalf("the command ended %+v, want exit code %d", out, counterExit)
	}
	requireCounterOutput(d.t, out.Stdout)
	d.requireOneResult(id)
}

// swap publishes a good build and waits for it to serve.
func (d *daemon) swap() {
	d.t.Helper()
	d.publish(good)
	d.requireImage(2, newVersion)
	d.t.Log("gap:", d.gapBefore(2))
}

// A foreground command goes on in the new image, which answers the call: once,
// with every line and the exit code.
func TestForegroundCommandCrossesASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	d.counter("foreground").requireForeground(nil, d.swap)
}

// A machine that is never quiet updates at once when all it runs can cross:
// it waits neither for a quiet moment nor for the bound (an hour here). And
// the calls that arrive all through the swap each run once.
func TestABusyDaemonUpdatesWithoutWaiting(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{installWithin: time.Hour})
	ran := filepath.Join(d.work, "ran")
	d.counter("busy").requireForeground(nil, func() {
		d.publish(good)
		var want []string
		for after := 0; after < 5; {
			name := fmt.Sprintf("call-%d", len(want)+1)
			want = append(want, name)
			if d.askUntilAnswered(tools.ShellToolName, map[string]any{"command": "echo " + name + " >> '" + ran + "'"}) >= 2 {
				after++
			}
		}
		d.requireImage(2, newVersion)
		refused := d.gateway.all(func(r received) bool {
			return r.msg.GetToolResponse().GetErrorCode() == toolexec.ErrorCodeDaemonUpdating
		})
		served := d.gateway.all(func(r received) bool { return r.stream == 2 && r.msg.GetToolResponse() != nil })
		if len(refused) > 0 {
			d.t.Logf("new calls were held for %s", served[0].at.Sub(refused[0].at).Round(time.Millisecond))
		}
		d.t.Log("gap:", d.gapBefore(2), "calls:", len(want))
		got, err := os.ReadFile(ran)
		if err != nil {
			t.Fatal(err)
		}
		if lines := strings.Fields(string(got)); !slices.Equal(lines, want) {
			t.Fatalf("the calls ran %v, want each of %d once, in order", lines, len(want))
		}
	})
}

// A daemon told to stop at any point of an install stops, instead of coming
// back as the new build. The next start runs that build. Until the new image
// has begun to listen for the signal, a tenth of a second after the exec, the
// signal kills it, and what a crash leaves is left; at any other moment the
// stop is a clean one. Unless the disk is slow: nothing interrupts the copying,
// and a daemon that has not stopped after ten seconds ends itself with code 1.
// It is still a stop, but the new build may not be in place yet; the next start
// then installs it again.
func TestAStopDuringAnInstallIsKept(t *testing.T) {
	const copying = "while the binary is copied"
	for name, at := range map[string]func(*daemon) bool{
		copying:                func(d *daemon) bool { return strings.Contains(d.logs(), "swap armed") },
		"as the runtime stops": func(d *daemon) bool { return strings.Contains(d.logs(), "swapped; restarting") },
		"off the gateway":      func(d *daemon) bool { return d.gateway.hasEnded(1) },
	} {
		t.Run(name, func(t *testing.T) {
			slow(t)
			d := startDaemon(t, daemonOpts{})
			child := d.journaled(d.background(`trap '' TERM; exec sleep 3600`, nil))
			d.publish(good)
			for end := time.Now().Add(swapWait); !at(d) && time.Now().Before(end); time.Sleep(100 * time.Microsecond) {
			}
			if err := d.run.process.Signal(syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			code := d.waitExit()
			replaced := strings.Contains(d.logs(), "Replacing the daemon's image")
			forced := name == copying && code == 1 && strings.Contains(d.logs(), "Graceful shutdown did not finish within 10s")
			t.Logf("exit code %d, image replaced: %t, out of time: %t", code, replaced, forced)
			if clean, killed := code == 0, code == -1 && replaced; !clean && !killed && !forced {
				t.Fatalf("the daemon exited %d", code)
			}
			if code == 0 {
				if child.running() {
					t.Fatal("a background process outlived a stopped daemon")
				}
				if _, err := daemonstate.Read(d.dataDir); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("a stopped daemon left its runtime record (%v)", err)
				}
			}
			if forced {
				t.Logf("the background process runs on: %t", child.running())
			}
			d.requireStopped()
			d.start()
			if forced && d.waitStream(2).GetVersion() == oldVersion {
				d.requireImage(3, newVersion)
				return
			}
			d.requireImage(2, newVersion)
		})
	}
}

// And back in the previous image, when the new one is reverted.
func TestForegroundCommandCrossesARevert(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	d.counter("foreground-revert").requireForeground(nil, func() {
		d.publish(hang)
		d.requireImage(2, oldVersion)
	})
}

func requireSandbox(t *testing.T) {
	t.Helper()
	buildOnce(t)
	if err := credsandbox.Available(built.old); err != nil {
		t.Skipf("this machine refuses the credential sandbox: %v", err)
	}
}

func TestCredentialsNoneCommandCrossesASwap(t *testing.T) {
	slow(t)
	requireSandbox(t)
	d := startDaemon(t, daemonOpts{})
	d.counter("credentials-none").requireForeground(credentialsNone, d.swap)
}

func TestCredentialsNoneCommandCrossesARevert(t *testing.T) {
	slow(t)
	requireSandbox(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	d.counter("credentials-none-revert").requireForeground(credentialsNone, func() {
		d.publish(hang)
		d.requireImage(2, oldVersion)
	})
}

// A terminal that an org's policy starts without credentials.
func TestCredentialsNoneTerminalCrossesASwap(t *testing.T) {
	slow(t)
	requireSandbox(t)
	d := startDaemon(t, daemonOpts{})
	d.requireTerminalOf(map[string]any{"org_id": "org-selfupdate-e2e", "credentials": "none"}, d.swap, 2)
}

// A shell_wait goes on in the new image, and learns the exit code.
func TestShellWaitCrossesASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	c := d.counter("wait")
	process := c.background()
	id := d.tool(tools.ShellWaitToolName, map[string]any{"process_id": process, "timeout_seconds": 280}, toolOpts{})

	d.publish(good)
	d.requireImage(2, newVersion)
	if got := d.status(id); got != toolexec.ToolRequestRunning {
		t.Fatalf("tool.status on the new stream says %q, want %q", got, toolexec.ToolRequestRunning)
	}
	c.stop()
	if meta := waitMetadata(t, d.result(id, time.Minute)); meta.ExitCode == nil || *meta.ExitCode != counterExit || meta.TimedOut {
		t.Fatalf("shell_wait answered %+v, want exit code %d", meta, counterExit)
	}
	d.requireOneResult(id)
}

// The new image waits only what was left of a shell_wait's time.
func TestShellWaitKeepsItsDeadlineAcrossASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	process := d.counter("deadline").background()

	// How long a swap takes is up to the machine, so several waits run, and the
	// one judged is the first whose time is not up when the new image serves.
	// The last outlasts swapWait: a swap that waited for the shell_waits to end
	// would not come within it, and requireImage fails.
	budgets := []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, swapWait + time.Minute}
	ids := make([]string, len(budgets))
	sent := time.Now()
	for i, budget := range budgets {
		ids[i] = d.tool(tools.ShellWaitToolName, map[string]any{"process_id": process, "timeout_seconds": int(budget.Seconds())}, toolOpts{})
	}

	d.publish(good)
	d.requireImage(2, newVersion)
	registered := d.gateway.all(func(r received) bool { return r.stream == 2 })[0].at
	judged := slices.IndexFunc(budgets, func(budget time.Duration) bool { return registered.Sub(sent) < budget })
	if judged < 0 {
		t.Fatalf("the new image registered %s after the waits began, longer than all of them", registered.Sub(sent))
	}
	budget := budgets[judged]
	r := d.wait(fmt.Sprintf("the result of the shell_wait of %s", budget), budget+time.Minute, isResultOf(ids[judged]))
	if meta := waitMetadata(t, r.msg.GetToolResponse()); r.stream != 2 || !meta.TimedOut || meta.HasExited {
		t.Fatalf("the shell_wait of %s answered %+v on stream %d, want still running at its deadline, on stream 2", budget, meta, r.stream)
	}
	// A wait started over in the new image would end budget after the old one
	// left the gateway, or later.
	old := d.gateway.all(func(r received) bool { return r.stream == 1 })
	if left := old[len(old)-1].at; !r.at.Before(left.Add(budget)) {
		t.Fatalf("shell_wait answered %s after the old image left: it started its %s over", r.at.Sub(left), budget)
	}
}

// terminalText is everything a terminal session printed, on every stream, and
// what of it came on stream n.
func (d *daemon) terminalText(session string, n int) (all, on string) {
	var whole, part strings.Builder
	for _, r := range d.gateway.all(func(r received) bool { return r.msg.GetTerminalOutput().GetSessionId() == session }) {
		whole.Write(r.msg.GetTerminalOutput().GetData())
		if r.stream == n {
			part.Write(r.msg.GetTerminalOutput().GetData())
		}
	}
	return whole.String(), part.String()
}

// requireTerminal runs a counter in a terminal, calls during, subscribes to
// the session again and checks that the same shell goes on, on stream n: no
// byte of the counter's output lost, repeated or reordered, its environment,
// window size and exit intact.
func (d *daemon) requireTerminal(during func(), n int) {
	d.t.Helper()
	d.requireTerminalOf(nil, during, n)
}

// requireTerminalOf is requireTerminal for a terminal under an org's policy:
// one without credentials, unless it is nil.
func (d *daemon) requireTerminalOf(policy map[string]any, during func(), n int) {
	d.t.Helper()
	if policy != nil {
		d.sandboxReady()
	}
	var session struct {
		ID  string `json:"session_id"`
		PID int    `json:"pid"`
	}
	if err := json.Unmarshal(d.command("terminal.create", map[string]any{"working_dir": d.work, "org_policy": policy}), &session); err != nil {
		d.t.Fatal(err)
	}
	shell := identify(d.t, session.PID)
	d.terminalSubscribe(session.ID)
	c := d.counter("terminal")
	printed := func(n int, want string) {
		d.t.Helper()
		testkit.Eventually(d.t, fmt.Sprintf("the terminal prints %q on stream %d", want, n), func() bool {
			_, on := d.terminalText(session.ID, n)
			return strings.Contains(on, want)
		})
	}
	// Without echo, and in a subshell: its exit is not the shell's.
	d.terminalInput(session.ID, "stty -echo; PS1=; export KEPT=yes; echo start-$((1+1))\n")
	printed(1, "start-2")
	d.terminalInput(session.ID, "("+c.command()+"); echo exit-$?\n")
	printed(1, "line 5\r\n")

	during()
	d.terminalSubscribe(session.ID)
	_, on := d.terminalText(session.ID, n)
	seen := lineCount(on)
	testkit.Eventually(d.t, "the terminal counts on", func() bool {
		_, on := d.terminalText(session.ID, n)
		return lineCount(on) >= seen+20
	})
	c.stop()
	printed(n, fmt.Sprintf("exit-%d\r\n", counterExit))
	all, _ := d.terminalText(session.ID, n)
	from, to := strings.Index(all, "line 1\r\n"), strings.LastIndex(all, "exit-")
	if from < 0 || to < from {
		d.t.Fatalf("the terminal printed %q", all)
	}
	requireCounterOutput(d.t, strings.ReplaceAll(all[from:to], "\r\n", "\n"))

	d.gateway.send(d.t, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_TerminalResize{
		TerminalResize: &reliantv1.TerminalResizeMessage{SessionId: session.ID, Cols: 101, Rows: 33},
	}})
	pid, want := "pid-$$", fmt.Sprintf("pid-%d", session.PID)
	if policy != nil { // in a PID namespace of its own, and without the credential
		pid = fmt.Sprintf(`ppid-$PPID-$([ -e '%s' ]; echo $?)`, filepath.Join(d.home, ".reliant", "daemon.json"))
		want = "ppid-1-1"
	}
	d.terminalInput(session.ID, "echo $KEPT $PWD "+pid+" $(stty size)\n")
	printed(n, fmt.Sprintf("yes %s %s 33 101\r\n", d.work, want))
	d.terminalInput(session.ID, "exit 3\n")
	shell.waitExited(d.t, "the terminal's shell")
	event := d.wait("the terminal's end", testkit.DefaultWaitTimeout, func(r received) bool {
		return r.msg.GetTerminalSessionEvent().GetSessionId() == session.ID
	})
	if e := event.msg.GetTerminalSessionEvent(); event.stream != n || e.GetEventType() != reliantv1.TerminalSessionEvent_EVENT_TYPE_CLOSED {
		d.t.Fatalf("the shell's exit was reported as %v on stream %d", e, event.stream)
	}
}

// A terminal session keeps its id and its shell across a good swap, and a new
// subscribe goes on where the last output ended.
func TestTerminalCrossesASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	d.requireTerminal(d.swap, 2)
}

// It comes back from a build that is reverted.
func TestTerminalComesBackAtARevert(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	d.requireTerminal(func() {
		d.publish(hang)
		d.requireImage(2, oldVersion)
		if !strings.Contains(d.logs(), newVersion+" did not confirm within its deadline") {
			t.Fatal("the watchdog did not revert the new build")
		}
	}, 2)
}

// It goes on in the same process when the new build cannot be exec'd.
func TestTerminalGoesOnAfterAFailedExec(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	d.requireTerminal(func() {
		d.publish(noexec)
		d.requireImage(2, oldVersion)
	}, 2)
}
