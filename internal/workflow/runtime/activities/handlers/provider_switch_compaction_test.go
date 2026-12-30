// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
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

func TestCompactionExplicitModel(t *testing.T) {
	withAvailableDrivers(t, boundDrivers("", "anthropic"))
	captured := &capturedDriverOptions{}
	original := drivers.GetDriver
	drivers.GetDriver = captureDriverOptionsResolver(captured)
	t.Cleanup(func() { drivers.GetDriver = original })
	const chosen = "claude-4.5-haiku@anthropic"
	for _, selector := range []*reliantv1.ModelSelector{
		{Id: chosen},
		{Tags: []string{models.TagFast}, Providers: []string{"anthropic"}},
	} {
		turn := turnOn(&reliantv1.ModelSelector{Id: "claude-5.6-opus@anthropic"})
		explicit := &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: selector}}
		_, err := summarizeAfter(t, nil, &db.Chat{ID: "explicit", UserID: "u"}, "explicit", turn, RuntimeContext{}, explicit)
		require.NoError(t, err)
		require.NotEmpty(t, captured.Preferences)
		want := chosen
		if len(selector.Tags) > 0 {
			want = firstOn(t, models.TagFast, "anthropic")
		}
		assert.Equal(t, want, string(captured.Preferences[0].ModelID))
		assert.Equal(t, "claude-5.6-opus@anthropic", turn.Args.GetModel().GetLiteral().GetId(), "the recorded turn is unchanged")
	}
}

func TestCompactionExplicitModelWithoutRecordedTurn(t *testing.T) {
	for _, fallback := range []string{"", "gpt-6.1-sol@codex"} {
		t.Run("fallback="+fallback, func(t *testing.T) {
			withAvailableDrivers(t, boundDrivers("", "anthropic", "codex"))
			captured := &capturedDriverOptions{}
			original := drivers.GetDriver
			drivers.GetDriver = captureDriverOptionsResolver(captured)
			t.Cleanup(func() { drivers.GetDriver = original })
			h := NewIdempotencyTestHelper(t)
			t.Cleanup(h.Cleanup)
			ctx := context.Background()
			project := h.CreateTestProject(ctx, "explicit-project", "u")
			chat := h.CreateTestChat(ctx, "explicit-chat", project.ID, project.UserID)
			w := &wireThread{t: t, h: h, chat: chat, thread: chat.ID}
			w.user("retain the deployment plan")
			a := newTestCompact(t, h, nil)
			input := CompactInput{ChatID: chat.ID, Thread: chat.ID}.V3()
			input.Node.GetCompact().Force = &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}}
			const explicit = "claude-4.5-haiku@anthropic"
			input.Node.GetCompact().Model = turnOn(&reliantv1.ModelSelector{Id: explicit}).Args.Model
			input.Runtime.ManualFallback = fallback != ""
			input.Runtime.FallbackModel = fallback
			var out CompactOutput
			require.NoError(t, h.ExecuteActivity(a.Execute, input, &out))
			require.Empty(t, out.SkippedReason)
			require.NotNil(t, out.Message)
			require.NotEmpty(t, captured.Preferences)
			want := explicit
			if fallback != "" {
				want = fallback
			}
			assert.Equal(t, want, string(captured.Preferences[0].ModelID))
		})
	}
}

func TestProviderSwitchCompaction(t *testing.T) {
	const onAnthropic, onCodex = "claude-4.5-haiku@anthropic", "gpt-6.1-sol@codex"
	exact := func(id string) *types.ModelChoice { return &types.ModelChoice{ID: id} }
	for name, tc := range map[string]struct {
		model    *reliantv1.ModelSelector
		turn     turnRuntime
		live     RuntimeContext
		selected bool
		want     string // "" is held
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
		"the limit banner's fallback with the built-in explicit selector": {
			model: &reliantv1.ModelSelector{Id: onAnthropic}, live: RuntimeContext{ManualFallback: true, FallbackModel: onCodex}, selected: true, want: onCodex,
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
			var selected []*reliantv1.CelModelSelector
			if tc.selected {
				// The built-in agent passes inputs.model to compact.model.
				selected = append(selected, turn.Args.Model)
			}
			_, err := summarizeAfter(t, nil, &db.Chat{ID: "chat-1", UserID: "u"}, "thread-1", turn, tc.live, selected...)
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
