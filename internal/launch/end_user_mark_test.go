// Copyright (c) 2026 Reliant Labs
package launch

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A sender's keys are not the server's mark: a webhook event that carries them
// launches as an ordinary run, on its machine.
func TestLaunchOfASendersEventWithEndUserKeysIsAnOrdinaryRun(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), &fakeStarter{})
	payload := map[string]any{"body": "hello"}
	runevents.WriteEndUserMark(payload, runevents.MarkOfEndUser("eu-a"))

	result, err := launcher.Launch(ctx, Event{
		Kind: core.TriggerEventKindWebhook, DedupeKey: "hook-" + uuid.NewString(), OccurredAt: time.Now().UTC(), Payload: payload,
	}, Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent",
		Params: mockModelParams(t), Messages: userSeed("go"), DaemonID: "daemon-x",
	})
	require.NoError(t, err)

	chat, err := store.GetChat(ctx, repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.False(t, chat.NoMachine)
	require.NotNil(t, chat.ActiveDaemonID)
	assert.Equal(t, "daemon-x", *chat.ActiveDaemonID)
	has, err := store.ChatHasEndUser(ctx, repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.False(t, has)
	row, err := store.GetTriggerEventByChatID(ctx, repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.Equal(t, "hello", row.Payload["body"])
	assert.NotContains(t, row.Payload, runevents.EndUserRunKey)
}

// The launch event is the one place the end-user keys are read from, so it
// keeps them only on the kinds the server writes them on, whatever the event
// it was built from carried.
func TestLaunchEventKeepsEndUserKeysOnlyFromTheServer(t *testing.T) {
	t.Parallel()
	for kind, keeps := range map[core.TriggerEventKind]bool{
		core.TriggerEventKindChatStart:     false,
		core.TriggerEventKindSchedule:      false,
		core.TriggerEventKindWebhook:       false,
		core.TriggerEventKindIntegration:   false,
		core.TriggerEventKindRecordDue:     false,
		core.TriggerEventKindManualRun:     false,
		core.TriggerEventKindBuilderTest:   false,
		core.TriggerEventKindCLIRun:        false,
		core.TriggerEventKindWorkflowEvent: true,
		core.TriggerEventKindAgentStartRun: true,
	} {
		payload := map[string]any{"other": "kept"}
		runevents.WriteEndUserMark(payload, runevents.MarkOfEndUser("eu-a"))

		ev := serversMarkOnly(Event{Kind: kind, DedupeKey: "d", Payload: payload})
		row := newEventRow(ev, "owner", "chat", "builtin://agent", nil, startRecord{})

		assert.Equal(t, runevents.MarkOfEndUser("eu-a"), runevents.ReadEndUserMark(payload), "the caller's payload is as it was")

		assert.Equal(t, "kept", row.Payload["other"], kind)
		if keeps {
			assert.Equal(t, runevents.MarkOfEndUser("eu-a"), runevents.ReadEndUserMark(row.Payload), kind)
			continue
		}
		for _, key := range []string{runevents.EndUserRunKey, runevents.EndUserRunOfKey, runevents.EndUserFieldsKey} {
			assert.NotContains(t, row.Payload, key, kind)
		}
	}
}
