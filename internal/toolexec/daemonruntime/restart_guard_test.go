// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	llmtools "github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// chatCalls counts each chat's running calls and forgets a chat whose calls
// all ended; an end called twice counts once.
func TestChatCallsCountsPerChat(t *testing.T) {
	var c chatCalls
	endA1 := c.begin("chat-a")
	endA2 := c.begin("chat-a")
	endB := c.begin("chat-b")
	c.begin("")() // no chat: not counted

	assert.Equal(t, []daemonstate.ChatCalls{{ChatID: "chat-a", Calls: 2}, {ChatID: "chat-b", Calls: 1}}, c.others(""))
	assert.Equal(t, []daemonstate.ChatCalls{{ChatID: "chat-b", Calls: 1}}, c.others("chat-a"), "the requesting chat is not counted")

	endA1()
	endA1()
	assert.Equal(t, []daemonstate.ChatCalls{{ChatID: "chat-a", Calls: 1}, {ChatID: "chat-b", Calls: 1}}, c.others(""))
	endA2()
	endB()
	assert.Empty(t, c.others(""))
}

// ovh-build-1, 2026-12-10: an agent's restart paused 14 other chats for 7
// minutes. The daemon refuses an owner's restart while other chats have tool
// calls running, records them for the CLI, and keeps serving.
func TestOwnerRestartRefusedWhileOtherChatsRun(t *testing.T) {
	d, dataDir, stopped := personsTestDaemon(t, time.Hour)
	defer d.chatCalls.begin("chat-other")()
	defer d.chatCalls.begin("chat-mine")()

	d.ownerRestartRequested(context.Background(), daemonstate.RestartRequest{ID: "req-1", Drain: true, FromChat: "chat-mine"})

	assert.False(t, d.upgrade.refusing(), "no drain: new tool calls still run")
	assert.Nil(t, d.upgrade.heartbeatStatus(0), "the gateway hears nothing: the machine is not restarting")
	assert.False(t, stopped.Load())
	rec, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	require.NotNil(t, rec.Upgrade)
	assert.Equal(t, daemonstate.UpgradeRefused, rec.Upgrade.State)
	assert.Equal(t, "req-1", rec.Upgrade.RequestID, "the CLI's acknowledgement")
	assert.Equal(t, []daemonstate.ChatCalls{{ChatID: "chat-other", Calls: 1}}, rec.Upgrade.Chats, "the requesting chat's own call does not count")
	assert.Contains(t, rec.Upgrade.Detail, "--interrupting-chats")
	assert.True(t, rec.RestartGuard, "the record says this daemon guards restarts")
}

// Hold the accepted execution before dispatch, without relying on scheduling.
func TestOwnerRestartRefusedBeforeAcceptedToolStarts(t *testing.T) {
	d, dataDir, stopped := personsTestDaemon(t, time.Hour)
	s := useTestSession(d, 16)
	run := d.prepareToolRequest(s, &reliantv1.ToolRequest{
		RequestId: "accepted", ToolName: "unknown-test-tool", ContextJson: `{"chat_id":"chat-other"}`,
	})
	require.NotNil(t, run)
	assert.Equal(t, []daemonstate.ChatCalls{{ChatID: "chat-other", Calls: 1}}, d.chatCalls.others(""))
	d.ownerRestartRequested(context.Background(), daemonstate.RestartRequest{ID: "before-dispatch", Drain: true})
	assert.False(t, d.upgrade.refusing())
	assert.False(t, stopped.Load())
	rec, err := daemonstate.Read(dataDir)
	require.NoError(t, err)
	require.NotNil(t, rec.Upgrade)
	assert.Equal(t, daemonstate.UpgradeRefused, rec.Upgrade.State)
	run()
	assert.Empty(t, d.chatCalls.others(""), "completion releases the admission")
}

// The requesting chat's own calls alone do not stop it, and a request that
// accepts pausing the others drains.
func TestOwnerRestartGuardAdmits(t *testing.T) {
	for name, tc := range map[string]struct {
		running string
		req     daemonstate.RestartRequest
	}{
		"only the requesting chat": {"chat-mine", daemonstate.RestartRequest{ID: "req-1", Drain: true, FromChat: "chat-mine"}},
		"interrupting chats":       {"chat-other", daemonstate.RestartRequest{ID: "req-1", Drain: true, InterruptChats: true}},
	} {
		t.Run(name, func(t *testing.T) {
			d, _, _ := personsTestDaemon(t, time.Hour)
			end := d.chatCalls.begin(tc.running)
			defer end()
			probe := probeDrain(d)
			ctx, cancel := context.WithCancel(context.Background())
			// The drain writes the record until it returns: wait for it
			// before t.TempDir removes the directory (cleanups run LIFO).
			t.Cleanup(func() { cancel(); probe.waitForReturn(t) })
			d.ownerRestartRequested(ctx, tc.req)
			assert.True(t, d.upgrade.refusing(), "draining")
		})
	}
}

// A bare signal carries no InterruptChats: guarded like any request.
func TestBareRestartSignalIsGuarded(t *testing.T) {
	d, dataDir, _ := personsTestDaemon(t, time.Hour)
	defer d.chatCalls.begin("chat-other")()
	signals := watchRestartRequests(t, d, dataDir)

	signals <- os.Interrupt
	require.Eventually(t, func() bool {
		rec, err := daemonstate.Read(dataDir)
		return err == nil && rec.Upgrade != nil && rec.Upgrade.State == daemonstate.UpgradeRefused
	}, 5*time.Second, time.Millisecond)
	assert.False(t, d.upgrade.refusing())
}

// The CLI reads the chat a command runs in from the variable every chat
// command carries.
func TestChatIDEnvIsTheShellsVariable(t *testing.T) {
	assert.Equal(t, llmtools.ChatIDEnv, daemonstate.ChatIDEnv)
}
