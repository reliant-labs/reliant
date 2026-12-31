// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"strings"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	skillscore "github.com/reliant-labs/reliant/internal/skills/core"
)

// forgeStartHereSkill is the catalog path of forge's own start-here skill: the
// body `reliant forge agent skill load forge` prints. It is the path the delivery
// renderer keys the start-here's allowance on, so it is declared there once.
const forgeStartHereSkill = tools.ForgeStartHereSkillPath

// withForgeStartHere returns the skills an agent node preloads: its own
// request, plus forge's start-here skill when the node writes files in a
// project whose root is a forge project. added names what the harness
// appended, for the log line.
//
// WHY. The memory of every forge project says to start with `reliant forge
// skill load forge`, while the presets preloaded only general-agent — so
// every agent spent turns loading it by hand, or skipped it and wrote code
// against conventions it had never read (dogfood run roofers-2026-10-05,
// finding #11).
//
// WHO. A node that already preloads skills AND can write files (canWrite:
// edit or write is offered). Preloading skills marks an agent doing project
// work — every builtin agent preset declares skills — while a call_llm node
// with none (a title, a classifier, a filter) gets nothing it did not ask
// for. Writing marks the agent the finding was about: one that writes code
// against forge's conventions. A researcher, planner, reviewer or git agent
// writes none, and the body is ~22KB in every one of its turns; the framework
// guide in its memory still names the skill, and the skill tool loads it in
// one call when the agent needs it.
//
// WHEN. The entry is in the catalog exactly when the daemon found forge.yaml
// at the project root or in a nested repo: forge-scoped framework skills are
// surfaced only then (forgeAddressablePath), rendered once for the project
// with Source "". It is preloaded only when that forge project is the ROOT —
// the entry carries no ForgeProjectRepoMetadataKey. In a multi-repo
// workspace whose forge projects are nested repos, the start-here was
// rendered for whichever repo the catalog found first, which need not be the
// repo the agent works in, and each repo's own framework guide is already in
// memory (repo memories) naming the skill to load. A daemon older than the
// marker sends none, so it keeps the old behaviour. A greenfield chat gets
// it from the first turn after `reliant forge project new --in-place` puts
// forge.yaml at the root, which is why the greenfield guidance asks for
// --in-place.
//
// SOURCE. Only the forge-scoped entry counts. Its body was rendered on the
// daemon from the forge linked into the reliant binary, through
// forgecli.RenderSkill — the renderer `reliant forge agent skill load` itself
// prints through. A copy rendered to disk (.claude/skills/...) is a different
// scope; if one shadows the forge entry, nothing is preloaded rather than the
// possibly-stale render.
//
// CACHE. Appended after the node's own skills, so the seed's order is fixed.
// The seed is rebuilt each turn byte-identically at the same offset (see
// insertSeededMessagesAfterFirstUserTurn) and never persisted, so exactly one
// copy sits in the cached prompt prefix for the whole session. It changes at
// most once — the turn a greenfield project becomes a forge project — and that
// turn already misses the cache, because forge's framework memory arrives at
// the head of the prompt at the same moment. canWrite follows the offered
// tools, which change under a node only when load_tool grants it edit or
// write: once at most, after which the seed is stable again.
func withForgeStartHere(requested []string, catalog []cfgpkg.StoredSkill, canWrite bool) (skills []string, added []string) {
	if len(requested) == 0 || !canWrite || !hasForgeStartHere(catalog) {
		return requested, nil
	}
	for _, p := range requested {
		if strings.EqualFold(strings.TrimSpace(p), forgeStartHereSkill) {
			return requested, nil
		}
	}
	skills = make([]string, 0, len(requested)+1)
	skills = append(skills, requested...)
	return append(skills, forgeStartHereSkill), []string{forgeStartHereSkill}
}

// hasForgeStartHere reports whether the catalog carries forge's start-here
// skill as the forge binary rendered it for the project root.
func hasForgeStartHere(catalog []cfgpkg.StoredSkill) bool {
	for _, s := range catalog {
		if s.SkillPath == forgeStartHereSkill &&
			s.Scope == string(skillscore.ScopeForge) &&
			s.Source == "" &&
			s.Metadata[skillscore.ForgeProjectRepoMetadataKey] == "" &&
			strings.TrimSpace(s.Body) != "" {
			return true
		}
	}
	return false
}

// offersFileWrites reports whether the tools offered this turn can write a
// file — the agents withForgeStartHere preloads for.
func offersFileWrites(offered []tools.Tool) bool {
	for _, t := range offered {
		if n := t.Name(); n == tools.ToolEdit || n == tools.ToolWrite {
			return true
		}
	}
	return false
}
