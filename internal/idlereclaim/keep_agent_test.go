// Copyright (c) 2026 Reliant Labs
package idlereclaim

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	keptAgentID  = "0b1f2c3d-4e5f-5a6b-8c7d-9e0f1a2b3c4d"
	otherAgentID = "1b1f2c3d-4e5f-5a6b-8c7d-9e0f1a2b3c4d"
)

// chatWithAgents makes a chat's directory, idle for idle, with a briefing, an
// app of its own and two sub-agents' directories that each hold an app.
func (h *harness) chatWithAgents(idle time.Duration) (chat, kept, other string) {
	h.t.Helper()
	chat = h.chat("c1")
	kept, other = filepath.Join(chat, keptAgentID), filepath.Join(chat, otherAgentID)
	for _, dir := range []string{chat, kept, other} {
		write(h.t, dir, "app/package.json", "{}")
		write(h.t, dir, "app/node_modules/x/index.js", "1")
	}
	h.age(chat, idle)
	return chat, kept, other
}

// keepAgent puts the KeepFile in dir, as old as the directory looks, so only
// the file and never a fresh time keeps it.
func (h *harness) keepAgent(dir string, idle time.Duration) {
	h.t.Helper()
	write(h.t, dir, KeepFile, "")
	h.age(filepath.Dir(dir), idle)
}

// A sub-agent's .keep keeps its directory when the whole chat's is due: the
// other sub-agent's goes, the rest is stripped, and loose files stay.
func TestScratch_AgentKeepFileOutlivesTheIdleChat(t *testing.T) {
	requireSafeRemoval(t)
	t.Parallel()
	h := newHarness(t)
	chat, kept, other := h.chatWithAgents(30 * day)
	h.keepAgent(kept, 30*day)

	rep := h.pass()
	require.Equal(t, ActionKept, h.entry(rep, kept).Action)
	require.True(t, exists(filepath.Join(kept, "app/node_modules/x/index.js")))
	require.False(t, exists(other), "another sub-agent's directory is judged on its own")
	require.Equal(t, []string{"app/node_modules"}, h.entry(rep, chat).Removed)
	require.Contains(t, h.entry(rep, chat).Held, "the whole directory: "+keptAgentID+" has a .keep file")
	require.True(t, exists(filepath.Join(chat, "briefing.md")))
}

// The strip leaves a kept sub-agent's directory alone, scheduled after two
// days and under disk pressure after one, and strips what is beside it.
func TestScratch_AgentKeepFileHoldsTheStrip(t *testing.T) {
	requireSafeRemoval(t)
	t.Parallel()
	for trigger, idle := range map[string]time.Duration{TriggerScheduled: 3 * day, TriggerPressure: 30 * time.Hour} {
		t.Run(trigger, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			chat, kept, other := h.chatWithAgents(idle)
			h.keepAgent(kept, idle)

			h.r.Pass(context.Background(), false, trigger)
			require.True(t, exists(filepath.Join(kept, "app/node_modules/x/index.js")))
			require.False(t, exists(filepath.Join(other, "app/node_modules")))
			require.False(t, exists(filepath.Join(chat, "app/node_modules")))
		})
	}
}

// A sub-agent's .keep written after the pass decided, while it takes its
// lease, still counts: for the whole removal and for the strip.
func TestScratch_AgentKeepFileWrittenDuringThePass(t *testing.T) {
	requireSafeRemoval(t)
	t.Parallel()
	for name, idle := range map[string]time.Duration{"whole": 30 * day, "strip": 3 * day} {
		for when, at := range map[string]int{"before the verdict under the lease": 1, "after it": 2} {
			t.Run(name+" "+when, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				_, kept, _ := h.chatWithAgents(idle)
				// The process check runs in the first verdict and again in
				// the one under the lease.
				checks, use := 0, h.r.ProcessUse
				h.r.ProcessUse = func(ctx context.Context, paths []string) error {
					if checks++; checks == at {
						h.keepAgent(kept, idle)
					}
					return use(ctx, paths)
				}

				h.pass()
				require.GreaterOrEqual(t, checks, at)
				require.True(t, exists(filepath.Join(kept, KeepFile)))
				require.True(t, exists(filepath.Join(kept, "app/node_modules/x/index.js")))
			})
		}
	}
}

// A tool can write an ancestor's .keep while only the app/worktree is leased.
// The first process check after parking must see it before deleting any content.
func TestScratch_KeepFileWrittenAfterParking(t *testing.T) {
	requireSafeRemoval(t)
	t.Parallel()
	for _, kind := range []string{"output", "worktree"} {
		for _, ancestor := range []string{"chat", "agent"} {
			t.Run(kind+"/"+ancestor, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				chat := h.chat("c1")
				agent := filepath.Join(chat, keptAgentID)
				var target, content string
				if kind == "output" {
					target = filepath.Join(agent, "app/node_modules")
					content = filepath.Join(target, "x/index.js")
					write(t, agent, "app/package.json", "{}")
					write(t, target, "x/index.js", "generated")
				} else {
					main := pushedClone(t, t.TempDir(), filepath.Join(t.TempDir(), "main"))
					target = filepath.Join(agent, "wt-clean")
					gitRun(t, main, "worktree", "add", "-q", "--detach", target, "main")
					content = filepath.Join(target, ".git")
				}
				h.age(chat, 3*day)
				if kind == "worktree" {
					h.ageWorktree(target, 3*day)
				}
				// Fresh loose work forces per-unit stripping, not a chat lease.
				write(t, agent, "log.txt", "running")
				h.age(filepath.Join(agent, "log.txt"), time.Hour)
				keepDir := chat
				if ancestor == "agent" {
					keepDir = agent
				}
				trashRoot := filepath.Join(h.r.ScratchRoot, TrashDir)
				parkedChecks, use := 0, h.r.ProcessUse
				h.r.ProcessUse = func(ctx context.Context, paths []string) error {
					for _, p := range paths {
						if filepath.Dir(filepath.Dir(p)) == trashRoot {
							parkedChecks++
							if parkedChecks == 1 {
								require.False(t, exists(target), "the target has moved")
								write(t, keepDir, KeepFile, "")
							}
						}
					}
					return use(ctx, paths)
				}

				h.pass()
				require.Positive(t, parkedChecks, "the regression reaches the post-parking check")
				require.True(t, exists(filepath.Join(keepDir, KeepFile)))
				require.True(t, exists(content), "parked content is restored, not deleted")
				require.False(t, exists(trashRoot), "nothing stays parked")
				if kind == "worktree" {
					require.Contains(t, gitRun(t, target, "worktree", "list", "--porcelain"), "worktree "+target)
				}
			})
		}
	}
}

// The .keep is read once more right before each deletion: here it is written
// after every other check of the pass.
func TestScratch_AgentKeepFileIsReadRightBeforeDeleting(t *testing.T) {
	requireSafeRemoval(t)
	t.Parallel()

	t.Run("the whole directory", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		chat, kept, other := h.chatWithAgents(30 * day)
		asked := 0
		h.r.ChatUse = func(string) time.Time {
			if asked++; asked == 2 { // the decision asks first, then the removal
				h.keepAgent(kept, 30*day)
			}
			return time.Time{}
		}

		e := h.entry(h.pass(), chat)
		require.GreaterOrEqual(t, asked, 2)
		require.Equal(t, "removing it: scratch authorization changed", e.Reason, "held where it is, before anything moves")
		require.True(t, exists(filepath.Join(kept, KeepFile)))
		require.True(t, exists(filepath.Join(other, "app/node_modules/x/index.js")), "nothing goes first")
		require.True(t, exists(filepath.Join(kept, "app/node_modules/x/index.js")))
	})

	t.Run("its output", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		_, kept, _ := h.chatWithAgents(3 * day)
		h.r.Inspect = func(ctx context.Context, dir string) (int64, time.Time, error) {
			if within(kept, dir) {
				h.keepAgent(kept, 3*day)
			}
			return fakeInspect(ctx, dir)
		}

		h.pass()
		require.True(t, exists(filepath.Join(kept, KeepFile)))
		require.True(t, exists(filepath.Join(kept, "app/node_modules/x/index.js")))
	})

	t.Run("a git worktree in it", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		main := pushedClone(t, t.TempDir(), filepath.Join(t.TempDir(), "main"))
		agent := filepath.Join(h.chat("c1"), keptAgentID)
		clean := filepath.Join(agent, "wt-clean")
		write(t, agent, "notes.md", "hi")
		gitRun(t, main, "worktree", "add", "-q", "--detach", clean, "main")
		h.age(filepath.Dir(agent), 3*day)
		h.ageWorktree(clean, 3*day)
		// A fresh file beside it: the worktree is judged, and leased, alone.
		write(t, agent, "log.txt", "running")
		h.age(filepath.Join(agent, "log.txt"), time.Hour)
		leased, acquire := false, h.r.Acquire
		h.r.Acquire = func(ctx context.Context, paths []string) (Lease, error) {
			if paths[0] == clean {
				leased = true
				write(t, agent, KeepFile, "")
			}
			return acquire(ctx, paths)
		}

		h.pass()
		require.True(t, leased)
		require.True(t, exists(clean))
	})
}
