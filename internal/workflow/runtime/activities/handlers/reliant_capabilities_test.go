// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rulefiles"
)

// The routing guide reaches every turn, whatever the project carries on disk:
// a project with no reliant.md, no synced config, or an old scaffolded one.
func TestGetSystemPrompts_CarriesLiveCapabilitiesGuide(t *testing.T) {
	activity := &CallLLMActivity{}
	for name, cfg := range map[string]*projectconfig.Config{
		"no config":    nil,
		"empty config": {},
		"with skills": {Skills: []projectconfig.StoredSkill{
			{SkillPath: "workflow-builder", Description: "Build a bot or agent that runs on a schedule"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			prompt := activity.getSystemPrompts(nil, "/tmp/project", "", cfg, nil, nil, true, false)[0]
			assert.Contains(t, prompt, capabilitiesGuide(false))
		})
	}
}

// Prompt-cache friendliness: the guide is identical bytes on every call and
// precedes the skills announcement, the part of the base prompt that moves
// whenever a skill is added.
func TestGetSystemPrompts_CapabilitiesGuideIsStableAndBeforeSkills(t *testing.T) {
	activity := &CallLLMActivity{}
	cfg := &projectconfig.Config{Skills: []projectconfig.StoredSkill{{SkillPath: "db", Description: "Database work"}}}
	first := activity.getSystemPrompts(nil, "/tmp/project", "", cfg, nil, nil, true, false)[0]
	second := activity.getSystemPrompts(nil, "/tmp/project", "", cfg, nil, nil, true, false)[0]
	require.Equal(t, first, second)

	guide := strings.Index(first, "<reliant_capabilities>")
	skills := strings.Index(first, "Available skills")
	require.GreaterOrEqual(t, guide, 0)
	require.GreaterOrEqual(t, skills, 0)
	assert.Less(t, guide, skills)
}

func TestReliantCapabilities_PinsRoutingFacts(t *testing.T) {
	g := strings.Join(strings.Fields(reliantCapabilities), " ")
	for _, want := range []string{
		"## What Reliant can do",
		"`workflow-builder` skill",
		"`.reliant/workflows/`",
		"`triggers:` block",
		"`http/request@1`",
		"even when it sounds like \"just a script\"",
		"`mcp__reliant-docs__search_reliant`",
		"If the user named another tool or platform, use theirs",
		"reliant forge agent skill load forge",
		"https://github.com/reliant-labs/forge",
		"Move to Forge",
		"reliant forge agent skill load adopt",
		"reliant forge obs check <env> --wait --json",
		"Report \"not proven good\"",
		"reliant forge db query <env>",
		"reliant forge agent skill load observability/query",
		// An agent asked for a site's "speed insights" ran Lighthouse:
		// forge already holds the real-user Core Web Vitals.
		"not Lighthouse",
		"reliant forge agent skill search \"site speed\"",
	} {
		assert.Contains(t, g, want)
	}
}

// The failure this guide exists to prevent: an agent that reads forge as a
// backend framework and hands a landing page to some other host. Frontend-only
// work must be a reason to use forge in its own right — its own routing row,
// ahead of backends, and the concrete things a static site gets — while the
// long feature lists live behind the forge skills, not in every prompt.
func TestReliantCapabilities_FrontendOnlyIsFirstClass(t *testing.T) {
	// Whitespace-collapsed, so re-wrapping the markdown does not break the pins.
	g := strings.Join(strings.Fields(reliantCapabilities), " ")

	for _, want := range []string{"landing page", "marketing", "docs site", "SPA", "PWA"} {
		assert.Contains(t, g, want)
	}
	// Its own routing row, pointing at the static-site skill, before the
	// backend row.
	assert.Contains(t, g, "| A frontend that will be deployed, with or without a backend")
	assert.Contains(t, g, "reliant forge agent skill load deploy/static-site")
	assert.Less(t, strings.Index(g, "| A frontend that will be deployed"), strings.Index(g, "| Code that keeps running"))

	// Default, not "consider".
	assert.Contains(t, g, "Default to it for anything new that will be deployed — a frontend alone included")
	assert.Contains(t, g, "unless the user named another stack or host")

	// What a frontend-only project concretely gets.
	for _, want := range []string{
		"A static site is a full forge project",
		"dev, staging and prod environments",
		"promoted by digest",
		"static hosting with a CDN",
		"static sites are free, any number of them, in one org per person",
		"custom domains",
	} {
		assert.Contains(t, g, want)
	}
}

// The failure this guards against: an agent in an existing repo reads forge as
// "only for new code" and tells the user their stack is unsupported, when forge
// adopts any repo without a rewrite (monitoring, recorded deploys, deploys of
// its own Dockerfile). The guide must route existing code to the adopt skill,
// keep porting as an opt-in, and never carry the old blanket exclusions.
func TestReliantCapabilities_ExistingCodebaseIsAdoptedNotTurnedAway(t *testing.T) {
	g := strings.Join(strings.Fields(reliantCapabilities), " ")

	for _, want := range []string{
		"An existing codebase, in any language on any host, needs no rewrite",
		"reliant forge agent skill load adopt",
		"start at the step that helps",
		"instead of calling a stack unsupported",
		"Port only when asked (the Move to Forge workflow)",
	} {
		assert.Contains(t, g, want)
	}
	for _, gone := range []string{
		"existing codebase with its own stack",
		"Not for data science, ML, embedded or game work",
	} {
		assert.NotContains(t, g, gone)
	}
}

// The guide is fixed text in every chat's prompt: depth goes behind a skill
// load, so it stays small.
func TestReliantCapabilities_StaysCompact(t *testing.T) {
	assert.Less(t, len(capabilitiesGuide(false)), 4096, "move detail behind `reliant forge agent skill load forge` instead")
	// The Tasks row, sent only to a run with its tools, is one short line.
	assert.Less(t, len(capabilitiesGuide(true))-len(capabilitiesGuide(false)), 256)
	assert.NotContains(t, reliantCapabilities, "**Backends:**", "the forge feature lists live in the forge skill")
}

func readScaffoldedV1(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/scaffolded_reliant_md_v1.md")
	require.NoError(t, err)
	return string(b)
}

// A reliant.md scaffolded before the guide moved still carries a copy. Sent
// as-is, the model would read two versions — and the stale one, in the block
// it is told it "must adhere" to, frames a static site as a forge footnote.
func TestFormatStoredMemories_DropsStaleScaffoldedCapabilities(t *testing.T) {
	old := readScaffoldedV1(t)
	require.Contains(t, old, rulefiles.CapabilitiesHeading, "fixture must be the old scaffolded file")

	got := formatStoredMemories(&projectconfig.Config{ProjectMemoryMD: old})

	assert.NotContains(t, got, "What Reliant can do")
	assert.NotContains(t, got, "### forge")
	assert.NotContains(t, got, "Propose forge when someone starts building")
	// Everything around the section survives.
	for _, kept := range []string{"## Guidelines", "## Key Context", "## Code navigation", "## Available Skills"} {
		assert.Contains(t, got, kept)
	}
}

func TestWithoutScaffoldedCapabilities(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"no section is unchanged": {
			in:   "# Notes\n\n## Mine\n\n- keep\n",
			want: "# Notes\n\n## Mine\n\n- keep\n",
		},
		"section with subsection, user content after": {
			in:   "# P\n\n## What Reliant can do\n\nold\n\n### forge\n\nold forge\n\n## Ours\n\n- keep\n",
			want: "# P\n\n## Ours\n\n- keep\n",
		},
		"section at end of file": {
			in:   "# P\n\n## Mine\n\n- keep\n\n## What Reliant can do\n\nold\n",
			want: "# P\n\n## Mine\n\n- keep\n\n",
		},
		"CRLF line endings": {
			in:   "# P\r\n\r\n## What Reliant can do\r\n\r\nold\r\n## Ours\r\n",
			want: "# P\r\n\r\n## Ours\r\n",
		},
		"a differently named section is the user's": {
			in:   "## What Reliant can do for us\n\n- keep\n",
			want: "## What Reliant can do for us\n\n- keep\n",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, rulefiles.WithoutCapabilities(tc.in))
		})
	}
}

// A memory that was nothing but the stale guide sends no empty Project Context.
func TestFormatStoredMemories_OnlyStaleGuideSendsNothing(t *testing.T) {
	assert.Equal(t, "", formatStoredMemories(&projectconfig.Config{ProjectMemoryMD: "## What Reliant can do\n\nold\n"}))
}

func TestFormatRepoMemoryMessages_DropsStaleScaffoldedCapabilities(t *testing.T) {
	msgs, omitted := formatRepoMemoryMessages(map[string]string{"web": readScaffoldedV1(t)}, repoMemoryBudgetChars(272_000))
	require.Empty(t, omitted)
	require.Len(t, msgs, 1)
	text := msgs[0].Content().Text
	assert.NotContains(t, text, "What Reliant can do")
	assert.Contains(t, text, "## Code navigation")
}
