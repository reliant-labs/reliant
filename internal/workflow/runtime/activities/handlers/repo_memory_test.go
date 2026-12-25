// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rulefiles"
)

func injectedChars(msgs []message.Message) int {
	total := 0
	for _, m := range msgs {
		total += len(m.Content().Text)
	}
	return total
}

// Prod incident 2026-10-09: ~30 hand-made worktree checkouts inside one
// project each carried the 18KB forge framework guide plus their repo's
// reliant.md, and every request — every sub-agent's FIRST turn included —
// carried all of it: a 246.8k-token base against a 231.2k compaction
// threshold. Distinct clones (not linked worktrees, which #648 collapses) still
// reach the same shape, so the injection itself must be bounded.
func TestFormatRepoMemoryMessages_BoundedByTheModelWindow(t *testing.T) {
	t.Parallel()

	memories := map[string]string{}
	for i := 0; i < 30; i++ {
		repo := fmt.Sprintf("reliant-feature-%02d", i)
		memories[repo] = fmt.Sprintf("# %s\n%s", repo, strings.Repeat("forge framework guide. ", 800)) // ~18KB, distinct per repo
	}

	const window = 272_000 // gpt-5.6-terra on codex
	budget := repoMemoryBudgetChars(window)
	msgs, omitted := formatRepoMemoryMessages(memories, budget)

	require.NotEmpty(t, omitted, "30 x 18KB of memory cannot all ride on a 272k-window request")
	notice := msgs[len(msgs)-1].Content().Text
	require.True(t, strings.HasPrefix(notice, "<system-memory-omitted>"))
	assert.LessOrEqual(t, injectedChars(msgs)-len(notice), budget,
		"injected repo memory must stay within %.0f%% of the window", repoMemoryBudgetFraction*100)
	assert.Less(t, injectedChars(msgs), budget+len(notice)+1)

	// Nothing vanishes silently: every omitted repo is named, with where its
	// memory lives.
	for _, repo := range omitted {
		assert.Contains(t, notice, repo+"/reliant.md")
	}
	assert.Equal(t, 30, len(msgs)-1+len(omitted), "every repo is either injected or named in the notice")
}

// The bound must not bite a real multi-repo project: reliant-labs' three repos
// carry ~64KB of memory after #648.
func TestFormatRepoMemoryMessages_RealMultiRepoProjectFits(t *testing.T) {
	t.Parallel()

	msgs, omitted := formatRepoMemoryMessages(map[string]string{
		"control-plane": strings.Repeat("c", 30_000),
		"forge":         strings.Repeat("f", 20_000),
		"reliant":       strings.Repeat("r", 14_000),
	}, repoMemoryBudgetChars(272_000))
	assert.Empty(t, omitted)
	assert.Len(t, msgs, 3)
}

// A memory too large for what is left is skipped, and smaller ones after it in
// sort order are still admitted.
func TestFormatRepoMemoryMessages_SkipsWhatDoesNotFit(t *testing.T) {
	t.Parallel()

	msgs, omitted := formatRepoMemoryMessages(map[string]string{
		"a-huge": strings.Repeat("h", 5_000),
		"b":      "b memory",
		"c":      "c memory",
	}, 1_000)
	assert.Equal(t, []string{"a-huge"}, omitted)
	require.Len(t, msgs, 3)
	assert.Contains(t, msgs[0].Content().Text, "<system-memory repo=b>")
	assert.Contains(t, msgs[1].Content().Text, "<system-memory repo=c>")
	assert.Contains(t, msgs[2].Content().Text, "- a-huge (5 KB): read a-huge/reliant.md")
}

func TestRepoMemoryBudgetChars(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 108_800, repoMemoryBudgetChars(272_000))
	assert.Equal(t, 80_000, repoMemoryBudgetChars(0), "unknown window assumes 200k")
}

// guideText stands in for a forge framework guide: forge's opening marker,
// enough "## " sections to be large, and forge's Project Notes ending.
func guideText(version string, sections ...string) string {
	var sb strings.Builder
	sb.WriteString("<!-- forge:version=1 -->\n# app\n\nThis is a Reliant Forge project, forge " + version + ".\n\n")
	for _, s := range sections {
		sb.WriteString("## " + s + "\n\n" + strings.Repeat(s+" rule. ", 60) + "\n\n")
	}
	sb.WriteString("## Project Notes\n\n" + rulefiles.LegacyGuideEnd)
	return sb.String()
}

func messagesText(msgs []message.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Content().Text
	}
	return out
}

// What a daemon sends for two repos on one forge: the guide (marked) with the
// first, a pointer line with the second.
func markedTwoForgeRepos(guide string) map[string]string {
	return map[string]string{
		"control-plane": rulefiles.ForgeGuideOpen + "\n" + guide + "\n" + rulefiles.ForgeGuideClose + "\n\ncontrol-plane notes",
		"reliant":       guidePointerPrefix + "control-plane" + guidePointerSuffix + "\n\nreliant notes",
	}
}

// One forge's guide is sent once, naming every repo it applies to, and each
// repo's own message carries only its own notes.
func TestFormatRepoMemoryMessages_ForgeGuideSentOnceForItsRepos(t *testing.T) {
	t.Parallel()
	guide := guideText("v1.14", "Critical rules", "Where logic goes")

	for name, memories := range map[string]map[string]string{
		"marked (this daemon)": markedTwoForgeRepos(guide),
		// A daemon that predates the markers sends the guide bare.
		"unmarked (an older daemon)": {
			"control-plane": guide + "\n\ncontrol-plane notes",
			"reliant":       guidePointerPrefix + "control-plane" + guidePointerSuffix + "\n\nreliant notes",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			msgs, omitted := formatRepoMemoryMessages(memories, repoMemoryBudgetChars(272_000))
			require.Empty(t, omitted)
			texts := messagesText(msgs)
			require.Len(t, texts, 3)
			assert.Equal(t, "<system-memory forge-framework repos=\"control-plane,reliant\">\n"+guide+"\n</system-memory>", texts[0])
			assert.Equal(t, "<system-memory repo=control-plane>\ncontrol-plane notes\n</system-memory>", texts[1])
			assert.Equal(t, "<system-memory repo=reliant>\nreliant notes\n</system-memory>", texts[2])
		})
	}
}

// Two repos with byte-identical memories (two clones of one repo): the
// daemon sends the second as a pointer, and it gets the first's memory.
func TestFormatRepoMemoryMessages_IdenticalMemoryResolved(t *testing.T) {
	t.Parallel()
	memories := map[string]string{
		"a": "shared notes",
		"b": samePointerPrefix + "a" + samePointerSuffix,
	}
	msgs, _ := formatScopedRepoMemoryMessages(memories, []string{"b"}, repoMemoryBudgetChars(272_000))
	texts := messagesText(msgs)
	require.Len(t, texts, 2)
	assert.Equal(t, "<system-memory repo=a>\nshared notes\n</system-memory>", texts[0], "small memories are never indexed")
	assert.Equal(t, "<system-memory repo=b>\nshared notes\n</system-memory>", texts[1])
}

// A project whose memories are small, or that has one repo memory, gets
// every memory in full however few repos the thread works in.
func TestFormatScopedRepoMemoryMessages_SmallOrSingleIsNotIndexed(t *testing.T) {
	t.Parallel()
	small := map[string]string{"a": "a notes", "b": "b notes"}
	assert.False(t, indexesRepoMemories(small))
	msgs, _ := formatScopedRepoMemoryMessages(small, []string{}, repoMemoryBudgetChars(272_000))
	assert.Len(t, msgs, 2)

	single := map[string]string{"a": strings.Repeat("a", repoMemoryIndexThresholdChars*2)}
	assert.False(t, indexesRepoMemories(single))
	msgs, _ = formatScopedRepoMemoryMessages(single, []string{}, repoMemoryBudgetChars(272_000))
	assert.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Content().Text, "<system-memory repo=a>")
}

// The reliant-labs shape: five repos, four forge guides across three forge
// versions, ~90KB. A thread working in reliant gets reliant's memory and its
// guide in full (though control-plane carries it), the always-send section of
// a repo it does not work in, and one index line for each of the others.
func TestFormatScopedRepoMemoryMessages_ActiveRepoFullOthersIndexed(t *testing.T) {
	t.Parallel()
	cpGuide := guideText("v1.14", "Critical rules", "Where logic goes", "Shipping")
	memories := map[string]string{
		"control-plane": rulefiles.ForgeGuideOpen + "\n" + cpGuide + "\n" + rulefiles.ForgeGuideClose + "\n\n" + strings.Repeat("cp notes. ", 2000) +
			"\n<!-- reliant:always -->\nNever touch prod without the owner.\n<!-- /reliant:always -->\n",
		"forge":        rulefiles.ForgeGuideOpen + "\n" + guideText("v0.1", "Critical rules", "Where logic goes", "Shipping v0") + "\n" + rulefiles.ForgeGuideClose + "\n\n" + strings.Repeat("forge notes. ", 2000),
		"landing-page": rulefiles.ForgeGuideOpen + "\n" + guideText("v1.0", "Static site", "Ship it") + "\n" + rulefiles.ForgeGuideClose + "\n\nlanding notes",
		"reliant":      guidePointerPrefix + "control-plane" + guidePointerSuffix + "\n\n" + strings.Repeat("reliant notes. ", 1000),
		"status":       rulefiles.ForgeGuideOpen + "\n" + guideText("v1.10", "Static site", "Ship it v1.10") + "\n" + rulefiles.ForgeGuideClose,
	}
	require.True(t, indexesRepoMemories(memories))

	msgs, omitted := formatScopedRepoMemoryMessages(memories, []string{"reliant"}, repoMemoryBudgetChars(272_000))
	require.Empty(t, omitted)
	texts := messagesText(msgs)
	require.Len(t, texts, 3)
	assert.Equal(t, "<system-memory forge-framework repos=\"control-plane,reliant\">\n"+cpGuide+"\n</system-memory>", texts[0],
		"reliant's guide is sent though the repo carrying it is only indexed")
	assert.True(t, strings.HasPrefix(texts[1], "<system-memory repo=reliant>\nreliant notes."))

	index := texts[2]
	assert.True(t, strings.HasPrefix(index, "<system-memory-index>"))
	for _, repo := range []string{"control-plane", "forge", "landing-page"} {
		assert.Contains(t, index, "- "+repo+" (")
		assert.Contains(t, index, repo+"/reliant.md")
	}
	assert.NotContains(t, index, "- reliant (")
	assert.Contains(t, index, "- control-plane (20 KB): read control-plane/reliant.md (and control-plane/reliant.local.md if present) before working there; it is a Forge project, and the forge framework guide above applies to it")
	assert.Contains(t, index, "<system-memory repo=control-plane always-send>\nNever touch prod without the owner.\n</system-memory>")
	assert.Contains(t, index, "- status: no reliant.md of its own; it is a Forge project")
	assert.Contains(t, index, "its forge framework guide (")
	assert.Less(t, injectedChars(msgs), 40_000, "the indexed repos cost a line each, not their memories")

	// Deterministic: the same inputs give the same bytes.
	again, _ := formatScopedRepoMemoryMessages(memories, []string{"reliant"}, repoMemoryBudgetChars(272_000))
	assert.Equal(t, texts, messagesText(again))

	// Working in forge too adds forge's guide. Sorted, forge comes first, so
	// the sections control-plane's guide shares with it point there.
	msgs, _ = formatScopedRepoMemoryMessages(memories, []string{"forge", "reliant"}, repoMemoryBudgetChars(272_000))
	texts = messagesText(msgs)
	require.Len(t, texts, 5)
	assert.True(t, strings.HasPrefix(texts[0], "<system-memory forge-framework repos=\"forge\">"))
	assert.Contains(t, texts[0], "## Critical rules\n\nCritical rules rule.")
	assert.True(t, strings.HasPrefix(texts[1], "<system-memory repo=forge>\nforge notes."))
	assert.True(t, strings.HasPrefix(texts[2], "<system-memory forge-framework repos=\"control-plane,reliant\">"))
	assert.Contains(t, texts[2], "## Critical rules\n\nSame as this section in the forge framework guide for `forge` above; it applies here too.")
	assert.Contains(t, texts[2], "## Shipping\n\nShipping rule.", "a section of its own is sent in full")
	assert.True(t, strings.HasPrefix(texts[3], "<system-memory repo=reliant>"))
	assert.NotContains(t, texts[4], "- forge (")
}

// A pointer to a repo whose guide this server cannot split out (a guide that
// is not forge's usual shape) keeps the pointer, and sends that repo too.
func TestFormatScopedRepoMemoryMessages_UnresolvedGuidePromotesItsCarrier(t *testing.T) {
	t.Parallel()
	memories := map[string]string{
		"a": "# A guide of an unknown shape\n" + strings.Repeat("rule. ", 4000),
		"b": guidePointerPrefix + "a" + guidePointerSuffix + "\n\nb notes",
		"c": strings.Repeat("c notes. ", 2000),
	}
	require.True(t, indexesRepoMemories(memories))
	msgs, _ := formatScopedRepoMemoryMessages(memories, []string{"b"}, repoMemoryBudgetChars(272_000))
	texts := messagesText(msgs)
	require.Len(t, texts, 3)
	assert.True(t, strings.HasPrefix(texts[0], "<system-memory repo=a>"), "the repo carrying b's guide is sent")
	assert.Equal(t, "<system-memory repo=b>\n"+guidePointerPrefix+"a"+guidePointerSuffix+"\n\nb notes\n</system-memory>", texts[1])
	assert.Contains(t, texts[2], "- c (")
}

// Widening the full set never takes a repo's full memory away: a repo sent in
// full on one turn is sent in full on every later one.
func TestFormatScopedRepoMemoryMessages_GrowingScopeKeepsEveryFullMemory(t *testing.T) {
	t.Parallel()
	memories := map[string]string{}
	for _, r := range []string{"a", "b", "c", "d"} {
		memories[r] = strings.Repeat(r+" notes. ", 1500)
	}
	var previous []string
	for _, full := range [][]string{{}, {"c"}, {"a", "c"}, {"a", "b", "c", "d"}} {
		msgs, _ := formatScopedRepoMemoryMessages(memories, full, repoMemoryBudgetChars(272_000))
		texts := messagesText(msgs)
		joined := strings.Join(texts, "\n")
		for _, p := range previous {
			if head, _, ok := strings.Cut(p, "\n"); ok && strings.HasPrefix(head, "<system-memory repo=") {
				assert.Contains(t, joined, head+"\n", "%v dropped a full memory", full)
			}
		}
		previous = texts
	}
	assert.NotContains(t, strings.Join(previous, ""), "<system-memory-index>", "every repo full: no index")
}

func TestAlwaysSendSections(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "", alwaysSendSections("no marker"))
	assert.Equal(t, "", alwaysSendSections("<!-- reliant:always -->\nunclosed"))
	assert.Equal(t, "one\n\ntwo", alwaysSendSections(
		"x\n<!-- reliant:always -->\none\n<!-- /reliant:always -->\ny\n<!--reliant:always-->two<!-- /reliant:always -->"))
}

func TestMemorySections_IgnoresHeadingsInCodeFences(t *testing.T) {
	t.Parallel()
	content := "intro\n## One\nbody\n```\n## not a heading\n```\n## Two\nend"
	preamble, sections := memorySections(content)
	assert.Equal(t, "intro\n", preamble)
	assert.Equal(t, []string{"## One\nbody\n```\n## not a heading\n```\n", "## Two\nend"}, sections)
	assert.Equal(t, content, preamble+strings.Join(sections, ""))
}
