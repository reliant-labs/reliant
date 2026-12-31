// Copyright (c) 2026 Reliant Labs
package account

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// refusingPlatform allows the deletion when asked first and refuses it when
// told to delete.
type refusingPlatform struct{ stubControlPlane }

func (p *refusingPlatform) DeleteCurrentUserAccount(context.Context, string) (*controlplane.AccountDeletionResult, error) {
	return &controlplane.AccountDeletionResult{Blockers: []controlplane.AccountDeletionBlocker{{Detail: "Cancel your subscription first."}}}, nil
}

// Only runs that are open, or ended just now, are ended before the deletion,
// however many the account ever had. When the platform then refuses, the old
// conversations are as they were and nothing marks their runs as deleted, so
// each can go on.
func TestDeleteAccount_OldRunsCostNothingAndARefusalLeavesThemAsTheyWere(t *testing.T) {
	for _, history := range []int{0, 5000} {
		t.Run(fmt.Sprint(history), func(t *testing.T) {
			env := storetest.New(t)
			exec := func(query string, args ...any) {
				t.Helper()
				_, err := env.SQL.ExecContext(t.Context(), query, args...)
				require.NoError(t, err)
			}
			long := time.Now().UTC().Add(-30 * 24 * time.Hour)
			exec(`INSERT INTO chats (id, user_id, project_id, title, created_at, updated_at, last_active)
				SELECT 'chat-' || n, 'u-runs', $1, 'a chat', now(), now(), now() FROM generate_series(0, $2::int) n`, storetest.SeedProjectID, history)
			exec(`INSERT INTO workflows (id, chat_id, thread, workflow_name, state, stop_reason, created_at, completed_at)
				SELECT 'chat-' || n, 'chat-' || n, 'chat-' || n, 'builtin://agent', 3, 2, $1::timestamptz, $1::timestamptz FROM generate_series(1, $2::int) n`, long, history)
			exec(`INSERT INTO workflows (id, chat_id, thread, workflow_name, state, stop_reason, created_at)
				VALUES ('chat-0', 'chat-0', 'chat-0', 'builtin://agent', 2, 0, now())`)
			rows := func(query string, args ...any) int {
				t.Helper()
				var n int
				require.NoError(t, env.SQL.QueryRowContext(t.Context(), query, args...).Scan(&n))
				return n
			}
			temporal := &accountRuns{}
			purger := &scriptedPurger{}
			svc := NewTestAccount(t, WithAccountDeps(Deps{
				Logger: testkit.Logger(t), Config: config.Defaults(), Purger: purger,
				OpenRuns: store.NewWorkflowExtStore(env.ORM), Runs: temporal, ControlPlane: &refusingPlatform{},
			}))

			_, err := svc.DeleteAccount(accountAuthedCtx("u-runs", "owner@example.com"), deleteReq("owner@example.com"))

			require.ErrorContains(t, err, "Cancel your subscription first.")
			// The one open run, once in each of the two passes: the fake ends
			// it without writing its row.
			assert.Equal(t, []string{"chat-0", "chat-0"}, temporal.ended)
			assert.Empty(t, purger.calls)
			assert.Equal(t, history, rows(`SELECT count(*) FROM workflows WHERE state = 3 AND stop_reason = 2 AND completed_at = $1`, long))
			assert.Equal(t, history+1, rows(`SELECT count(*) FROM chats WHERE user_id = 'u-runs'`))
			assert.Zero(t, rows(`SELECT count(*) FROM purged_workflows`))
			assert.Zero(t, rows(`SELECT count(*) FROM purged_chats`))
		})
	}
}
