// Copyright (c) 2026 Reliant Labs
package db

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The newest migration before plans_thread_fk.
const beforePlanForeignKeys = 20261231040500

// plans_thread_id_fkey and tasks_plan_id_fkey are added NOT VALID: plans whose
// thread no longer exists, and tasks whose plan does not, stay as they are and
// can still be written to, while a new plan needs a thread and a new task a
// plan.
func TestMigrate_PlanForeignKeysLeaveExistingRows(t *testing.T) {
	testkit.Slow(t, "builds a database through every migration, then migrates it")
	dsn, raw := schemaAt(t, beforePlanForeignKeys)
	exec := func(q string) {
		t.Helper()
		_, err := raw.Exec(q)
		require.NoError(t, err, q)
	}
	exec(`INSERT INTO plans (id, thread_id, title, status, created_at, updated_at) VALUES ('old-plan', 'gone-thread', 'old', 1, now(), now())`)
	exec(`INSERT INTO tasks (id, plan_id, title, status, position, created_at, updated_at)
		VALUES ('old-task', 'old-plan', 'old', 1, 0, now(), now()), ('stray-task', 'gone-plan', 'old', 1, 0, now(), now())`)

	_, err := migrate(dsn)
	require.NoError(t, err)

	assert.Equal(t, 2, countRows(t, raw, `SELECT count(*) FROM pg_constraint
		WHERE conname IN ('plans_thread_id_fkey', 'tasks_plan_id_fkey') AND confdeltype = 'c' AND NOT convalidated`))

	// Writes that leave the key column alone.
	exec(`UPDATE plans SET status = 3, completed_at = now() WHERE id = 'old-plan'`)
	exec(`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active) VALUES ('p', 'u', 'p', '/p', now(), now(), now())`)
	exec(`UPDATE plans SET project_id = 'p' WHERE id = 'old-plan'`)
	exec(`UPDATE tasks SET status = 3 WHERE id IN ('old-task', 'stray-task')`)
	// A new task under an old plan: its key is to the plan, which is there.
	exec(`INSERT INTO tasks (id, plan_id, title, status, position, created_at, updated_at) VALUES ('new-task', 'old-plan', 'new', 1, 1, now(), now())`)

	_, err = raw.Exec(`INSERT INTO plans (id, thread_id, title, status, created_at, updated_at) VALUES ('p2', 'gone-thread', 'new', 1, now(), now())`)
	assert.ErrorContains(t, err, "plans_thread_id_fkey")
	_, err = raw.Exec(`INSERT INTO tasks (id, plan_id, title, status, position, created_at, updated_at) VALUES ('t2', 'gone-plan', 'new', 1, 0, now(), now())`)
	assert.ErrorContains(t, err, "tasks_plan_id_fkey")

	// Deleting an old plan takes its tasks.
	exec(`DELETE FROM plans WHERE id = 'old-plan'`)
	assert.Equal(t, 1, countRows(t, raw, `SELECT count(*) FROM tasks`), "only the task that had no plan")
}
