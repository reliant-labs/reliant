// Copyright (c) 2026 Reliant Labs

package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

// With more goals than a lookup reads, a goal past them is still named by its
// id, and no title is resolved from the part that was read.
func TestWorkTools_GoalLookupPastItsReadLimit(t *testing.T) {
	t.Parallel()
	w := newWorkWorld(t)
	chatID := w.chat(workAlice)
	const goals = workMaxGoalPages*work.MaxPageSize + 5
	// The second goal from the end has goal 7's title.
	_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO work_goals (id, org_id, title, created_by_kind, created_by_user_id, created_at)
		SELECT 'goal-' || n, $1, 'Goal ' || CASE WHEN n = $3::int - 1 THEN 7 ELSE n END, 'person', $2,
			timestamptz '2026-01-01' + n * interval '1 second'
		FROM generate_series(1, $3::int) n`, workOrg, workAlice, goals)
	require.NoError(t, err)

	for _, id := range []string{"goal-2005", "goal-7"} {
		out := workOK[ListWorkGoalsOutput](w, chatID, "", ToolListWorkGoals, map[string]any{"goal": " " + id + " "})
		require.Len(t, out.Goals, 1)
		assert.Equal(t, id, out.Goals[0].ID)
	}

	// "Goal 7" looks unique among the goals read and is not. A title held only
	// past them is not said to be missing.
	for _, title := range []string{"Goal 7", "Goal 2003"} {
		refused := w.refused(chatID, ToolListWorkGoals, map[string]any{"goal": title})
		assert.Contains(t, refused, "by its id", title)
	}
}
