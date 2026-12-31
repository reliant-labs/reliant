// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const (
	insertPlanSQL = `INSERT INTO plans (id, thread_id, title, status, created_at, updated_at) VALUES ($1, $2, 'plan', 1, $3, $3)`
	insertTaskSQL = `INSERT INTO tasks (id, plan_id, title, status, position, created_at, updated_at) VALUES ($1, $2, 'task', 1, 0, $3, $3)`
)

// seedPlanTasks writes two tasks of planID, the second depending on the first.
func seedPlanTasks(t *testing.T, env *storetest.Env, planID string) {
	t.Helper()
	execOrFatal(t, env, insertTaskSQL, planID+"-a", planID, projectDeleteWriterNow)
	execOrFatal(t, env, insertTaskSQL, planID+"-b", planID, projectDeleteWriterNow)
	execOrFatal(t, env, `INSERT INTO task_dependencies (id, from_task_id, to_task_id, dependency_type) VALUES ($1 || '-dep', $1 || '-a', $1 || '-b', 1)`, planID)
}

// seedPlan writes a plan on threadID with its tasks: four rows.
func seedPlan(t *testing.T, env *storetest.Env, planID, threadID string) {
	t.Helper()
	execOrFatal(t, env, insertPlanSQL, planID, threadID, projectDeleteWriterNow)
	seedPlanTasks(t, env, planID)
}

// seedPlanWithoutThread is seedPlan for a threadID that names no thread, as a
// plan written before plans_thread_id_fkey may. Replica mode writes it past
// the key.
func seedPlanWithoutThread(t *testing.T, env *storetest.Env, planID, threadID string) {
	t.Helper()
	ctx := context.Background()
	tx, err := env.SQL.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SET LOCAL session_replication_role = replica`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, insertPlanSQL, planID, threadID, projectDeleteWriterNow)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	seedPlanTasks(t, env, planID)
}

// planRows counts the plan and everything under it.
func planRows(t *testing.T, env *storetest.Env, planID string) int {
	t.Helper()
	var n int
	require.NoError(t, env.SQL.QueryRowContext(context.Background(), `
		SELECT (SELECT count(*) FROM plans WHERE id = $1)
		     + (SELECT count(*) FROM tasks WHERE plan_id = $1)
		     + (SELECT count(*) FROM task_dependencies WHERE id = $1 || '-dep')`, planID).Scan(&n))
	return n
}

func seedThread(t *testing.T, env *storetest.Env, thread, chat string) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1, $2, 'root', $3)`, thread, chat, projectDeleteWriterNow)
}

// Every way a chat is deleted for good takes its plans, with their tasks and
// the tasks' dependencies. None of these plans names a project: they are the
// chat's through its threads, or through thread_id being the chat's own id.
func TestDeletingAChatDeletesItsPlans(t *testing.T) {
	for _, path := range []struct {
		name   string
		delete func(ctx context.Context, t *testing.T, env *storetest.Env)
	}{
		{"chat delete", func(ctx context.Context, t *testing.T, env *storetest.Env) {
			require.NoError(t, store.RemoveChat(ctx, env.ORM, "chat"))
			require.NoError(t, store.RemoveChat(ctx, env.ORM, "chat-threadless"))
		}},
		{"project delete", func(ctx context.Context, t *testing.T, env *storetest.Env) {
			require.NoError(t, store.DeleteUserProject(ctx, env.ORM, "proj", "owner"))
		}},
		{"account delete", func(ctx context.Context, t *testing.T, env *storetest.Env) {
			_, err := purgetest.New(t, env.Repo).Purge(ctx, "owner")
			require.NoError(t, err)
		}},
	} {
		t.Run(path.name, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			seedProjectWithChat(t, env, "proj", "chat")
			execOrFatal(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
				VALUES ('chat-threadless', 'chat', 'proj', 'owner', $1, $1, $1)`, projectDeleteWriterNow)
			seedThread(t, env, "chat", "chat")
			seedThread(t, env, "agent-thread", "chat")
			// Another person's project and chat, with a plan of their own.
			execOrFatal(t, env, `INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active)
				VALUES ('proj-kept', 'someone-else', 'kept', '/srv/kept', $1, $1, $1)`, projectDeleteWriterNow)
			execOrFatal(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
				VALUES ('chat-kept', 'kept', 'proj-kept', 'someone-else', $1, $1, $1)`, projectDeleteWriterNow)
			seedThread(t, env, "chat-kept", "chat-kept")

			seedPlan(t, env, "plan-root", "chat")
			seedPlan(t, env, "plan-agent", "agent-thread")
			seedPlanWithoutThread(t, env, "plan-under-chat-id", "chat-threadless")
			seedPlan(t, env, "plan-kept", "chat-kept")

			path.delete(ctx, t, env)

			for _, plan := range []string{"plan-root", "plan-agent", "plan-under-chat-id"} {
				assert.Zero(t, planRows(t, env, plan), "rows left of %s", plan)
			}
			assert.Equal(t, 4, planRows(t, env, "plan-kept"), "the other chat's plan")
		})
	}
}

// A branch's plans are copies on the branch's own thread: deleting the chat
// they were copied from leaves them.
func TestABranchsPlansOutliveTheChatTheyWereCopiedFrom(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "source")
	execOrFatal(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ('branch', 'branch', 'proj', 'owner', $1, $1, $1)`, projectDeleteWriterNow)
	seedThread(t, env, "source", "source")
	seedThread(t, env, "branch", "branch")
	seedPlan(t, env, "plan-source", "source")
	plans, tasks, err := store.CopyChatPlansToThread(ctx, env.ORM, "source", "branch", 1, 1)
	require.NoError(t, err)
	require.Equal(t, 1, plans)
	require.Equal(t, 2, tasks)

	require.NoError(t, store.RemoveChat(ctx, env.ORM, "source"))

	assert.Zero(t, planRows(t, env, "plan-source"))
	copies, err := store.ListPlansByChatID(ctx, env.ORM, "branch")
	require.NoError(t, err)
	require.Len(t, copies, 1, "the branch's copy of the plan")
	copied, err := store.ListTasksByPlan(ctx, env.ORM, copies[0].ID)
	require.NoError(t, err)
	assert.Len(t, copied, 2, "the copy's tasks")
}

// waitUntilBlocked returns once a statement starting with prefix is waiting on
// a lock in this test's database.
func waitUntilBlocked(t *testing.T, env *storetest.Env, prefix string) {
	t.Helper()
	testkit.Eventually(t, "a "+prefix+" waits on a lock", func() bool {
		var n int
		err := env.SQL.QueryRowContext(context.Background(), `
			SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND starts_with(query, $1)`, prefix).Scan(&n)
		return err == nil && n > 0
	})
}

// A plan or task written while its chat is being deleted does not outlive it:
// written first, the delete takes it; written second, it waits and is refused.
// Each case pauses the delete on a row it has yet to reach.
func TestPlansWrittenWhileTheirChatIsDeleted(t *testing.T) {
	start := func(t *testing.T) *storetest.Env {
		t.Helper()
		env := storetest.New(t)
		seedProjectWithChat(t, env, "proj", "chat")
		seedChatContent(t, env, "chat")
		execOrFatal(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, status, created_at)
			VALUES ('chat', 'chat', 'agent', 'chat-thread', 1, $1)`, projectDeleteWriterNow)
		seedPlan(t, env, "plan", "chat-thread")
		return env
	}
	remove := func(env *storetest.Env) <-chan error {
		done := make(chan error, 1)
		go func() { done <- store.RemoveChat(context.Background(), env.ORM, "chat") }()
		return done
	}
	write := func(env *storetest.Env, query, id, parent string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := env.SQL.ExecContext(context.Background(), query, id, parent, projectDeleteWriterNow)
			done <- err
		}()
		return done
	}
	gone := func(t *testing.T, env *storetest.Env) {
		t.Helper()
		var plans, tasks int
		require.NoError(t, env.SQL.QueryRowContext(context.Background(),
			`SELECT (SELECT count(*) FROM plans), (SELECT count(*) FROM tasks)`).Scan(&plans, &tasks))
		assert.Zero(t, plans, "plans left")
		assert.Zero(t, tasks, "tasks left")
	}

	t.Run("a new plan before the delete reaches its thread", func(t *testing.T) {
		t.Parallel()
		env := start(t)
		// The delete stops at the message, its plans already gone.
		holder := env.HoldLocks(t, `SELECT id FROM messages WHERE id = 'chat-msg' FOR UPDATE`)
		done := remove(env)
		holder.WaitForWaiter()
		require.NoError(t, testkit.Receive(t, "the plan", write(env, insertPlanSQL, "late-plan", "chat-thread")))
		require.NoError(t, testkit.Receive(t, "the task", write(env, insertTaskSQL, "late-task", "late-plan")))
		holder.Commit()
		require.NoError(t, testkit.Receive(t, "the delete", done))
		gone(t, env)
	})

	t.Run("a task under a plan the delete has taken", func(t *testing.T) {
		t.Parallel()
		env := start(t)
		holder := env.HoldLocks(t, `SELECT id FROM messages WHERE id = 'chat-msg' FOR UPDATE`)
		done := remove(env)
		holder.WaitForWaiter()
		task := write(env, insertTaskSQL, "late-task", "plan")
		waitUntilBlocked(t, env, "INSERT INTO tasks")
		holder.Commit()
		require.NoError(t, testkit.Receive(t, "the delete", done))
		require.ErrorContains(t, testkit.Receive(t, "the task", task), "tasks_plan_id_fkey")
		gone(t, env)
	})

	t.Run("a new plan on a thread the delete has taken", func(t *testing.T) {
		t.Parallel()
		env := start(t)
		// The delete stops at the workflow, its threads already gone.
		holder := env.HoldLocks(t, `SELECT id FROM workflows WHERE id = 'chat' FOR UPDATE`)
		done := remove(env)
		holder.WaitForWaiter()
		plan := write(env, insertPlanSQL, "late-plan", "chat-thread")
		waitUntilBlocked(t, env, "INSERT INTO plans")
		holder.Commit()
		require.NoError(t, testkit.Receive(t, "the delete", done))
		require.ErrorContains(t, testkit.Receive(t, "the plan", plan), "plans_thread_id_fkey")
		gone(t, env)
	})

	t.Run("a plan and a task not yet committed", func(t *testing.T) {
		t.Parallel()
		env := start(t)
		holder := env.HoldLocks(t,
			`INSERT INTO plans (id, thread_id, title, status, created_at, updated_at) VALUES ('early-plan', 'chat-thread', 'plan', 1, now(), now())`,
			`INSERT INTO tasks (id, plan_id, title, status, position, created_at, updated_at) VALUES ('early-task', 'plan', 'task', 1, 0, now(), now())`)
		done := remove(env)
		holder.WaitForWaiter()
		holder.Commit()
		require.NoError(t, testkit.Receive(t, "the delete", done))
		gone(t, env)
	})
}

// A rename of a shared chat that is in flight when the chat is deleted writes
// its org feed row before the delete goes on, so the row is emptied with the
// rest.
func TestARenameInFlightLeavesNoTitleInTheOrgFeed(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat")
	execOrFatal(t, env, `UPDATE chats SET org_id = 'org', visibility = 'org', shared_at = now() WHERE id = 'chat'`)

	holder := env.HoldLocks(t, `UPDATE chats SET title = 'renamed' WHERE id = 'chat'`)
	done := make(chan error, 1)
	go func() { done <- store.RemoveChat(ctx, env.ORM, "chat") }()
	holder.WaitForWaiter()
	holder.Commit()
	require.NoError(t, testkit.Receive(t, "the delete", done))

	var rows, titled int
	require.NoError(t, env.SQL.QueryRowContext(ctx, `SELECT count(*), count(title) FROM org_updates WHERE resource_id = 'chat'`).Scan(&rows, &titled))
	assert.Equal(t, 3, rows, "shared, renamed, deleted")
	assert.Zero(t, titled, "rows that keep a title")
}
