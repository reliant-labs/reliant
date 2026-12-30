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

// An ordinary stop ends the commands of the calls in flight, a tool call's and an
// exec.run's, and the next start answers for the tool call.
func TestAStopEndsTheRunningCalls(t *testing.T) {
	slow(t)
	d := startDaemon(t, daemonOpts{})
	limit := int(foregroundLimit.Milliseconds())
	// They print nothing: one that does ends by itself once nobody reads it.
	silent := func(c counter) string { return "touch '" + c.file + ".started'; " + testcmd.Until("[ -e "+c.file+" ]") }
	child := func(c counter) journaled {
		testkit.Eventually(t, "the command runs", func() bool {
			_, err := os.Stat(c.file + ".started")
			return err == nil
		})
		return c.child()
	}

	tool, exec := d.counter("tool"), d.counter("exec")
	id := d.tool(tools.ShellToolName, map[string]any{"command": silent(tool), "timeout": limit}, toolOpts{timeout: foregroundLimit})
	payload, err := json.Marshal(daemonapi.RunCommandRequest{Command: silent(exec), WorkingDir: d.work, TimeoutMs: limit})
	if err != nil {
		t.Fatal(err)
	}
	run := commandMessage(d.gateway.requestID("command"), "exec.run", payload)
	run.GetDaemonCommand().TimeoutMs = int32(limit)
	d.gateway.send(t, run)
	commands := map[string]journaled{"the tool call's command": child(tool), "exec.run's command": child(exec)}

	if err := d.run.process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := d.waitExit(); code != 0 {
		t.Fatalf("the daemon exited %d", code)
	}
	if strings.Contains(d.logs(), "Graceful shutdown did not finish") {
		t.Fatal("the stop ran out of time")
	}
	for what, c := range commands {
		testkit.Eventually(t, what+" ends with the daemon", func() bool { return !c.running() })
	}

	d.start()
	d.waitStream(2)
	if r := d.result(id, testkit.DefaultWaitTimeout); r.GetSuccess() || r.GetErrorCode() != toolexec.ErrorCodeDaemonRestarted {
		t.Fatalf("the call was answered %q (success: %t), want %q", r.GetErrorCode(), r.GetSuccess(), toolexec.ErrorCodeDaemonRestarted)
	}
	d.requireOneResult(id)
}
