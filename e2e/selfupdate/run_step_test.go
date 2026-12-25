// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/toolexec"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A workflow run step across an update. The request is the one a worker sends
// for a run node; the worker itself is not run here.

// runStep is a run step's command under way. It prints what a workflow may
// parse, before, during and after an update: carriage returns, a character
// with one byte before the update and one after, and an end without a newline.
type runStep struct {
	counter
	id      string
	request *reliantv1.ServerMessage
	child   journaled
}

const (
	stepLines  = 8000
	stepStderr = "warn\rcafé, no newline"
)

func (d *daemon) runStep(name string) runStep {
	d.t.Helper()
	s := runStep{counter: d.counter(name)}
	command := fmt.Sprintf(`echo $$ >> '%[1]s.pids'; seq 1 %[2]d; printf 'crlf\r\n'; printf 'warn\rcaf\303' >&2; touch '%[1]s.started'
i=0; while { [ $i = 0 ] || [ ! -e '%[1]s' ]; } && [ $i -lt 3000 ]; do i=$((i+1)); sleep 0.1; printf 'tick %%d\r' $i; done
printf '\251, no newline' >&2; printf 'end %%d' $i; exit %[3]d`, s.file, stepLines, counterExit)
	s.request = d.toolRequest(tools.ShellToolName, map[string]any{"command": command, "timeout": 300_000}, toolOpts{})
	req := s.request.GetToolRequest()
	var callContext map[string]any
	if err := json.Unmarshal([]byte(req.GetContextJson()), &callContext); err != nil {
		d.t.Fatal(err)
	}
	callContext[toolexec.RunStepContextKey] = true
	callContext[toolexec.RunWorkDirContextKey] = d.work
	raw, err := json.Marshal(callContext)
	if err != nil {
		d.t.Fatal(err)
	}
	s.id = activitytypes.RunStepRequestID("workflow-selfupdate-e2e", "run", name)
	req.RequestId, req.ToolCallId, req.ContextJson = s.id, "", string(raw)
	d.gateway.send(d.t, s.request)
	testkit.Eventually(d.t, "the step runs", func() bool {
		_, err := os.Stat(s.file + ".started")
		return err == nil
	})
	pid, err := strconv.Atoi(s.started()[0])
	if err != nil {
		d.t.Fatal(err)
	}
	id, ok := osutil.IdentifyProcess(pid)
	if !ok {
		d.t.Fatal("the step's command is gone")
	}
	s.child = journaled{PID: pid, StartTicks: id.Start}
	return s
}

// started is the pid of each start of the command.
func (s runStep) started() []string {
	s.d.t.Helper()
	b, err := os.ReadFile(s.file + ".pids")
	if err != nil {
		s.d.t.Fatal(err)
	}
	return strings.Fields(string(b))
}

// requireStep runs a step, calls during while it runs, and checks that the
// same command goes on and that its one result has every byte it printed.
func (d *daemon) requireStep(name string, during func()) {
	d.t.Helper()
	d.runStep(name).requireResult(during)
}

func (s runStep) requireResult(during func()) {
	d := s.d
	d.t.Helper()
	during()
	if got := d.status(s.id); got != toolexec.ToolRequestRunning {
		d.t.Fatalf("tool.status says %q, want %q", got, toolexec.ToolRequestRunning)
	}
	if !s.child.running() {
		d.t.Fatal("the step's command did not go on")
	}
	s.stop()
	r := d.result(s.id, time.Minute)
	out := shellOutput(d.t, r)
	if !r.GetSuccess() || out.ExitCode != counterExit {
		d.t.Fatalf("the step ended with exit code %d (%s), want %d", out.ExitCode, r.GetErrorCode(), counterExit)
	}
	_, end, _ := strings.Cut(out.Stdout, "\rend ")
	ticks, err := strconv.Atoi(end)
	if err != nil {
		d.t.Fatalf("the output does not end with the number of ticks: %q", out.Stdout[max(0, len(out.Stdout)-80):])
	}
	var want strings.Builder
	for i := range stepLines {
		fmt.Fprintf(&want, "%d\n", i+1)
	}
	want.WriteString("crlf\r\n")
	for i := range ticks {
		fmt.Fprintf(&want, "tick %d\r", i+1)
	}
	fmt.Fprintf(&want, "end %d", ticks)
	requireSameBytes(d.t, "stdout", out.Stdout, want.String())
	requireSameBytes(d.t, "stderr", out.Stderr, stepStderr)
	d.requireOneResult(s.id)
	if n := len(s.started()); n != 1 {
		d.t.Fatalf("the step's command ran %d times", n)
	}
}

func requireSameBytes(t *testing.T, name, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	i := 0
	for i < min(len(got), len(want)) && got[i] == want[i] {
		i++
	}
	around := func(s string) string { return s[max(0, min(i, len(s))-20):min(len(s), i+20)] }
	t.Fatalf("%s is %d bytes, want %d; they differ from byte %d: %q, want %q", name, len(got), len(want), i, around(got), around(want))
}

// The same without an update: what fails below is the update.
func TestRunStepWithoutASwap(t *testing.T) {
	slow(t)
	startDaemon(t, daemonOpts{}).requireStep("step", func() {})
}

func TestRunStepCrossesASwap(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	d.requireStep("step-swap", d.swap)
}

func TestRunStepCrossesARevert(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: 3 * time.Second})
	d.requireStep("step-revert", func() {
		d.publish(hang)
		d.requireImage(2, oldVersion)
	})
}

// swapUnconfirmed installs the new build, which serves but cannot record that
// it does: its state directory is read-only from its registration on. The
// watchdog reverts it once recordable is called and confirmWithin has passed.
func (d *daemon) swapUnconfirmed() (recordable func()) {
	d.t.Helper()
	if os.Geteuid() == 0 {
		d.t.Skip("root writes to a read-only directory")
	}
	state := filepath.Join(d.home, ".reliant", "upgrade")
	chmod := func(mode os.FileMode) {
		if err := os.Chmod(state, mode); err != nil {
			d.t.Error(err)
		}
	}
	d.gateway.mu.Lock()
	d.gateway.accept = func(version string) {
		if version == newVersion {
			d.gateway.accept = nil
			chmod(0o500)
		}
	}
	d.gateway.mu.Unlock()
	d.t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	d.publish(good)
	d.requireImage(2, newVersion)
	testkit.Eventually(d.t, "the new build cannot confirm itself", func() bool {
		return strings.Contains(d.logs(), "Could not record that the updated daemon started")
	})
	return func() { chmod(0o700) }
}

// unconfirmedFor is how long a build that serves unconfirmed runs: long enough
// to start a step in it on a busy machine.
const unconfirmedFor = 45 * time.Second

// A step that a build started before it was reverted goes on in the previous
// one.
func TestRunStepStartedInARevertedBuildGoesOn(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: unconfirmedFor})
	recordable := d.swapUnconfirmed()
	d.requireStep("step-late", func() {
		recordable()
		d.requireImage(3, oldVersion)
	})
}

// beforeRunningCallsCross is main before running tool calls crossed an update
// (#5119). It hands over background processes (#5112).
const beforeRunningCallsCross = "98e0dd7794a49f6e08b82c84434b5715ff107d5b"

// buildBefore builds commit's source, from this checkout's history.
func buildBefore(t *testing.T, commit string) string {
	t.Helper()
	if out, err := exec.Command("git", "-C", "../..", "cat-file", "-e", commit+"^{commit}").CombinedOutput(); err != nil {
		t.Skipf("this checkout's history does not have %s: %v %s", commit, err, out)
	}
	dir := t.TempDir()
	source, tarball := filepath.Join(dir, "source"), filepath.Join(dir, "source.tar")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"git", "-C", "../..", "archive", "-o", tarball, commit, "--", ".", ":(exclude)frontends", ":(exclude)docs", ":(exclude)research"},
		{"tar", "-xf", tarball, "-C", source},
	} {
		if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	bin := filepath.Join(dir, "reliant")
	if err := build(source, oldVersion, bin); err != nil {
		t.Fatal(err)
	}
	return bin
}

// A build that takes over no calls cannot go on with the step: its command is
// stopped, and the worker is told that its outcome is unknown, never that it
// succeeded. The step does not run again when its request comes again.
func TestRunStepIsInterruptedByARevertToAnOlderBuild(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{confirmWithin: unconfirmedFor, installed: buildBefore(t, beforeRunningCallsCross)})
	recordable := d.swapUnconfirmed()
	s := d.runStep("step-older")
	recordable()
	d.requireImage(3, oldVersion)

	d.result(s.id, time.Minute)
	testkit.Eventually(t, "the step's command is gone", func() bool { return !s.child.running() })
	before := len(d.gateway.all(isResultOf(s.id)))
	d.gateway.send(t, s.request)
	testkit.Eventually(t, "the request that came again is answered", func() bool {
		return len(d.gateway.all(isResultOf(s.id))) > before
	})
	for _, r := range d.gateway.all(isResultOf(s.id)) {
		if resp := r.msg.GetToolResponse(); resp.GetSuccess() || resp.GetErrorCode() != toolexec.ErrorCodeDaemonRestarted {
			t.Fatalf("the interrupted step was answered %v, want %s", resp, toolexec.ErrorCodeDaemonRestarted)
		}
	}
	if n := len(s.started()); n != 1 {
		t.Fatalf("the step's command ran %d times", n)
	}
}
