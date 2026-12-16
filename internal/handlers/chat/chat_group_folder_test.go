// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// removeRecordingRouter is the chat's machine: it hands each command it is
// sent to the test.
type removeRecordingRouter struct {
	toolexec.DaemonRouter
	sent chan removeSent
}

type removeSent struct {
	daemon, command string
	req             groupworkspace.RemoveRequest
}

func (r *removeRecordingRouter) SendDaemonCommandToDaemon(_ context.Context, _, daemonID, command string, payload []byte, _ int32) ([]byte, error) {
	var req groupworkspace.RemoveRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	r.sent <- removeSent{daemon: daemonID, command: command, req: req}
	return json.Marshal(groupworkspace.RemoveResponse{Removed: true})
}

// Archiving a group chat asks its machine to remove the chat's folder of
// links; any other chat asks nothing.
func TestRemoveGroupFolder_AnArchivedGroupChatsFolderIsRemovedOnItsMachine(t *testing.T) {
	t.Parallel()
	router := &removeRecordingRouter{sent: make(chan removeSent, 2)}
	s := &Service{deps: Deps{Router: router}}
	group, machine := "group-1", "cloud-box"

	s.removeGroupFolder(context.Background(), &db.Chat{ID: "plain", UserID: "u", ActiveDaemonID: &machine})
	s.removeGroupFolder(context.Background(), &db.Chat{ID: "chat-1", UserID: "u", ProjectGroupID: &group, ActiveDaemonID: &machine})

	select {
	case got := <-router.sent:
		assert.Equal(t, removeSent{daemon: machine, command: groupworkspace.RemoveCommand, req: groupworkspace.RemoveRequest{ChatID: "chat-1"}}, got)
	case <-time.After(10 * time.Second):
		require.FailNow(t, "no remove was sent")
	}
	select {
	case got := <-router.sent:
		require.FailNow(t, "a chat that is not a group chat sent a remove", "%+v", got)
	default:
	}
}
