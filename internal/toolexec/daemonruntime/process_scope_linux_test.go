// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

// An agent without credentials reaches what its own thread started that way, in
// the background or moved there, and nothing else of its chat.
func TestProcessScope_WithoutCredentialsReachesItsOwnThreadOnly(t *testing.T) {
	testkit.Slow(t, "starts commands in the credential sandbox")
	dir := filepath.Join(credHome(t), "project")
	for name, client := range map[string]daemon.Client{
		"from the worker": daemon.NewRemoteClient(registrySender{}, "user-1"),
		"on the machine":  daemon.NewLocalClient(),
	} {
		t.Run(name, func(t *testing.T) {
			start := func(thread, credentials string) string {
				id, err := client.StartBackground(context.Background(), &daemon.RunCommandRequest{Command: "exec sleep 60", WorkingDir: dir, ChatID: "chat-1", ThreadID: thread, Credentials: credentials})
				require.NoError(t, err)
				t.Cleanup(func() { _ = shell.GetBackgroundManager().KillProcess(id) })
				return id
			}
			own := start("thread-1", daemonpolicy.CredentialsNone)
			others := map[string]string{
				"its thread's earlier run with credentials": start("thread-1", ""),
				"another thread's without credentials":      start("thread-2", daemonpolicy.CredentialsNone),
				"another thread's with credentials":         start("thread-2", ""),
			}
			ctx := daemonpolicy.WithProcessScope(context.Background(), &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "thread-1", Dirs: []string{dir}, OwnOnly: true})
			listed, err := client.ListProcesses(ctx)
			require.NoError(t, err)
			for _, p := range listed {
				assert.Equal(t, "thread-1", p.ThreadID)
				assert.Equal(t, daemonpolicy.CredentialsNone, p.Credentials)
			}
			for what, id := range others {
				assert.False(t, slices.ContainsFunc(listed, func(p *daemon.ProcessInfo) bool { return p.ID == id }), what)
				_, err := client.GetProcessOutput(ctx, id, nil)
				assert.ErrorContains(t, err, "process "+id+" not found", what)
				assert.ErrorContains(t, client.KillProcess(ctx, id), "process "+id+" not found", what)
				assert.Equal(t, "running", processOf(t, id).StatusSafe(), what)
			}

			asked := false
			moved, err := daemon.NewLocalClient().RunCommand(daemon.WithBackgroundProbe(context.Background(), func() (string, bool) {
				first := !asked
				asked = true
				return "toolu_moved", first
			}), &daemon.RunCommandRequest{Command: "exec sleep 60", WorkingDir: dir, ChatID: "chat-1", ThreadID: "thread-1", Credentials: daemonpolicy.CredentialsNone})
			require.NoError(t, err)
			require.True(t, moved.Backgrounded, "%+v", moved)
			for _, id := range []string{own, moved.ProcessID} {
				_, err = client.GetProcessOutput(ctx, id, nil)
				require.NoError(t, err)
				require.NoError(t, client.KillProcess(ctx, id))
			}
		})
	}
}
