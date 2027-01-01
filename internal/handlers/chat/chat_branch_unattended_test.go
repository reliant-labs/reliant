// Copyright (c) 2025 Reliant Labs
package chat

import (
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A branch records that the history it continues came from a run nobody
// watched (chats.history_unattended): its own launch event says a person
// started it.

// newLaunchedByEnv is a finished source chat whose launch event is of kind.
func newLaunchedByEnv(t *testing.T, kind core.TriggerEventKind) *sourceDeletedEnv {
	t.Helper()
	e := &sourceDeletedEnv{branchContinueEnv: newBranchContinueEnv(t)}
	o := e.repo.ORM()
	temporal := endedTemporal{e.temporal}
	e.svc.deps.Temporal = temporal
	e.useEndedRuns(temporal)
	res, err := o.Bun().NewRaw("UPDATE trigger_events SET kind = ? WHERE chat_id = ?", string(kind), e.sourceID).Exec(e.ctx)
	require.NoError(t, err)
	changed, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, changed, "the source chat has one launch event")
	e.answer(t, e.sourceID, "source answer")
	return e
}

// branchAtEnd branches chatID at its last message.
func (e *sourceDeletedEnv) branchAtEnd(t *testing.T, chatID string) *reliantv1.Chat {
	t.Helper()
	msgs := e.transcript(t, chatID)
	require.NotEmpty(t, msgs)
	resp, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{ChatId: chatID, MessageId: msgs[len(msgs)-1].ID}))
	require.NoError(t, err)
	return resp.Msg.GetChat()
}

// converse sends a branch its first message and answers it.
func (e *sourceDeletedEnv) converse(t *testing.T, branchID string) {
	t.Helper()
	e.branchID = branchID
	e.startBranch(t, "branch question")
	e.answer(t, branchID, "branch answer")
}

func (e *sourceDeletedEnv) stored(t *testing.T, chatID string) *core.Chat {
	t.Helper()
	chat, err := store.NewChatsWithActivityExtStore(e.repo.ORM()).GetChat(e.ctx, chatID)
	require.NoError(t, err)
	return chat
}

func TestABranchOfAnUnattendedRunKeepsThatAboutItsHistory(t *testing.T) {
	t.Parallel()
	for _, kind := range core.UnattendedEventKinds() {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newLaunchedByEnv(t, core.TriggerEventKind(kind))
			branch := e.branchAtEnd(t, e.sourceID)
			assert.True(t, branch.GetHistoryUnattended())

			// The branch's own run is the person's; the history is not.
			e.converse(t, branch.GetId())
			stored := e.stored(t, branch.GetId())
			assert.Equal(t, string(core.TriggerEventKindChatStart), stored.LaunchKind)
			assert.True(t, stored.HistoryUnattended)

			assert.True(t, e.branchAtEnd(t, branch.GetId()).GetHistoryUnattended(), "a branch of the branch")
		})
	}
}

func TestABranchOfAPersonsChatHasNoUnattendedHistory(t *testing.T) {
	t.Parallel()
	e := newLaunchedByEnv(t, core.TriggerEventKindChatStart)
	branch := e.branchAtEnd(t, e.sourceID)
	assert.False(t, branch.GetHistoryUnattended())
	e.converse(t, branch.GetId())
	assert.False(t, e.branchAtEnd(t, branch.GetId()).GetHistoryUnattended())
}

func TestABranchKeepsItsUnattendedHistoryWhenItsSourceIsDeleted(t *testing.T) {
	t.Parallel()
	e := newLaunchedByEnv(t, core.TriggerEventKindSchedule)
	branch := e.branchAtEnd(t, e.sourceID)
	e.converse(t, branch.GetId())

	e.deleteSource(t)

	assert.True(t, e.stored(t, branch.GetId()).HistoryUnattended)
	assert.True(t, e.branchAtEnd(t, branch.GetId()).GetHistoryUnattended(), "a branch made after the source is gone")
}
