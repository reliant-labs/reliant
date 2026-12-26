// Copyright (c) 2026 Reliant Labs

package daemonpolicy_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

func TestProcessScope_Allows(t *testing.T) {
	const none = daemonpolicy.CredentialsNone
	workspace, folder := filepath.FromSlash("/w/app"), filepath.FromSlash("/groups/chat-1")
	shared := &daemonpolicy.ProcessScope{ChatID: "chat-1", Dirs: []string{workspace, folder}}
	own := &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "thread-1", Dirs: []string{workspace, folder}, OwnOnly: true}
	for _, c := range []struct {
		name, chat, thread, credentials, dir string
		shared, own                          bool
	}{
		{"its own", "chat-1", "thread-1", none, workspace, true, true},
		{"its own, elsewhere", "chat-1", "thread-1", none, filepath.FromSlash("/var/cache/run"), true, true},
		{"its own, with no known directory", "chat-1", "thread-1", none, "", true, true},
		{"its own thread's with credentials", "chat-1", "thread-1", "", workspace, true, false},
		{"another thread's of its chat", "chat-1", "thread-2", none, workspace, true, false},
		{"another thread's with credentials", "chat-1", "thread-2", "", workspace, true, false},
		{"one of its chat with no known thread", "chat-1", "", none, workspace, true, false},
		{"its thread's name in another chat", "chat-2", "thread-1", none, workspace, true, false},
		{"another chat's in the workspace", "chat-2", "thread-3", none, filepath.Join(workspace, "web"), true, false},
		{"the Commands panel's in the workspace", "", "", "", workspace, true, false},
		{"one in the group folder", "chat-2", "", "", folder, true, false},
		{"another workspace's", "chat-2", "", "", workspace + "-other", false, false},
		{"above the workspace", "chat-2", "", "", filepath.Dir(workspace), false, false},
		{"another chat's with no known directory", "chat-2", "", "", "", false, false},
		{"nobody's with no known directory", "", "", "", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := daemonpolicy.ProcessOwner{ChatID: c.chat, ThreadID: c.thread, Credentials: c.credentials, Dir: c.dir}
			assert.Equal(t, c.shared, shared.Allows(o))
			assert.Equal(t, c.own, own.Allows(o), "own only")
			assert.True(t, (*daemonpolicy.ProcessScope)(nil).Allows(o), "no scope")
		})
	}
	assert.False(t, (&daemonpolicy.ProcessScope{}).Allows(daemonpolicy.ProcessOwner{}), "an empty scope owns nothing")
	assert.False(t, (&daemonpolicy.ProcessScope{ChatID: "chat-1", OwnOnly: true}).Allows(daemonpolicy.ProcessOwner{ChatID: "chat-1", Credentials: none}), "no thread owns nothing")
}
