// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/terminal"
)

// dialingDaemon is openTerminal on a daemon that dials the gateway.
func dialingDaemon(t *testing.T) (*daemonClient, *terminal.Manager, string) {
	t.Helper()
	d, tm, id := openTerminal(t)
	d.bootCfg.ServerMode = false
	t.Cleanup(func() {
		keptTerminals.Store(nil)
		hotswap.SetOwner(hotswap.KindTerminal, terminal.NewManager())
	})
	return d, tm, id
}

func hasSession(tm *terminal.Manager, id string) bool {
	_, ok := tm.GetSession(id)
	return ok
}

// A runtime that stops for a self-update leaves its terminals running, and the
// next one of this process, after an exec that failed, serves them: the same
// session, with what was printed between.
func TestTerminalsOutliveASelfUpdateExit(t *testing.T) {
	d, tm, id := dialingDaemon(t)
	first := connectTerminalStream(t, d)
	first.subscribe(t, d, id)
	require.NoError(t, tm.Write(id, []byte("echo one-$((1+1))\n")))
	sees(t, first, "one-2")

	d.upgrade.selfUpdateExit()
	tm.StopInput() // as the session's end does
	d.stopAllStreams(true)
	require.True(t, hasSession(tm, id))

	installTerminals(false)
	require.Same(t, tm, terminalManager())
	next := newTestDaemonClient("d", "u")
	second := connectTerminalStream(t, next)
	second.subscribe(t, next, id)
	require.NoError(t, tm.Write(id, []byte("echo two-$((1+1))\n")))
	sees(t, second, "two-2")
}

// Every other exit ends them: a stop, an upgrade the platform asked for, the
// gateway refusing the daemon, and any exit of a daemon the gateway dials.
func TestTerminalsEndWithEveryOtherExit(t *testing.T) {
	for name, exit := range map[string]func(*daemonClient){
		"a stop":             func(d *daemonClient) { d.stopAllStreams(true) },
		"a platform upgrade": func(d *daemonClient) { d.upgrade.upgradeExit(); d.stopAllStreams(true) },
		"a refusal":          func(d *daemonClient) { d.stopAllStreams(false) },
		"server mode": func(d *daemonClient) {
			d.bootCfg.ServerMode = true
			d.upgrade.selfUpdateExit()
			d.stopAllStreams(true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, tm, id := dialingDaemon(t)
			exit(d)
			require.False(t, hasSession(tm, id))
			require.Nil(t, keptTerminals.Load())
		})
	}
}

// ack is the gateway accepting the stream's registration.
func (s *terminalStream) ack(t *testing.T, d *daemonClient) {
	t.Helper()
	require.NoError(t, d.handleServerMessage(context.Background(), s.gatewaySession, &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_RegistrationAck{RegistrationAck: &reliantv1.RegistrationAck{}},
	}))
}

// A session nobody comes back to after a swap is closed, once a registered
// stream has waited for it. One that was subscribed is not, nor is one that
// crossed no swap, subscribed or not.
func TestAbandonedTerminalsAreClosedAfterASwap(t *testing.T) {
	d, tm, abandoned := dialingDaemon(t)
	create := func() string {
		s, err := tm.CreateSession(t.TempDir(), "")
		require.NoError(t, err)
		return s.ID
	}
	back := create()
	d.upgrade.selfUpdateExit()
	d.stopAllStreams(true)
	installTerminals(false)
	fresh := create()

	next := newTestDaemonClient("d", "u")
	next.terminalClaimWait = 300 * time.Millisecond
	s := &terminalStream{gatewaySession: newGatewaySession()}
	go s.runSender(s)
	t.Cleanup(s.end)
	s.ack(t, next)
	s.subscribe(t, next, back)
	require.True(t, hasSession(tm, abandoned), "closed before anybody could subscribe")
	testkit.Eventually(t, "the abandoned session is closed", func() bool { return !hasSession(tm, abandoned) })
	require.True(t, hasSession(tm, back))
	require.True(t, hasSession(tm, fresh))
}

// A stream that ends before the wait is over closes nothing: the next one
// waits again.
func TestAbandonedTerminalsWaitForAStreamThatLasts(t *testing.T) {
	d, tm, id := dialingDaemon(t)
	d.upgrade.selfUpdateExit()
	d.stopAllStreams(true)
	installTerminals(false)

	next := newTestDaemonClient("d", "u")
	next.terminalClaimWait = 100 * time.Millisecond
	s := &terminalStream{gatewaySession: newGatewaySession()}
	go s.runSender(s)
	s.ack(t, next)
	s.end()
	require.Never(t, func() bool { return !hasSession(tm, id) }, 400*time.Millisecond, 10*time.Millisecond)
}

// Input for a program that does not read its terminal waits, on the goroutine
// that reads the gateway stream. Stopping the daemon ends the wait.
func TestStoppingEndsInputNobodyReads(t *testing.T) {
	_, tm, id := dialingDaemon(t)
	marker := t.TempDir() + "/ran"
	require.NoError(t, tm.Write(id, []byte("stty raw -echo; : > "+marker+"; exec sleep 60\n")))
	testkit.Eventually(t, "the program runs", func() bool { return fileIsThere(marker) })
	wrote := make(chan error, 1)
	go func() { wrote <- tm.Write(id, bytes.Repeat([]byte("x"), 1<<20)) }()
	select {
	case err := <-wrote:
		t.Fatalf("a megabyte nobody reads was taken: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	tm.StopInput()
	require.Error(t, testkit.Receive(t, "the write's end", wrote))
	require.Error(t, tm.Write(id, []byte("x")))
	tm.Resume()
}
