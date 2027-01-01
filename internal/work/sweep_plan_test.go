// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/work"
)

// The sweep runs this page every minute on every deployment. It reads a partial
// index of active claims, never the table and its history: with nothing active,
// no rows at all; with people's claims, which never expire, piling up, only the
// runs' (work_claims_active_run_idx).
func TestListRunClaimsReadsOnlyActiveClaims(t *testing.T) {
	w := newWorld(t)
	task := w.task(ann, "a long history", work.CategoryReady)
	exec := func(q string, args ...any) {
		_, err := w.env.SQL.ExecContext(w.ctx, q, args...)
		require.NoError(t, err)
	}
	plan := func() string {
		exec(`ANALYZE work_claims`)
		found, err := w.env.SQL.QueryContext(context.Background(), `EXPLAIN SELECT * FROM work_claims
			WHERE state = 'active' AND holder_kind = 'run' AND id > '' ORDER BY id LIMIT 200`)
		require.NoError(t, err)
		defer found.Close()
		var lines []string
		for found.Next() {
			var line string
			require.NoError(t, found.Scan(&line))
			lines = append(lines, line)
		}
		require.NoError(t, found.Err())
		t.Log("\n" + strings.Join(lines, "\n"))
		return strings.Join(lines, "\n")
	}

	exec(`INSERT INTO work_claims (id, org_id, task_id, role, holder_kind, run_id, user_id, fence, state, ended_at)
		SELECT 'old-' || n, $1, $2, 'build', 'run', 'run-' || n, $3, n, 'released', now()
		FROM generate_series(1, 20000) n`, acme, task.ID, alice)
	nothing := plan()
	require.NotContains(t, nothing, "Seq Scan")
	require.Regexp(t, "work_claims_active(_run_idx|_key)", nothing)

	exec(`INSERT INTO work_claims (id, org_id, task_id, role, holder_kind, user_id, fence)
		SELECT 'mine-' || n, $1, $2, 'r-' || n, 'person', $3, 100000 + n
		FROM generate_series(1, 5000) n`, acme, task.ID, alice)
	require.Contains(t, plan(), "work_claims_active_run_idx")
}
