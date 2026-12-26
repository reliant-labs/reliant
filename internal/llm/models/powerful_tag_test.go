// Copyright (c) 2025 Reliant Labs
package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allTestProviders is every driver the embedded catalog references, so a
// resolution here is constrained by definition order and tags alone rather
// than by which credentials happen to exist.
var allTestProviders = []string{
	"anthropic", "openai", "openrouter", "reliant",
	"gemini", "vertexai", "codex", "copilot", "ollama",
	"antigravity",
}

// `powerful` is the frontier tier that sits above flagship. List position is
// resolution priority, so this pins which model a bare [powerful] selector
// picks — inserting a model earlier in the tag's list would otherwise repoint
// it silently.
//
// TestResolve_PowerfulPrefersFable52 pins the answer per provider.
func TestResolve_PowerfulTagTargetIsPinned(t *testing.T) {
	reg := MustGetRegistry()

	resolved, err := reg.Resolve(ModelSelector{Tags: []string{TagPowerful}}, allTestProviders)
	require.NoError(t, err)
	assert.Equal(t, "claude-5.2-fable", resolved.Definition.ID)
}

// Claude 5.2 Fable leads [powerful] on every provider that serves it. The
// reliant gateway, or an account that is not served 5.2, falls back to 5.1 at
// the same xhigh effort, never further down the list.
func TestResolve_PowerfulPrefersFable52(t *testing.T) {
	reg := MustGetRegistry()
	powerful := ModelSelector{Tags: []string{TagPowerful}}

	for _, providers := range [][]string{
		{"claude"},
		append([]string{"claude"}, allTestProviders...),
	} {
		resolved, err := reg.Resolve(powerful, providers)
		require.NoError(t, err)
		assert.Equal(t, "claude-5.2-fable", resolved.Definition.ID, "providers %v", providers)
		assert.Equal(t, "claude", resolved.Provider.Driver)
		assert.Equal(t, "claude-fable-5-2", resolved.Provider.APIModel)
		assert.Equal(t, "xhigh", resolved.ThinkingLevel)
	}

	for provider, want := range map[string]string{
		"anthropic":  "claude-5.2-fable",
		"openrouter": "claude-5.2-fable",
		"vertexai":   "claude-5.2-fable",
		// No reliant mapping until control-plane prices and routes 5.2.
		"reliant": "claude-5.1-fable",
	} {
		resolved, err := reg.Resolve(powerful, []string{provider})
		require.NoError(t, err)
		assert.Equal(t, want, resolved.Definition.ID, "provider %s", provider)
		assert.Equal(t, provider, resolved.Provider.Driver)
		assert.Equal(t, "xhigh", resolved.ThinkingLevel)
	}

	// A subscription account that is not served 5.2 yet stays on the
	// subscription, at 5.1.
	no52 := reg.WithAvailability(func(driver, modelID string) ModelAvailability {
		if driver == "claude" && modelID == "claude-5.2-fable" {
			return ModelAvailability{Disabled: true, Reason: "not on this plan"}
		}
		return ModelAvailability{}
	})
	resolved, err := no52.Resolve(powerful, []string{"claude"})
	require.NoError(t, err)
	assert.Equal(t, "claude-5.1-fable", resolved.Definition.ID)
	assert.Equal(t, "claude", resolved.Provider.Driver)
	assert.Equal(t, "claude-fable-5-1", resolved.Provider.APIModel)
	assert.Equal(t, "xhigh", resolved.ThinkingLevel)
}

// Every powerful entry runs its model at a top-tier effort — that is what
// "powerful models think harder" means. An entry that ran at medium would
// quietly undercut the whole point of the tier.
func TestPowerfulEntriesRunAtTopTierEffort(t *testing.T) {
	reg := MustGetRegistry()

	entries := reg.TagEntries(TagPowerful)
	require.NotEmpty(t, entries, "expected at least one powerful entry")

	for _, entry := range entries {
		model, ok := reg.GetDefinition(entry.Model)
		require.True(t, ok)
		levels := model.Capabilities.ThinkingLevels
		require.NotEmpty(t, levels, "%s: powerful model must declare thinking levels", model.ID)

		// `max`/`ultra` exist but are opt-in, so the bar is xhigh where the
		// model supports it and the top declared level otherwise.
		want := "xhigh"
		if !contains(levels, want) {
			want = levels[len(levels)-1]
		}
		assert.Equal(t, want, entry.ThinkingLevel,
			"%s: powerful entry should run at its model's top practical thinking level", model.ID)
	}
}

// The tag must list exactly the models we intended, in resolution order.
func TestPowerfulTagMembership(t *testing.T) {
	reg := MustGetRegistry()

	var ids []string
	for _, model := range reg.GetModelsByTag(TagPowerful) {
		ids = append(ids, model.ID)
	}

	// claude-5.5-opus is deliberately ABSENT: it is the flagship pick, and
	// listing it here would collapse the two tiers onto one model.
	// gpt-6-sol is deliberately ABSENT: it is the GPT-6 flagship pick. Powerful
	// stays on astra for GPT users, with 5.6 Sol as the codex-only frontier.
	//
	// The last is per-provider coverage, not a frontier pick: copilot
	// serves nothing above it, and a provider that cannot answer
	// [powerful] fails outright for a user who has only that provider. They sit
	// at the END, so they are reached only when every real frontier model is
	// unservable — see TestEveryProviderImplementsEveryCoreTag.
	// claude-5.2-fable leads, with claude-5.1-fable right after it as the
	// fallback where 5.2 is not served.
	assert.Equal(t, []string{
		"claude-5.2-fable",
		"claude-5.1-fable",
		"gpt-6.3-astra",
		"gpt-6.2-astra",
		"gpt-6.1-astra",
		"gpt-6-astra",
		"gpt-5.6-sol",
		"gemini-3.8-flash",
		"vertex-claude-5.2-fable",
		"vertex-claude-5.1-fable",
		"claude-5-sonnet",
	}, ids)
}

// Opus 5.5 must be reachable on all four providers the product exposes, with
// the bare api_model everywhere except openrouter, which namespaces it. Note
// the api_model is claude-opus-5-5, NOT claude-opus-5.5 — the capture's wire
// spelling uses dashes, and the dotted form is the catalog id only.
func TestClaude55OpusProviderMappings(t *testing.T) {
	reg := MustGetRegistry()

	def, ok := reg.GetDefinition("claude-5.5-opus")
	require.True(t, ok)

	got := make(map[string]string, len(def.Providers))
	for _, p := range def.Providers {
		got[p.Driver] = p.APIModel
	}

	assert.Equal(t, map[string]string{
		"claude":     "claude-opus-5-5",
		"anthropic":  "claude-opus-5-5",
		"openrouter": "anthropic/claude-opus-5.5",
		"reliant":    "claude-opus-5-5",
		"vertexai":   "claude-opus-5-5",
	}, got)

	assert.Equal(t, "adaptive", def.DriverSettings.ThinkingMode)

	// The 2.1.280 capture sends max_tokens 128000 — double every other Claude
	// entry. A copy-pasted 64000 would silently halve the output ceiling.
	assert.Equal(t, 128000, def.Capabilities.MaxOutputTokens)
}

// Opus 5.6 is the flagship pick on EVERY provider that serves it, not just on
// whichever one happens to sort first. A user with only Vertex configured must
// get the same answer from [flagship] as a user with only Anthropic — the two
// catalog entries (claude-5.6-opus and vertex-claude-5.6-opus) exist precisely
// so that holds, and each must lead its own section of the file.
//
// The Reliant gateway is the exception until it serves 5.6: its users keep
// getting Opus 5.5 (TestGatewayUsersStayOn55UntilTheGatewayServes56).
func TestFlagshipResolvesToOpus56OnEveryProvider(t *testing.T) {
	reg := MustGetRegistry()

	for _, provider := range []string{"anthropic", "openrouter", "vertexai"} {
		t.Run(provider, func(t *testing.T) {
			resolved, err := reg.Resolve(
				ModelSelector{Tags: []string{TagFlagship}},
				[]string{provider},
			)
			require.NoError(t, err)

			// claude-5.6-opus carries its OWN vertexai mapping and leads the
			// flagship list, so it wins for every provider — the dedicated
			// vertex-claude-5.6-opus entry is never what a bare [flagship]
			// selector reaches. That entry exists for explicit id selection and
			// for parity with the other vertex-* duplicates; the assertion that
			// matters is that both spellings reach the same wire model.
			assert.Equal(t, "claude-5.6-opus", resolved.Definition.ID)
			assert.Equal(t, provider, resolved.Provider.Driver)
			assert.Equal(t, "claude-opus-5-6", strings.ReplaceAll(resolvedAPIModelSuffix(resolved.Provider.APIModel), "5.6", "5-6")) // openrouter spells it 5.6
		})
	}

	// The dedicated Vertex entry is reachable by explicit id and lands on the
	// same wire model, so the two spellings can never diverge.
	byID, err := reg.Resolve(ModelSelector{ID: "vertex-claude-5.6-opus"}, []string{"vertexai"})
	require.NoError(t, err)
	assert.Equal(t, "vertexai", byID.Provider.Driver)
	assert.Equal(t, "claude-opus-5-6", byID.Provider.APIModel)
}

// Opus and Sonnet 5.6 are reachable on every provider that serves them, under
// the dashed wire spelling (openrouter namespaces and dots it). Sonnet has no
// vertexai mapping of its own: Vertex users reach it as vertex-claude-5.6-sonnet.
// Neither has a reliant mapping until the gateway serves them.
// Both carry the 5.6 driver settings, without which the chat loses the model's
// narration (thinking_display) or 400s once the tool list changes mid-chat
// (thinking_block_binding).
func TestClaude56ProviderMappings(t *testing.T) {
	reg := MustGetRegistry()

	for id, want := range map[string]map[string]string{
		"claude-5.6-opus": {
			"claude":     "claude-opus-5-6",
			"anthropic":  "claude-opus-5-6",
			"openrouter": "anthropic/claude-opus-5.6",
			"vertexai":   "claude-opus-5-6",
		},
		"claude-5.6-sonnet": {
			"claude":     "claude-sonnet-5-6",
			"anthropic":  "claude-sonnet-5-6",
			"openrouter": "anthropic/claude-sonnet-5.6",
		},
		"vertex-claude-5.6-opus":   {"vertexai": "claude-opus-5-6"},
		"vertex-claude-5.6-sonnet": {"vertexai": "claude-sonnet-5-6"},
	} {
		t.Run(id, func(t *testing.T) {
			def, ok := reg.GetDefinition(id)
			require.True(t, ok)

			got := make(map[string]string, len(def.Providers))
			for _, p := range def.Providers {
				got[p.Driver] = p.APIModel
			}
			assert.Equal(t, want, got)

			assert.Equal(t, "adaptive", def.DriverSettings.ThinkingMode)
			assert.Equal(t, "omit", def.DriverSettings.TemperatureMode)
			assert.Equal(t, "summarized", def.DriverSettings.ThinkingDisplay)
			assert.Equal(t, "drop_block", def.DriverSettings.ThinkingBlockBinding)
			if _, onVertex := want["vertexai"]; onVertex {
				assert.Equal(t, "global", def.DriverSettings.VertexLocation, "no regional Vertex endpoint serves %s", id)
			}
			assert.Equal(t, 1000000, def.Capabilities.MaxContextWindow)
			assert.Equal(t, 128000, def.Capabilities.MaxOutputTokens)
		})
	}
}

// Haiku 5.5 and Fable 5.2 are reachable on every provider that serves them, with
// the settings their API needs: summaries (thinking comes back empty without
// them) and drop_block (a changed prefix 400s without it).
func TestClaudeHaiku55AndFable52ProviderMappings(t *testing.T) {
	reg := MustGetRegistry()

	for id, want := range map[string]map[string]string{
		"claude-5.5-haiku": {
			"claude":     "claude-haiku-5-5",
			"anthropic":  "claude-haiku-5-5",
			"openrouter": "anthropic/claude-haiku-5.5",
		},
		"claude-5.2-fable": {
			"claude":     "claude-fable-5-2",
			"anthropic":  "claude-fable-5-2",
			"openrouter": "anthropic/claude-fable-5.2",
			"vertexai":   "claude-fable-5-2",
		},
		"vertex-claude-5.5-haiku": {"vertexai": "claude-haiku-5-5"},
		"vertex-claude-5.2-fable": {"vertexai": "claude-fable-5-2"},
	} {
		t.Run(id, func(t *testing.T) {
			def, ok := reg.GetDefinition(id)
			require.True(t, ok)

			got := make(map[string]string, len(def.Providers))
			for _, p := range def.Providers {
				got[p.Driver] = p.APIModel
			}
			assert.Equal(t, want, got)

			assert.True(t, def.Capabilities.CanReason)
			assert.Equal(t, []string{"low", "medium", "high", "xhigh"}, def.Capabilities.ThinkingLevels)
			assert.Equal(t, "adaptive", def.DriverSettings.ThinkingMode)
			assert.Equal(t, "omit", def.DriverSettings.TemperatureMode)
			assert.Equal(t, "summarized", def.DriverSettings.ThinkingDisplay)
			assert.Equal(t, "drop_block", def.DriverSettings.ThinkingBlockBinding)
			if _, onVertex := want["vertexai"]; onVertex {
				assert.Equal(t, "global", def.DriverSettings.VertexLocation, "no regional Vertex endpoint serves %s", id)
			}
		})
	}

	for _, id := range []string{"claude-5.5-haiku", "vertex-claude-5.5-haiku"} {
		assert.ElementsMatch(t, []string{TagFast, TagCheap}, reg.TagsOf(id))
	}
}

func TestHaiku55LeadsFastAndCheap(t *testing.T) {
	reg := MustGetRegistry()
	for _, tag := range []string{TagFast, TagCheap} {
		for provider, want := range map[string]string{
			"claude":     "claude-5.5-haiku",
			"anthropic":  "claude-5.5-haiku",
			"openrouter": "claude-5.5-haiku",
			"vertexai":   "vertex-claude-5.5-haiku",
			"reliant":    "claude-4.5-haiku",
			"copilot":    "claude-4.5-haiku",
		} {
			t.Run(tag+"/"+provider, func(t *testing.T) {
				resolved, err := reg.Resolve(ModelSelector{Tags: []string{tag}}, []string{provider})
				require.NoError(t, err)
				assert.Equal(t, want, resolved.Definition.ID)
				if strings.Contains(want, "5.5") {
					assert.Equal(t, "high", resolved.ThinkingLevel)
				}
			})
		}
		unavailable := reg.WithAvailability(func(driver, modelID string) ModelAvailability {
			return ModelAvailability{Disabled: driver == "claude" && modelID == "claude-5.5-haiku"}
		})
		resolved, err := unavailable.Resolve(ModelSelector{Tags: []string{tag}}, []string{"claude"})
		require.NoError(t, err)
		assert.Equal(t, "claude-4.5-haiku", resolved.Definition.ID)
	}
}

// The gateway driver reports no availability of its own, so a `reliant` mapping
// is all it takes for a tier to resolve there. 5.6 has none until control-plane
// prices and routes it; until then a gateway-only user's tiers stay on 5.5
// rather than resolving to a model the gateway refuses.
func TestGatewayUsersStayOn55UntilTheGatewayServes56(t *testing.T) {
	reg := MustGetRegistry()
	for tag, want := range map[string]string{
		TagFlagship:  "claude-5.5-opus",
		TagReasoning: "claude-5.5-opus",
		TagModerate:  "claude-5.5-sonnet",
	} {
		resolved, err := reg.Resolve(ModelSelector{Tags: []string{tag}}, []string{"reliant"})
		require.NoError(t, err)
		assert.Equal(t, want, resolved.Definition.ID, tag)
	}
}

// resolvedAPIModelSuffix strips openrouter's `anthropic/` namespace so one
// assertion covers every provider's spelling of the same wire model.
func resolvedAPIModelSuffix(apiModel string) string {
	if idx := strings.LastIndex(apiModel, "/"); idx != -1 {
		return apiModel[idx+1:]
	}
	return apiModel
}

// Flagship and powerful must stay DIFFERENT models. Listing 5.5 under
// `powerful` ahead of fable would collapse the two tiers onto one model
// without any test failing on the tag list alone.
func TestFlagshipAndPowerfulResolveToDifferentModels(t *testing.T) {
	reg := MustGetRegistry()

	flagship, err := reg.Resolve(ModelSelector{Tags: []string{TagFlagship}}, allTestProviders)
	require.NoError(t, err)
	powerful, err := reg.Resolve(ModelSelector{Tags: []string{TagPowerful}}, allTestProviders)
	require.NoError(t, err)

	assert.Equal(t, "claude-5.6-opus", flagship.Definition.ID)
	assert.Equal(t, "claude-5.2-fable", powerful.Definition.ID)

	for _, id := range []string{"claude-5.6-opus", "vertex-claude-5.6-opus", "claude-5.5-opus", "vertex-claude-5.5-opus"} {
		tags := reg.TagsOf(id)
		assert.Contains(t, tags, TagFlagship, "%s must be flagship", id)
		assert.NotContains(t, tags, TagPowerful,
			"%s must not be powerful — it would steal the powerful tier too", id)
	}
}

// Adding models reorders nothing unless we say so. Pin the global winners so
// an edit to a tag list has to change them on purpose.
func TestResolve_ExistingTagTargetsUnchangedByNewModels(t *testing.T) {
	reg := MustGetRegistry()

	// Haiku 5.5 now leads fast and cheap. Resolution filters to configured
	// providers, so the global pins are canaries for accidental reordering.
	for tag, want := range map[string]string{
		// claude-5.6-opus leads flagship. This moved from claude-5.5-opus
		// deliberately when 5.6 shipped (and from claude-5-opus when 5.5 did).
		TagFlagship: "claude-5.6-opus",
		// claude-5.6-sonnet leads moderate as the implementation tier.
		TagModerate: "claude-5.6-sonnet",
		TagCheap:    "claude-5.5-haiku",
		TagFast:     "claude-5.5-haiku",
	} {
		resolved, err := reg.Resolve(ModelSelector{Tags: []string{tag}}, allTestProviders)
		require.NoError(t, err, "resolving tag %q", tag)
		assert.Equal(t, want, resolved.Definition.ID, "tag %q resolved unexpectedly", tag)
	}
}

// The new Claude and Gemini entries have to parse with the capabilities the
// drivers rely on — a can_reason:false or an empty thinking_levels would
// silently disable extended thinking rather than fail loudly.
func TestNewModelDefinitionsParseWithExpectedCapabilities(t *testing.T) {
	reg := MustGetRegistry()

	// tags is the sorted derived set (TagsOf); effort is what the model runs at
	// under the tier it was added for (firstTag).
	tests := []struct {
		id            string
		tags          []string
		levels        []string
		firstTag      string
		effort        string
		contextWindow int
		outputTokens  int
	}{
		// 128,000 is Anthropic's published max output; the subscription driver
		// still requests claude-cli's 64,000 (claudeCodeMaxTokens).
		// claude-5.2-fable is powerful ONLY: it stays out of [flagship], which
		// is a distinct tier.
		// Opus 5.6 leads flagship and reasoning; Sonnet 5.6 leads moderate and
		// sits above Sonnet 5.5 in flagship and reasoning. Neither is powerful.
		{"claude-5.6-opus", []string{TagFlagship, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagFlagship, "high", 1000000, 128000},
		{"claude-5.6-sonnet", []string{TagFlagship, TagModerate, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagModerate, "high", 1000000, 128000},
		{"vertex-claude-5.6-opus", []string{TagFlagship, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagFlagship, "high", 1000000, 128000},
		{"vertex-claude-5.6-sonnet", []string{TagFlagship, TagModerate, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagModerate, "high", 1000000, 128000},
		{"claude-5.2-fable", []string{TagPowerful},
			[]string{"low", "medium", "high", "xhigh"}, TagPowerful, "xhigh", 1000000, 128000},
		{"claude-5.1-fable", []string{TagFlagship, TagPowerful, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagPowerful, "xhigh", 1000000, 128000},
		{"vertex-claude-5.1-fable", []string{TagFlagship, TagPowerful, TagReasoning},
			[]string{"low", "medium", "high", "xhigh"}, TagPowerful, "xhigh", 1000000, 128000},
		// gemini-3.8-flash carries every tier: it is antigravity's ONLY text
		// model, so each tag it is missing is a tag an antigravity-only user
		// cannot resolve at all. The lower tiers are trailing entries running at
		// lower effort, reached only by that user.
		{"gemini-3.8-flash", []string{TagCheap, TagFast, TagFlagship, TagMeta, TagModerate, TagPowerful, TagReasoning},
			[]string{"low", "medium", "high"}, TagPowerful, "high", 1048576, 65536},
		{"gemini-3.7-flash", []string{TagFlagship, TagModerate, TagReasoning},
			[]string{"low", "medium", "high"}, TagFlagship, "high", 1048576, 65536},
		{"gemini-3.6-flash", []string{TagModerate, TagReasoning},
			[]string{"low", "medium", "high"}, TagModerate, "high", 1048576, 65536},
		{"gemini-3.5-flash", []string{TagFast, TagModerate, TagReasoning},
			[]string{"low", "medium", "high"}, TagFast, "high", 1048576, 65536},
		{"gpt-6-astra", []string{TagPowerful, TagReasoning},
			[]string{"low", "medium", "high", "xhigh", "max"}, TagPowerful, "xhigh", 1050000, 128000},
		{"gpt-6-sol", []string{TagFlagship, TagReasoning},
			[]string{"low", "medium", "high", "xhigh", "max"}, TagFlagship, "xhigh", 1050000, 128000},
		{"gpt-6-terra", []string{TagModerate, TagReasoning},
			[]string{"low", "medium", "high", "xhigh", "max"}, TagModerate, "high", 1050000, 128000},
	}

	for _, tt := range tests {
		t.Run(tt.id, func(t *testing.T) {
			def, ok := reg.GetDefinition(tt.id)
			require.True(t, ok, "expected %s in the registry", tt.id)

			assert.Equal(t, tt.tags, reg.TagsOf(tt.id))
			assert.True(t, def.Capabilities.CanReason)
			assert.True(t, def.Capabilities.SupportsTools)
			assert.Equal(t, tt.levels, def.Capabilities.ThinkingLevels)
			assert.Equal(t, tt.effort, entryLevel(t, reg, tt.firstTag, tt.id))
			assert.Equal(t, tt.contextWindow, def.Capabilities.MaxContextWindow)
			assert.Equal(t, tt.outputTokens, def.Capabilities.MaxOutputTokens)
			require.NotEmpty(t, def.Providers)
		})
	}
}

// Astra tops out at `max` (as does every model now: `ultra` left the vocabulary after Codex's 400). The codex capture's own spawn_agent description
// claims `ultra` for astra, but that string is written by the client, while
// OpenAI's API reference lists low/medium/high/xhigh/max. Declaring ultra here
// would send an effort the model does not accept, so the absence is pinned
// rather than left to a reading of the table above.
func TestAstraStopsAtMaxEffort(t *testing.T) {
	reg := MustGetRegistry()

	def, ok := reg.GetDefinition("gpt-6-astra")
	require.True(t, ok)

	assert.Contains(t, def.Capabilities.ThinkingLevels, "max")
	assert.NotContains(t, def.Capabilities.ThinkingLevels, "ultra")
}

// Astra is served by the three providers that can actually reach it. Vertex AI
// and the managed Reliant gateway are deliberately absent: Vertex's Model
// Garden offers only OpenAI's open-weight gpt-oss models, and our gateway
// routes every model through vertex_ai, so either mapping would put a picker
// option in front of users that fails at request time.
func TestAstraProviderMappings(t *testing.T) {
	reg := MustGetRegistry()

	def, ok := reg.GetDefinition("gpt-6-astra")
	require.True(t, ok)

	got := make(map[string]string, len(def.Providers))
	for _, p := range def.Providers {
		got[p.Driver] = p.APIModel
	}

	assert.Equal(t, map[string]string{
		"codex":      "gpt-6-astra",
		"openai":     "gpt-6-astra",
		"openrouter": "openai/gpt-6-astra",
	}, got)
}

// Fable 5.1 must be reachable on all four providers the product exposes, with
// the bare api_model everywhere except openrouter, which namespaces it.
func TestClaude51FableProviderMappings(t *testing.T) {
	reg := MustGetRegistry()

	def, ok := reg.GetDefinition("claude-5.1-fable")
	require.True(t, ok)

	got := make(map[string]string, len(def.Providers))
	for _, p := range def.Providers {
		got[p.Driver] = p.APIModel
	}

	assert.Equal(t, map[string]string{
		"claude":     "claude-fable-5-1",
		"anthropic":  "claude-fable-5-1",
		"openrouter": "anthropic/claude-fable-5.1",
		"reliant":    "claude-fable-5-1",
		"vertexai":   "claude-fable-5-1",
	}, got)

	// Adaptive thinking is what makes the driver emit `thinking:{type:adaptive}`
	// rather than a token budget.
	assert.Equal(t, "adaptive", def.DriverSettings.ThinkingMode)
}

// The GPT-5.6 family was re-laddered: sol is the frontier pick, luna the
// family flagship, terra the faster/cheaper one. Pin it — these three are
// distinguished only by tags, so a mistaken edit is invisible at runtime.
//
// Terra leads `moderate` for codex and also closes out `fast`, `cheap` and
// `meta` — it is the codex driver's only entry in those tiers, and a codex-only
// user who cannot resolve [fast] gets no chat title at all rather than a slower
// one. Terra's earlier exclusion from `fast` rested on two things that are no
// longer true: resolution order is per-tag LIST POSITION, not global definition
// order, so a trailing entry cannot repoint @fast for anyone who has a real fast
// model; and the per-token rate does not apply, because codex is reached through
// a ChatGPT subscription rather than metered billing.
func TestGPT56FamilyTagLadder(t *testing.T) {
	reg := MustGetRegistry()

	for id, wantTags := range map[string][]string{
		"gpt-5.6-sol":   {TagPowerful, TagReasoning},
		"gpt-5.6-luna":  {TagFlagship, TagReasoning},
		"gpt-5.6-terra": {TagCheap, TagFast, TagMeta, TagModerate, TagReasoning},
	} {
		_, ok := reg.GetDefinition(id)
		require.True(t, ok, "expected %s in the registry", id)
		assert.Equal(t, wantTags, reg.TagsOf(id), "%s tags", id)
	}

	assert.Equal(t, "xhigh", entryLevel(t, reg, TagPowerful, "gpt-5.6-sol"))
}

// entryLevel is the thinking_level a tag's entry declares for a model,
// failing the test when the tag does not list the model.
func entryLevel(t *testing.T, reg *ModelRegistry, tag, modelID string) string {
	t.Helper()
	for _, entry := range reg.TagEntries(tag) {
		if entry.Model == modelID {
			return entry.ThinkingLevel
		}
	}
	t.Fatalf("tag %q does not list %s", tag, modelID)
	return ""
}

func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// Codex rejects any effort outside its own enumeration. Live probe 2026-10-04,
// HTTP 400: "Invalid value: 'ultra'. Supported values are: none, minimal, low,
// medium, high, xhigh, max". A codex-served model declaring anything else
// ships a level that 400s the moment a user picks it.
func TestCodexModelsDeclareOnlyCodexAcceptedLevels(t *testing.T) {
	accepted := CodexAcceptedThinkingLevels()
	reg := MustGetRegistry()
	checked := 0
	for _, def := range reg.ListModelsByProvider("codex") {
		checked++
		for _, level := range def.Capabilities.ThinkingLevels {
			assert.Contains(t, accepted, level, "model %s declares level %q that Codex rejects", def.ID, level)
		}
	}
	require.NotZero(t, checked, "no codex-served models found; test is vacuous")
}

// Forced tool_choice ("tool"/"any") 400s on Claude 5.6, and its only callers
// (chat titling, draft_automation) select [fast], falling back to [moderate]
// only when [fast] cannot resolve at all. So on every provider that serves a
// 5.6 model, [fast] must resolve, and to something other than 5.6; otherwise a
// user of that provider alone would title chats with a model that refuses the
// pinned tool.
func TestForcedToolCallersNeverReachClaude56(t *testing.T) {
	reg := MustGetRegistry()
	for _, id := range []string{"claude-5.6-opus", "claude-5.6-sonnet", "vertex-claude-5.6-opus", "vertex-claude-5.6-sonnet"} {
		def, ok := reg.GetDefinition(id)
		require.True(t, ok)
		for _, p := range def.Providers {
			resolved, err := reg.Resolve(ModelSelector{Tags: []string{TagFast}, RequireOutputModality: ModalityText}, []string{p.Driver})
			require.NoError(t, err, "[fast] must resolve on %s, or titling falls back to [moderate] (5.6)", p.Driver)
			assert.NotContains(t, resolved.Definition.ID, "5.6", "[fast] on %s", p.Driver)
			t.Logf("%s: [fast] -> %s", p.Driver, resolved.Definition.ID)
		}
	}
}
