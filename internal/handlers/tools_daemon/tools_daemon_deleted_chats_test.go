// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The daemon is told which of the chats it named were deleted, and nothing
// about one that could not be looked up.
func TestSyncDeletedChats(t *testing.T) {
	var asked [][]string
	var deleted []string
	var readErr error
	svc := newTestService(&MockRepository{})
	t.Cleanup(svc.Close)
	svc.deps.DeletedChats = &MockDeletedChats{ListDeletedChatsFunc: func(_ context.Context, ids []string) ([]string, error) {
		asked = append(asked, ids)
		return deleted, readErr
	}}
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	t0 := time.Date(2026, 12, 30, 21, 0, 0, 0, time.UTC)
	beat := func(after time.Duration, chats ...string) {
		svc.now = func() time.Time { return t0.Add(after) }
		svc.applyInboundState(t.Context(), conn, &reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_Heartbeat{
			Heartbeat: &reliantv1.DaemonHeartbeat{BackgroundChatIds: chats},
		}}, make(chan struct{}))
	}
	told := func() []string { return newServerHeartbeat(conn, t0).GetHeartbeat().DeletedChatIds }

	for i := range 5 {
		beat(time.Duration(i) * -time.Hour) // as from a daemon that predates the field
	}
	assert.Empty(t, asked, "a machine without background commands costs no read")
	assert.Empty(t, told())

	readErr = errors.New("database away")
	beat(0, "a", "b")
	assert.Empty(t, told(), "not known is not said")

	readErr, deleted = nil, []string{"b"}
	beat(30*time.Second, "a", "b")
	assert.Empty(t, told(), "read once a minute")
	beat(time.Minute, "a", "b")
	assert.Equal(t, []string{"b"}, told())
	assert.Equal(t, [][]string{{"a", "b"}, {"a", "b"}}, asked)

	beat(75 * time.Second)
	assert.Empty(t, told(), "the command has stopped")

	asked, deleted = nil, nil
	beat(time.Hour, slices.Repeat([]string{"a"}, 10*maxNamedChats)...)
	assert.Len(t, asked[0], maxNamedChats)
}
