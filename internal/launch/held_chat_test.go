// Copyright (c) 2027 Reliant Labs
package launch

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A held chat that has not started is not started, its reasons ended or not,
// and nothing of the refused start is written. The same start goes through once
// the chat is released.
func TestLaunchPending_HeldChatIsNotStarted(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)
	spec := Spec{OwnerUserID: launchTestUserID, ChatID: chatID, Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("continue on the branch")}
	ev := Event{Kind: core.TriggerEventKindChatStart, DedupeKey: chatID}
	set := func(sql string) {
		_, err := repo.ORM().Exec(ctx, sql, chatID)
		require.NoError(t, err)
	}

	set(`INSERT INTO chat_holds (chat_id, reason) VALUES ($1, 'org_suspended')`)
	for range 2 {
		_, err := launcher.Launch(ctx, ev, spec)
		require.Error(t, err)
		assert.True(t, chathold.Held(err), "err = %v", err)
		assert.Empty(t, starter.startedIDs())
		messages, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{})
		require.NoError(t, err)
		assert.Empty(t, messages)
		_, err = store.GetTriggerEventByDedupe(ctx, repo.ORM(), ev.Kind, ev.DedupeKey)
		assert.ErrorIs(t, err, core.ErrTriggerEventNotFound)
		set(`UPDATE chat_holds SET ended_at = now() WHERE chat_id = $1`)
	}

	set(`DELETE FROM chat_holds WHERE chat_id = $1`)
	_, err := launcher.Launch(ctx, ev, spec)
	require.NoError(t, err)
	assert.Contains(t, starter.startedIDs(), chatID)
}
