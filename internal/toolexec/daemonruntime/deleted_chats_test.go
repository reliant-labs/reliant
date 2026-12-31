// Copyright (c) 2026 Reliant Labs
//go:build !windows

package daemonruntime

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

// The heartbeat names the chat of a running command. A gateway that says
// nothing about it, as one that predates deleted_chat_ids does, changes
// nothing; one that says the chat was deleted has the command stopped.
func TestADeletedChatsCommandIsStoppedOnTheGatewaysWord(t *testing.T) {
	mgr := shell.GetBackgroundManager()
	const chat = "chat-of-deleted-chats-test"
	process, err := mgr.StartProcess(context.Background(), shell.StartProcessOptions{Command: "exec sleep 300", WorkingDir: t.TempDir(), ChatID: chat})
	require.NoError(t, err)
	t.Cleanup(func() { _ = mgr.KillProcess(process.ID) })

	d := &daemonClient{timing: sessionTiming{heartbeatInterval: 10 * time.Millisecond}}
	s := newTestSession(8)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.runHeartbeats(ctx, s, nil)
	require.Contains(t, testkit.Receive(t, "a heartbeat", s.sendCh).GetHeartbeat().GetBackgroundChatIds(), chat)

	say := func(hb *reliantv1.ServerHeartbeat) {
		require.NoError(t, d.handleServerMessage(ctx, nil, &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_Heartbeat{Heartbeat: hb}}))
	}
	say(&reliantv1.ServerHeartbeat{Timestamp: 1})
	require.Empty(t, mgr.ReapIdle(shell.ReaperConfig{}))
	say(&reliantv1.ServerHeartbeat{Timestamp: 2, DeletedChatIds: []string{chat}})
	require.Equal(t, []string{process.ID}, mgr.ReapIdle(shell.ReaperConfig{}))
}
