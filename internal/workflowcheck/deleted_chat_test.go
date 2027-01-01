// Copyright (c) 2026 Reliant Labs
package workflowcheck

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A check open on GitHub is concluded there after its run's chat is deleted
// for good: with the output the run had reported by then, or as a run that
// could not finish. The finished row keeps nothing of the run.
func TestACheckIsConcludedAfterItsChatIsDeleted(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reported   bool // the run's end is recorded, not yet synced
		conclusion string
		title      string
	}{
		{name: "the run was going", conclusion: ConclusionFailure, title: "Reliant could not run this check: re-run it"},
		{name: "the run had ended", reported: true, conclusion: ConclusionSuccess, title: "120 findings"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx := context.Background()
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := repo.DB().ExecContext(ctx, q, args...)
				require.NoError(t, err)
			}
			exec(`INSERT INTO projects (id, user_id, name, path, created_at, updated_at, last_active) VALUES ('p', 'u1', 'p', '/p', $1, $1, $1)`, t0)
			exec(`INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ('chat-1', 'c', 'p', 'u1', $1, $1, $1)`, t0)
			exec(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id) VALUES ('e1', 'u1', 'integration', 'e1', $1, 'launched', 'chat-1')`, t0)
			exec(`INSERT INTO workflow_check_runs (id, trigger_event_id, name, user_id, owner, repo, head_sha, timeout_seconds, next_sync_at, created_at)
				VALUES ('c1', 'e1', 'reliant/ci', 'u1', 'o', 'r', $2, 3600, $1, $1)`, t0, headSHA)

			gh, clk := newFakeGitHub(), &clock{now: t0}
			svc := newService(Deps{Store: store.NewWorkflowCheckRunExtStore(repo.ORM()), GitHub: gh, RunURL: HostedRunURL})
			svc.now = clk.Now
			sync := func() {
				t.Helper()
				n, err := svc.SyncOnce(ctx)
				require.NoError(t, err)
				require.Equal(t, 1, n)
			}
			sync()
			require.Len(t, gh.runs, 1)
			require.NotEqual(t, core.CheckStatusCompleted, gh.runs[101].Status, "the check is open on GitHub")

			clk.advance(2 * pollLive)
			if tc.reported {
				require.NoError(t, svc.Ended(ctx, "chat-1", core.WorkflowCheckEnding{Status: core.TriggerRunCompleted,
					Output: map[string]any{"title": "120 findings", "summary": "the review of Ada's change"}}))
			}
			require.NoError(t, store.RemoveChat(ctx, repo.ORM(), "chat-1"))
			sync()

			run := gh.runs[101]
			require.Equal(t, core.CheckStatusCompleted, run.Status)
			require.Equal(t, tc.conclusion, run.Conclusion)
			require.Equal(t, tc.title, run.Output.Title)
			var finished bool
			var row string
			require.NoError(t, repo.DB().QueryRowContext(ctx, `SELECT finished_at IS NOT NULL, c::text FROM workflow_check_runs c WHERE id = 'c1'`).Scan(&finished, &row))
			require.True(t, finished)
			require.NotContains(t, row, "120 findings")
			require.NotContains(t, row, "Ada")
		})
	}
}
