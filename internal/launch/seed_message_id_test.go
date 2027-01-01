// Copyright (c) 2026 Reliant Labs

package launch

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// The launch event names the user message the launch seeded, which is how a
// later message is told from the launch's own (store.PromptedFromOutside). The
// launcher writes the key over whatever a source put there.
func TestLaunchRecordsTheSeedMessageID(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), &fakeStarter{})

	cases := []struct {
		name string
		// kind of the launch; only an agent's start_run may seed no message.
		kind     core.TriggerEventKind
		messages []SeedMessage
		client   string
		want     int // user messages on the thread
	}{
		{name: "prompt", kind: core.TriggerEventKindSchedule, messages: userSeed("scheduled"), want: 1},
		{name: "client id", kind: core.TriggerEventKindSchedule, messages: userSeed("scheduled"), client: uuid.NewString(), want: 1},
		{name: "no prompt", kind: core.TriggerEventKindAgentStartRun, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatID := uuid.NewString()
			ev := Event{
				Kind: tc.kind, DedupeKey: "fire-" + chatID,
				Payload: map[string]any{core.TriggerPayloadSeedMessageID: "from-the-source"},
			}
			result, err := launcher.Launch(ctx, ev, Spec{
				OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
				Workflow: "builtin://agent", Params: mockModelParams(t), Messages: tc.messages,
				ClientMessageID: tc.client,
			})
			require.NoError(t, err)

			event, err := store.GetTriggerEventByChatID(ctx, repo.ORM(), chatID)
			require.NoError(t, err)
			recorded, ok := event.Payload[core.TriggerPayloadSeedMessageID].(string)
			require.True(t, ok, "the key is always written")

			rootThread := chatID
			messages, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{Thread: &rootThread, Limit: 10})
			require.NoError(t, err)
			require.Len(t, messages, tc.want)
			if tc.want == 0 {
				assert.Empty(t, recorded)
				return
			}
			assert.Equal(t, messages[0].ID, recorded)
			assert.Equal(t, result.UserMessageID, recorded)
			if tc.client != "" {
				assert.Equal(t, tc.client, recorded)
			}
		})
	}
}

// A pending chat's first start records its seed message's id as well.
func TestLaunchPendingRecordsTheSeedMessageID(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), &fakeStarter{})
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)

	ev, spec := chatStartSpec(t, chatID, "builtin://agent", "continue on the branch")
	result, err := launcher.Launch(ctx, ev, spec)
	require.NoError(t, err)

	require.NotEmpty(t, result.UserMessageID)
	assert.Equal(t, result.UserMessageID, eventsFor(t, ctx, repo, chatID).Payload[core.TriggerPayloadSeedMessageID])
}
