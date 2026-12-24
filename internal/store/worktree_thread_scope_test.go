// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Bug 94324f76 (designs/disk-audit-2026-11-12.md): a sub-agent's worktree was
// judged by its parent CHAT's runs. Orchestrator chats always have a run going,
// so every worktree any of their sub-agents ever used counted as running, with
// last_active = now, and was never archived; the machine's disk filled with
// ~380 of them. A thread-bound worktree is judged by that thread's own work.

// orchestrator is a chat bound to its own worktree with a run that never ends,
// and a sub-agent thread spawned into "sub", whose own run finished 3 days ago.
func orchestrator(t *testing.T, env *storetest.Env) *core.Chat {
	t.Helper()
	ctx := context.Background()
	chat := landedFixture(t, env, "orch")
	mustExecConv(t, env, `UPDATE chats SET last_active = NOW() WHERE id = $1`, chat.ID)
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('wf-orch', $1, 'wf', 'wf-orch', NOW() - interval '5 days', 2, 0)`, chat.ID)
	mustExecConv(t, env, `INSERT INTO provider_backoff (thread_id, chat_id, waiting_since, resume_at, reason, updated_at)
		VALUES ('wf-orch', $1, NOW() - interval '1 minute', NOW() + interval '1 hour', $2, NOW())`, chat.ID, core.ReasonUsageLimit)
	sub := &core.Worktree{ID: "sub", ProjectID: storetest.SeedProjectID, Name: "sub", Path: "/tmp/sub", Branch: "sub"}
	require.NoError(t, rowreads.Of(env.Repo).CreateWorktree(ctx, sub))
	mustExecConv(t, env, `UPDATE worktrees SET last_active = NOW() - interval '4 days', created_at = NOW() - interval '4 days' WHERE id = 'sub'`)
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, completed_at, state, stop_reason)
		VALUES ('wf-sub', $1, 'wf-orch', 'wf', 't-sub', NOW() - interval '4 days', NOW() - interval '3 days', 3, 1)`, chat.ID)
	mustExecConv(t, env, `INSERT INTO threads (id, chat_id, parent_thread_id, workflow_id, created_at, origin, status, worktree_id)
		VALUES ('t-sub', $1, 'wf-orch', 'wf-sub', NOW() - interval '4 days', 'spawn', 3, 'sub')`, chat.ID)
	return chat
}

func TestWorktreeRunActivities_ParentChatRunsDoNotHoldASubAgentWorktree(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat := orchestrator(t, env)

	acts, err := store.WorktreeRunActivities(ctx, env.ORM, []string{"sub", *chat.WorktreeID})
	require.NoError(t, err)
	require.True(t, acts[*chat.WorktreeID].Running, "the chat's own workspace is held by its run")
	require.False(t, acts["sub"].Running, "the orchestrator's run and wait are not the sub-agent's")
	require.WithinDuration(t, time.Now().Add(-3*24*time.Hour), acts["sub"].LastActive, 2*time.Minute,
		"its last activity is its own run's stop, not the orchestrator's")

	running, err := store.ListWorktreeIDsWithRunningChat(ctx, env.Repo.ORM(), []string{"sub", *chat.WorktreeID})
	require.NoError(t, err)
	require.Equal(t, map[string]bool{*chat.WorktreeID: true}, running)

	// The end-to-end symptom: idle retirement now archives it, under the row
	// lock, while the orchestrator keeps running.
	ok, err := store.ArchiveRecoverableIdleWorktree(ctx, env.ORM, "sub", time.Now().Add(-72*time.Hour))
	require.NoError(t, err)
	require.True(t, ok, "a sub-agent worktree quiet for 72h is retired while its parent chat runs")
	ok, err = store.ArchiveRecoverableIdleWorktree(ctx, env.ORM, *chat.WorktreeID, time.Now().Add(-72*time.Hour))
	require.NoError(t, err)
	require.False(t, ok, "the running chat's own workspace is not")
}

func TestWorktreeRunActivities_ASubAgentsOwnWorkHoldsItsWorktree(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup   []string
		running bool
	}{
		// The sub-agent resumed (spawn with agent_id): a new run on its thread.
		"resumed": {[]string{`INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
			VALUES ('wf-sub-2', $1, 'wf-orch', 'wf', 't-sub', NOW(), 2, 0)`}, true},
		"paused": {[]string{`UPDATE workflows SET state = 3, stop_reason = 3 WHERE id = 'wf-sub'`}, true},
		// A run the sub-agent's run started (a workflow node, a nested agent).
		"descendant run": {[]string{`INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
			VALUES ('wf-nested', $1, 'wf-sub', 'wf', 't-nested', NOW(), 1, 0)`}, true},
		// A thread it spawned with no workspace of its own.
		"descendant thread": {[]string{`INSERT INTO threads (id, chat_id, parent_thread_id, created_at, origin, status)
			VALUES ('t-nested', $1, 't-sub', NOW() - interval '4 days', 'spawn', 2)`, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
			VALUES ('wf-nested', $1, 'wf', 't-nested', NOW(), 2, 0)`}, true},
		"its usage-limit wait": {[]string{`INSERT INTO provider_backoff (thread_id, chat_id, waiting_since, resume_at, reason, updated_at)
			VALUES ('t-sub', $1, NOW() - interval '3 days', NOW() + interval '1 hour', 'usage_limit', NOW())`}, true},
		// A sibling sub-agent of the same chat, in another workspace.
		"a sibling's run": {[]string{`INSERT INTO threads (id, chat_id, parent_thread_id, created_at, origin, status)
			VALUES ('t-sib', $1, 'wf-orch', NOW() - interval '4 days', 'spawn', 2)`, `INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
			VALUES ('wf-sib', $1, 'wf-orch', 'wf', 't-sib', NOW(), 2, 0)`}, false},
	} {
		t.Run(name, func(t *testing.T) {
			env := storetest.New(t)
			ctx := context.Background()
			chat := orchestrator(t, env)
			for _, q := range tc.setup {
				if strings.Contains(q, "$1") {
					mustExecConv(t, env, q, chat.ID)
				} else {
					mustExecConv(t, env, q)
				}
			}
			acts, err := store.WorktreeRunActivities(ctx, env.ORM, []string{"sub"})
			require.NoError(t, err)
			require.Equal(t, tc.running, acts["sub"].Running)
			ok, err := store.ArchiveRecoverableIdleWorktree(ctx, env.ORM, "sub", time.Now().Add(-72*time.Hour))
			require.NoError(t, err)
			require.Equal(t, !tc.running, ok, "archived only when nothing of its own runs")
		})
	}
}

// A nested sub-agent spawned into a workspace of its own is judged there, not
// in its ancestor's: its live run holds "nested" and leaves "sub" retirable.
func TestWorktreeRunActivities_ANestedSubAgentInItsOwnWorktreeDoesNotHoldTheAncestors(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat := orchestrator(t, env)
	nested := &core.Worktree{ID: "nested", ProjectID: storetest.SeedProjectID, Name: "nested", Path: "/tmp/nested", Branch: "nested"}
	require.NoError(t, rowreads.Of(env.Repo).CreateWorktree(ctx, nested))
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('wf-nested', $1, 'wf-sub', 'wf', 't-nested', NOW(), 2, 0)`, chat.ID)
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('wf-nested-child', $1, 'wf-nested', 'wf', 't-nested-child', NOW(), 1, 0)`, chat.ID)
	mustExecConv(t, env, `INSERT INTO threads (id, chat_id, parent_thread_id, workflow_id, created_at, origin, status, worktree_id)
		VALUES ('t-nested', $1, 't-sub', 'wf-nested', NOW(), 'spawn', 2, 'nested')`, chat.ID)

	acts, err := store.WorktreeRunActivities(ctx, env.ORM, []string{"sub", "nested"})
	require.NoError(t, err)
	require.True(t, acts["nested"].Running, "the nested sub-agent's run holds its own workspace")
	require.False(t, acts["sub"].Running, "and not its ancestor's, nor do the runs it started")
	ok, err := store.ArchiveRecoverableIdleWorktree(ctx, env.ORM, "sub", time.Now().Add(-72*time.Hour))
	require.NoError(t, err)
	require.True(t, ok, "the ancestor's quiet workspace is retired")
}

// A worktree bound to the chat itself keeps the chat's whole scope: every run
// of a chat works in the chat's workspace.
func TestWorktreeRunActivities_AChatBoundWorktreeKeepsTheChatsScope(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat := landedFixture(t, env, "plain")
	mustExecConv(t, env, `INSERT INTO threads (id, chat_id, created_at, origin, status) VALUES ('t-any', $1, NOW(), 'spawn', 2)`, chat.ID)
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('wf-any', $1, 'wf', 't-any', NOW(), 2, 0)`, chat.ID)
	acts, err := store.WorktreeRunActivities(ctx, env.ORM, []string{*chat.WorktreeID})
	require.NoError(t, err)
	require.True(t, acts[*chat.WorktreeID].Running, "any run of a chat bound to it")
}

// A group chat's branch workspace of an attached project (chat_projects
// binding) is the chat's as much as its own worktree: any run of the chat
// holds it, and starting one moves its activity generation.
func TestWorktreeRunActivities_AChatsProjectBranchKeepsTheChatsScope(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	chat := landedFixture(t, env, "group")
	mustExecConv(t, env, `INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active) VALUES ('p-api', $1, 'api', '/srv/api', NOW(), NOW(), NOW())`, storetest.SeedUserID)
	require.NoError(t, store.AttachChatProject(ctx, env.ORM, &core.ChatProject{ChatID: chat.ID, ProjectID: "p-api"}))
	require.NoError(t, rowreads.Of(env.Repo).CreateWorktree(ctx, &core.Worktree{ID: "api-branch", ProjectID: "p-api", Name: "api-branch", Path: "/tmp/api-branch", Branch: "feat"}))
	mustExecConv(t, env, `UPDATE worktrees SET last_active = NOW() - interval '4 days', created_at = NOW() - interval '4 days' WHERE id = 'api-branch'`)
	bound, err := store.BindChatBranch(ctx, env.ORM, chat.ID, "p-api", "api-branch", "")
	require.NoError(t, err)
	require.Equal(t, "api-branch", bound)

	var before int64
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT activity_generation FROM worktrees WHERE id = 'api-branch'`).Scan(&before))
	mustExecConv(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('wf-group', $1, 'wf', 'wf-group', NOW(), 2, 0)`, chat.ID)
	var after int64
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT activity_generation FROM worktrees WHERE id = 'api-branch'`).Scan(&after))
	require.Greater(t, after, before, "a run starting in the chat is admitted against its project branches too")

	acts, err := store.WorktreeRunActivities(ctx, env.ORM, []string{"api-branch"})
	require.NoError(t, err)
	require.True(t, acts["api-branch"].Running, "any run of the chat bound to it")
	require.WithinDuration(t, time.Now(), acts["api-branch"].LastActive, 2*time.Minute)
}
