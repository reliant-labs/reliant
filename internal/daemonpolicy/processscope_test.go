// Copyright (c) 2026 Reliant Labs

package daemonpolicy_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

func TestProcessScope_Allows(t *testing.T) {
	workspace, folder := filepath.FromSlash("/w/app"), filepath.FromSlash("/groups/chat-1")
	shared := &daemonpolicy.ProcessScope{ChatID: "chat-1", Dirs: []string{workspace, folder}}
	own := &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "run-1", Dirs: []string{workspace, folder}, OwnOnly: true}
	for _, c := range []struct {
		name, chat, dir string
		shared, own     bool
	}{
		{"its own", "chat-1", workspace, true, true},
		{"its own, elsewhere", "chat-1", filepath.FromSlash("/var/cache/run"), true, true},
		{"its own, with no known directory", "chat-1", "", true, true},
		{"another chat's in the workspace", "chat-2", filepath.Join(workspace, "web"), true, false},
		{"the Commands panel's in the workspace", "", workspace, true, false},
		{"one in the group folder", "chat-2", folder, true, false},
		{"another workspace's", "chat-2", workspace + "-other", false, false},
		{"above the workspace", "chat-2", filepath.Dir(workspace), false, false},
		{"another chat's with no known directory", "chat-2", "", false, false},
		{"nobody's with no known directory", "", "", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.shared, shared.Allows(c.chat, "run-1", c.dir))
			assert.Equal(t, c.own, own.Allows(c.chat, "run-1", c.dir), "own only")
			assert.True(t, (*daemonpolicy.ProcessScope)(nil).Allows(c.chat, "run-1", c.dir), "no scope")
			for _, thread := range []string{"earlier-run", "credentialed-agent", ""} {
				assert.False(t, own.Allows(c.chat, thread, c.dir), "other or unknown thread")
				assert.Equal(t, c.shared, shared.Allows(c.chat, thread, c.dir), "unrestricted sharing")
			}
		})
	}
	assert.False(t, (&daemonpolicy.ProcessScope{}).Allows("", "", ""), "an empty scope owns nothing")
	assert.False(t, (&daemonpolicy.ProcessScope{ChatID: "chat-1", OwnOnly: true}).Allows("chat-1", "", workspace), "missing caller thread fails closed")
}
