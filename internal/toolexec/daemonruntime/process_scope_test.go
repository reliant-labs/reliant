// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

func processOf(t *testing.T, id string) *shell.BackgroundProcess {
	t.Helper()
	p, err := shell.GetBackgroundManager().GetProcess(id)
	require.NoError(t, err)
	return p
}

func lastActive(t *testing.T, id string) time.Time {
	return shell.GetBackgroundManager().ReapOutlook(processOf(t, id)).LastActive
}

// Which background processes an agent's call lists, reads, touches and stops,
// from the worker over the wire and on the machine itself.
func TestProcessScope_LimitsEveryProcessCall(t *testing.T) {
	workspace, elsewhere := t.TempDir(), t.TempDir()
	for name, client := range map[string]daemon.Client{
		"from the worker": daemon.NewRemoteClient(registrySender{}, "user-1"),
		"on the machine":  daemon.NewLocalClient(),
	} {
		t.Run(name, func(t *testing.T) {
			start := func(chat, dir string) string {
				id, err := client.StartBackground(context.Background(), &daemon.RunCommandRequest{Command: "echo hi; exec sleep 60", WorkingDir: dir, ChatID: chat, ThreadID: "thread-1"})
				require.NoError(t, err)
				t.Cleanup(func() { _ = shell.GetBackgroundManager().KillProcess(id) })
				// Output is activity too, recorded before it can be read: once
				// the line is there, only a call moves lastActive.
				testkit.Eventually(t, "the process's output", func() bool {
					out, err := client.GetProcessOutput(context.Background(), id, nil)
					return err == nil && strings.Contains(out.Output, "hi")
				})
				return id
			}
			mine, mineElsewhere := start("chat-1", workspace), start("chat-1", elsewhere)
			neighbour, stranger := start("chat-2", workspace), start("chat-2", elsewhere)
			all := []string{mine, mineElsewhere, neighbour, stranger}

			for _, c := range []struct {
				name  string
				scope *daemonpolicy.ProcessScope
				want  []string
			}{
				{"a chat of the workspace", &daemonpolicy.ProcessScope{ChatID: "chat-1", Dirs: []string{workspace}}, []string{mine, mineElsewhere, neighbour}},
				{"an agent without credentials", &daemonpolicy.ProcessScope{ChatID: "chat-1", ThreadID: "thread-1", Dirs: []string{workspace}, OwnOnly: true}, nil},
				{"the server, ending a stopped call's process", &daemonpolicy.ProcessScope{ChatID: "chat-1"}, []string{mine, mineElsewhere}},
				{"no agent", nil, all},
			} {
				t.Run(c.name, func(t *testing.T) {
					ctx := daemonpolicy.WithProcessScope(context.Background(), c.scope)
					listed, err := client.ListProcesses(ctx)
					require.NoError(t, err)
					var got []string
					for _, p := range listed {
						if slices.Contains(all, p.ID) {
							got = append(got, p.ID)
						}
					}
					assert.ElementsMatch(t, c.want, got, "listed")

					for _, id := range all {
						before := lastActive(t, id)
						require.NoError(t, client.TouchProcesses(ctx, []string{id}))
						_, err := client.GetProcessOutput(ctx, id, nil)
						if slices.Contains(c.want, id) {
							assert.NoError(t, err)
							continue
						}
						assert.ErrorContains(t, err, "process "+id+" not found")
						assert.ErrorContains(t, client.KillProcess(ctx, id), "process "+id+" not found")
						assert.Equal(t, "running", processOf(t, id).StatusSafe())
						assert.Equal(t, before, lastActive(t, id), "not touched")
					}
				})
			}
			ctx := daemonpolicy.WithProcessScope(context.Background(), &daemonpolicy.ProcessScope{ChatID: "chat-1", Dirs: []string{workspace}})
			require.NoError(t, client.KillProcess(ctx, neighbour), "chats of one workspace stop each other's")
			assert.NotEqual(t, "running", processOf(t, neighbour).StatusSafe())
		})
	}
}
