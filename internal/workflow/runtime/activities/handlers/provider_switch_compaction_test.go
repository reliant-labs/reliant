// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A compaction runs where the thread's next turn would: on the model its last
// turn ran on while the chat's provider is the same, and by the rules of a
// call_llm turn once the user has moved the chat to another. It never resolves
// on a provider the chat is not bound to.
//
// These tests inject the user's connected providers. The old provider stays
// connected throughout: any fallthrough lands there.

// boundDrivers is every named provider configured with a key; disabled
// providers are connected but report every model as unavailable.
func boundDrivers(disabled string, ids ...string) models.AvailableDrivers {
	out := models.AvailableDrivers{Drivers: map[models.DriverID]models.DriverConfig{}}
	for _, id := range ids {
		out.Drivers[models.DriverID(id)] = models.DriverConfig{DriverID: models.DriverID(id), Enabled: true, APIKey: "k-" + id}
	}
	if disabled != "" {
		out.Availability = func(driver, _ string) models.ModelAvailability {
			return models.ModelAvailability{Disabled: driver == disabled, Reason: "disabled for this account (test)"}
		}
	}
	return out
}

func TestProviderSwitchCompaction(t *testing.T) {
	const onAnthropic, onCodex = "claude-4.5-haiku@anthropic", "gpt-6.1-sol@codex"
	exact := func(id string) *types.ModelChoice { return &types.ModelChoice{ID: id} }
	for name, tc := range map[string]struct {
		model *reliantv1.ModelSelector
		turn  turnRuntime
		live  RuntimeContext
		want  string // "" is held
	}{
		"same binding: the turn's model, whatever the chat's is now": {
			model: &reliantv1.ModelSelector{Id: onCodex}, turn: turnRuntime{ChatProvider: "codex"},
			live: RuntimeContext{ChatProvider: "codex", ChatModel: exact("gpt-6.2-sol@codex")}, want: onCodex,
		},
		"never bound: the turn's model": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, live: RuntimeContext{ChatModel: exact(onCodex)}, want: onAnthropic,
		},
		"bound since: a root runs the chat's model there": {
			model: &reliantv1.ModelSelector{Id: onAnthropic},
			live:  RuntimeContext{ChatProvider: "codex", ChatModel: exact(onCodex)}, want: onCodex,
		},
		"moved back: a root runs the chat's model there": {
			model: &reliantv1.ModelSelector{Id: onCodex}, turn: turnRuntime{ChatProvider: "codex"},
			live: RuntimeContext{ChatProvider: "anthropic", ChatModel: exact(onAnthropic)}, want: onAnthropic,
		},
		"bound since, no known chat model: held": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, live: RuntimeContext{ChatProvider: "codex"},
		},
		"bound since: a sub-agent recovers its preset's tags": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, turn: turnRuntime{SpawnDepth: 1, PresetModelTags: []string{models.TagFast}},
			live: RuntimeContext{ChatProvider: "codex", Descendant: true, ChatModel: exact(onCodex)}, want: firstOn(t, models.TagFast, "codex"),
		},
		"bound since: a sub-agent whose model the user chose is held": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, turn: turnRuntime{SpawnDepth: 1, ThreadModelChosen: true},
			live: RuntimeContext{ChatProvider: "codex", ChatModel: exact(onCodex)},
		},
		"the limit banner's fallback": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, live: RuntimeContext{ManualFallback: true, FallbackModel: onCodex}, want: onCodex,
		},
	} {
		t.Run(name, func(t *testing.T) {
			withAvailableDrivers(t, boundDrivers("", "anthropic", "codex", "openai"))
			captured := &capturedDriverOptions{}
			original := drivers.GetDriver
			drivers.GetDriver = captureDriverOptionsResolver(captured)
			t.Cleanup(func() { drivers.GetDriver = original })

			turn := turnOn(tc.model)
			turn.Runtime = tc.turn
			_, err := summarizeAfter(t, nil, &db.Chat{ID: "chat-1", UserID: "u"}, "thread-1", turn, tc.live)
			if tc.want == "" {
				requireProviderSwitchHold(t, nil, err)
				assert.Empty(t, captured.Preferences, "a held compaction must not have built any driver")
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, captured.Preferences)
			assert.Equal(t, tc.want, string(captured.Preferences[0].ModelID))
		})
	}
}
