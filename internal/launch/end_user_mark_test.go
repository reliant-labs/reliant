// Copyright (c) 2026 Reliant Labs
package launch

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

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

		row := newEventRow(Event{Kind: kind, DedupeKey: "d", Payload: payload}, "owner", "chat", "builtin://agent", nil, startRecord{})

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
