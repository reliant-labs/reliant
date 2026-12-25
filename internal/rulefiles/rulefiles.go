// Copyright (c) 2026 Reliant Labs

// Package rulefiles reads the rule files a person writes for their agents
// (reliant.md: global, project and per repository) as the machine synced them:
// what is theirs, apart from what Reliant and forge put beside it. An agent's
// turn (call_llm) and a voice call (light_tool) both read them through it.
//
//forge:exclude-contract: pure functions over text; no behaviour, no I/O, nothing to fake
package rulefiles

import "strings"

// The markers around forge's framework guide in a memory, written by the daemon
// (internal/toolexec/daemonruntime/forge_memory.go), and how forge's guide
// begins and ends where there are none: at a project's root, or from a daemon
// that predates them.
const (
	ForgeGuideOpen  = "<!-- reliant:forge-guide -->"
	ForgeGuideClose = "<!-- /reliant:forge-guide -->"

	LegacyGuideStart = "<!-- forge:version="
	LegacyGuideEnd   = "<!-- Add project-specific context, conventions, and open questions here. -->"
)

// SplitForgeGuide splits a forge guide off the front of content: the marked
// block a daemon writes, or forge's guide as a daemon that predates the
// markers sent it. It returns "" and content unchanged when there is none.
func SplitForgeGuide(content string) (guide, rest string) {
	if after, ok := strings.CutPrefix(content, ForgeGuideOpen); ok {
		if inner, tail, ok := strings.Cut(after, ForgeGuideClose); ok {
			return strings.TrimSpace(inner), strings.TrimSpace(tail)
		}
	}
	if strings.HasPrefix(content, LegacyGuideStart) {
		if i := strings.Index(content, LegacyGuideEnd); i >= 0 {
			end := i + len(LegacyGuideEnd)
			return strings.TrimSpace(content[:end]), strings.TrimSpace(content[end:])
		}
	}
	return "", content
}

// CapabilitiesHeading opens the copy of the guide that older
// scaffolded reliant.md files still carry.
const CapabilitiesHeading = "## What Reliant can do"

// WithoutCapabilities drops a stale "## What Reliant can do" section
// from a memory file, so the live guide in the system prompt is the only copy
// the model reads. Without this, a project scaffolded before the guide moved
// would carry two versions that disagree (the old one calls a static site a
// forge footnote), and the user memory block is the one told "you must
// adhere".
//
// The section runs from its heading to the next level-1 or level-2 heading (its
// own "### forge" subsection goes with it) or the end of the file. The heading
// is matched exactly, so a section the user wrote under another name is left
// alone. A user who edited the scaffolded section in place loses those edits
// from the prompt: the heading is the only marker the scaffold ever wrote, and
// keeping a hand-edited copy would mean keeping every unedited stale one too.
// The file on disk is never touched.
func WithoutCapabilities(md string) string {
	if !strings.Contains(md, CapabilitiesHeading) {
		return md
	}
	var b strings.Builder
	b.Grow(len(md))
	skipping := false
	for _, line := range strings.SplitAfter(md, "\n") {
		heading := strings.TrimRight(line, " \t\r\n")
		if heading == CapabilitiesHeading {
			skipping = true
			continue
		}
		if skipping && (strings.HasPrefix(heading, "# ") || strings.HasPrefix(heading, "## ")) {
			skipping = false
		}
		if !skipping {
			b.WriteString(line)
		}
	}
	return b.String()
}
