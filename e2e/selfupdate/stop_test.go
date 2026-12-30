// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"encoding/json"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"

	daemonapi "github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/testcmd"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// silentCalls are a shell call and an exec.run whose commands print nothing: one
// that prints ends by itself once nobody reads it.
type silentCalls struct {
	id         string  // the shell call's request
	tool, exec counter // stop lets their commands end by themselves
	commands   map[string]journaled
}

// silentCalls makes the two calls and returns once their commands run.
func (d *daemon) silentCalls() silentCalls {
	d.t.Helper()
	limit := int(foregroundLimit.Milliseconds())
	silent := func(c counter) string { return "touch '" + c.file + ".started'; " + testcmd.Until("[ -e "+c.file+" ]") }
	child := func(c counter) journaled {
		testkit.Eventually(d.t, "the command runs", func() bool {
			_, err := os.Stat(c.file + ".started")
			return err == nil
		})
		return c.child()
	}

	s := silentCalls{tool: d.counter("tool"), exec: d.counter("exec")}
	s.id = d.tool(tools.ShellToolName, map[string]any{"command": silent(s.tool), "timeout": limit}, toolOpts{timeout: foregroundLimit})
	payload, err := json.Marshal(daemonapi.RunCommandRequest{Command: silent(s.exec), WorkingDir: d.work, TimeoutMs: limit})
	if err != nil {
		d.t.Fatal(err)
	}
	run := commandMessage(d.gateway.requestID("command"), "exec.run", payload)
	run.GetDaemonCommand().TimeoutMs = int32(limit)
	d.gateway.send(d.t, run)
	s.commands = map[string]journaled{"the tool call's command": child(s.tool), "exec.run's command": child(s.exec)}
	return s
}

// requireInterrupted checks that the shell call id got one answer: its daemon
// restarted.
func (d *daemon) requireInterrupted(id string) {
	d.t.Helper()
	if r := d.result(id, testkit.DefaultWaitTimeout); r.GetSuccess() || r.GetErrorCode() != toolexec.ErrorCodeDaemonRestarted {
		d.t.Fatalf("the call was answered %q (success: %t), want %q", r.GetErrorCode(), r.GetSuccess(), toolexec.ErrorCodeDaemonRestarted)
	}
	d.requireOneResult(id)
}

// stop is an ordinary stop, which ends in time.
func (d *daemon) stop() {
	d.t.Helper()
	if err := d.run.process.Signal(syscall.SIGTERM); err != nil {
		d.t.Fatal(err)
	}
	if code := d.waitExit(); code != 0 {
		d.t.Fatalf("the daemon exited %d", code)
	}
	if strings.Contains(d.logs(), "Graceful shutdown did not finish") {
		d.t.Fatal("the stop ran out of time")
	}
}

// An ordinary stop ends the commands of the calls in flight, a tool call's and an
// exec.run's, and the next start answers for the tool call.
func TestAStopEndsTheRunningCalls(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	calls := d.silentCalls()

	d.stop()
	for what, c := range calls.commands {
		testkit.Eventually(t, what+" ends with the daemon", func() bool { return !c.running() })
	}

	d.start()
	d.waitStream(2)
	d.requireInterrupted(calls.id)
}

// A daemon whose stored sign-in is denied permission waits for another and goes
// on in the same process. That ends the commands of the calls in flight, which
// its next runtime does not know, and not the background commands.
func TestADeniedSignInEndsTheRunningCalls(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	calls := d.silentCalls()
	background := d.journaled(d.background(testcmd.Idle(), nil))
	image := d.pid()

	d.gateway.denyNext(t)
	testkit.Eventually(t, "the daemon waits for a sign-in", func() bool {
		return strings.Contains(d.logs(), "waiting for sign-in...")
	}, testkit.Within(swapWait))
	for what, c := range calls.commands {
		testkit.Eventually(t, what+" ends with the denied sign-in", func() bool { return !c.running() })
	}
	d.signIn()
	d.waitStream(2)

	d.requireInterrupted(calls.id)
	if !background.running() {
		t.Error("the background command ended with the denied sign-in")
	}
	if r := d.result(d.tool(tools.ShellToolName, map[string]any{"command": "echo again"}, toolOpts{}), testkit.DefaultWaitTimeout); !r.GetSuccess() || !strings.Contains(r.GetContent(), "again") {
		t.Fatalf("a call after the new sign-in was answered %v", r)
	}

	// A command that still ran would end by itself now, and its result would go
	// out after the next start: a second answer.
	calls.tool.stop()
	calls.exec.stop()
	for what, c := range calls.commands {
		testkit.Eventually(t, what+" is over", func() bool { return !c.running() })
	}
	if now := d.pid(); now != image {
		t.Fatalf("the daemon is process %d, was %d", now, image)
	}
	d.stop()
	testkit.Eventually(t, "the background command ends with the daemon", func() bool { return !background.running() })
	d.start()
	d.waitStream(3)
	d.requireInterrupted(calls.id)
}
