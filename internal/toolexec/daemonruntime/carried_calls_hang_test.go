// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package daemonruntime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// A call whose goroutine hangs does not hold up what follows a failed exec, and
// its late end does not touch the call that took its place.
func TestAFailedExecDoesNotWaitForACallThatHangs(t *testing.T) {
	wait := callEndWait
	callEndWait = 200 * time.Millisecond
	t.Cleanup(func() { callEndWait = wait })
	d := carryingDaemon(t, t.TempDir())
	req := &reliantv1.ToolRequest{RequestId: "req-1", ToolCallId: "toolu_req-1", ToolName: tools.ShellWaitToolName,
		ToolInput: `{"process_id":"none"}`, TimeoutMs: 60_000}
	d.results.start("req-1")
	hangs := d.registerCall(nil, req, daemon.ResumeCarry(time.Now(), nil)) // never run

	procs, takeBack := d.HandOff(true)
	require.Len(t, procs, 1)
	back := make(chan struct{})
	go func() { defer close(back); takeBack() }()
	testkit.Receive(t, "the calls to be taken back", back)
	require.True(t, heldResponse(t, d, "req-1").GetIsError(), "it ran again, and there is no such process")
	testkit.Eventually(t, "no call is left", func() bool { return len(d.calls.all()) == 0 })

	cancelled := false
	d.registerCancel("req-1", func() { cancelled = true })
	d.closeCall(hangs)
	d.cancelToolExecution("req-1")
	require.True(t, cancelled)
}
