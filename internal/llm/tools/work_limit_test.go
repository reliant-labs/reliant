// Copyright (c) 2026 Reliant Labs

package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

// A full board reaches the agent as a tool error that says what is full and
// not to try again.
func TestWorkTools_ALimitIsAPlainRefusal(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t)
	chatID := w.chat(workAlice)
	task := w.task("discussed", work.CategoryReady)
	_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO work_comments (id, org_id, task_id, author_kind, author_user_id, body)
		SELECT 'c-' || n, $1, $2, 'agent', $3, 'seeded' FROM generate_series(1, $4::int) n`, workOrg, task.ID, workAlice, work.MaxAgentComments)
	require.NoError(t, err)

	refused := w.refused(chatID, ToolCommentWorkTask, map[string]any{"task": task.Number, "body": "again"})
	assert.Contains(t, refused, "This task has 500 comments by agents")
	assert.Contains(t, refused, "Trying again will not help")
}
