// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/store"
)

// Branching a chat and continuing one in a project create chats, as a launch
// does. One that comes while the account's data is being deleted waits, then
// finds nothing to start from: it answers "not found" and leaves no row.
func TestNewChatsDuringAnAccountPurgeFindNothing(t *testing.T) {
	for name, prepare := range map[string]func(f *moveFixture) func() error{
		"branch": func(f *moveFixture) func() error {
			project, _ := f.project(moveUser, "source")
			chat, message := setupBranchAtomicitySource(f.t, f.repo, f.ctx, project)
			_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET user_id = ? WHERE id = ?`, moveUser, chat).Exec(f.ctx)
			require.NoError(f.t, err)
			return func() error {
				_, err := f.service.BranchChat(f.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: chat, MessageId: message}))
				return err
			}
		},
		"continue in a project": func(f *moveFixture) func() error {
			project, worktree := f.project(moveUser, "source")
			destination, _ := f.project(moveUser, "destination")
			chat := f.chat(project, worktree, nil)
			_, err := f.repo.ORM().Bun().NewRaw(`UPDATE chats SET general_chat = true WHERE id = ?`, chat).Exec(f.ctx)
			require.NoError(f.t, err)
			return func() error {
				_, err := f.service.ContinueChatInProject(f.ctx, connect.NewRequest(&reliantv1.ContinueChatInProjectRequest{ChatId: chat, ProjectId: destination}))
				return err
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newMoveFixture(t)
			create := prepare(f)
			count := func(ctx context.Context, query string) int {
				t.Helper()
				var n int
				require.NoError(t, f.repo.ORM().Bun().NewRaw(query).Scan(ctx, &n))
				return n
			}
			waiting := func(ctx context.Context) int {
				return count(ctx, `SELECT count(*) FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event = 'advisory'`)
			}
			purger := purgetest.New(t, f.repo)
			purged, created := make(chan error, 1), make(chan error, 1)

			// The usage lock, held here, stops the purge once it has the org
			// lock, before it deletes anything.
			require.NoError(t, f.repo.ORM().RunTx(f.ctx, orm.ReadCommitted, func(ctx context.Context) error {
				if _, err := f.repo.ORM().Bun().NewRaw(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, store.LLMUsageUserLockKey(moveUser)).Exec(ctx); err != nil {
					return err
				}
				go func() {
					_, err := purger.Purge(context.WithoutCancel(f.ctx), moveUser)
					purged <- err
				}()
				testkit.Eventually(t, "the purge has the org lock", func() bool { return waiting(ctx) == 1 })
				go func() { created <- create() }()
				testkit.Eventually(t, "the new chat waits for the purge", func() bool { return waiting(ctx) == 2 })
				return nil
			}))

			require.NoError(t, testkit.Receive(t, "the purge", purged))
			err := testkit.Receive(t, "the new chat", created)
			require.Error(t, err)
			assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%v", err)
			for _, table := range []string{"chats", "workflows", "projects"} {
				assert.Zero(t, count(f.ctx, `SELECT count(*) FROM `+table), table)
			}
		})
	}
}
