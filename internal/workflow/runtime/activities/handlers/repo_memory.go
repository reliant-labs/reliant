// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// repoMemoryBudgetFraction is the share of a model's context window the
// injected per-repo memories may occupy.
//
// Repo memories are re-sent on every request and no compaction can remove
// them, so they are part of the fixed base a thread can never shrink. Their
// number grows with the project, not with the conversation: one entry per
// nested git repository the daemon discovers. Prod incident 2026-10-09: ~30
// hand-made `git worktree add ../<repo>-<feature>` checkouts inside one
// project each carried a copy of the forge framework guide and their repo's
// reliant.md — 523KB of memory on every request. A fresh sub-agent's first turn
// reported 246.8k tokens against a 231.2k compaction threshold and compacted
// after every tool call (#648 collapsed linked worktrees into their main
// checkout; this bound is what keeps N distinct clones from doing the same).
//
// 10% leaves the conversation the bulk of the window below the 85% compaction
// threshold, and comfortably holds a multi-repo project's real memories
// (measured: reliant-labs' three repos are ~64KB, 6% of a 272k window).
const repoMemoryBudgetFraction = 0.10

// repoMemoryBudgetChars is the character budget for repo memories on a model
// with the given REAL context window (<= 0: unknown, assume a 200k window).
func repoMemoryBudgetChars(contextWindow int64) int {
	if contextWindow <= 0 {
		contextWindow = message.MaxContextTokens
	}
	return int(float64(contextWindow) * repoMemoryBudgetFraction * message.CharsPerToken)
}

// repoMemoryIndexThresholdChars is the total size of a project's repo
// memories above which a thread carries in full only the memories of the
// repos it works in, and indexes the rest (indexesRepoMemories).
//
// Below it every memory is sent as before: ~8k tokens is under 5% of the
// smallest window we run agents on, while indexing has costs of its own — the
// first turns in a repo run without its memory, and the turn that adds a
// memory rewrites the prompt prefix, so the provider re-caches the whole
// conversation behind it. Measured: reliant-labs' memories are ~90KB across
// five repos (the forge framework guide in each forge repo), where indexing
// the repos a thread never touches saves most of it on every request.
const repoMemoryIndexThresholdChars = 32_000

// indexesRepoMemories reports whether a project's repo memories are indexed:
// more than one, together over repoMemoryIndexThresholdChars. A single-repo
// project, or one whose memories fit trivially, gets every memory in full.
func indexesRepoMemories(repoMemories map[string]string) bool {
	n, total := 0, 0
	for _, memory := range repoMemories {
		if content := strings.TrimSpace(withoutScaffoldedCapabilities(memory)); content != "" {
			n++
			total += len(content)
		}
	}
	return n > 1 && total > repoMemoryIndexThresholdChars
}

// formatRepoMemoryMessages sends every repo memory in full, within the
// budget: formatScopedRepoMemoryMessages with no scope.
func formatRepoMemoryMessages(repoMemories map[string]string, budgetChars int) ([]message.Message, []string) {
	return formatScopedRepoMemoryMessages(repoMemories, nil, budgetChars)
}

// formatScopedRepoMemoryMessages converts the config's repo memories map into
// system messages, sorted by repo name for prefix-cache stability across
// turns.
//
// FORGE GUIDES. A forge repo's memory is forge's framework guide followed by
// the repo's own reliant.md. The daemon carries each forge's guide once, with
// the first repo it applies to, and gives the others a line pointing there
// (splitRepoMemory reads both). Here the guide is split from the repo's own
// memory and sent as a message of its own, once, naming every repo it applies
// to, ahead of the first of them sent in full. So a repo's guide is never lost
// with the repo that happened to carry it, and two repos on one forge never
// get it twice.
//
// SCOPE. full names the repos the thread works in (fullMemoryRepos); nil
// means every repo. When the memories are indexed (indexesRepoMemories), a
// repo outside full is not sent: one index message names it, its size and
// its reliant.md, and carries the sections its memory marks always-send
// (alwaysSendSections). full only grows within a thread, so a repo moves
// from the index to a full message once and never back.
//
// SHARED SECTIONS. A "## " section byte-identical to one already sent is
// replaced by a line pointing there (dedupRepoMemorySections): repos pinned to
// different forges carry different guides, and most of two guides' sections
// are the same bytes.
//
// BUDGET. Full memories are admitted in that order while they fit
// budgetChars (a repo's guide, when it is the first to need it, counts with
// it); one that does not fit is skipped and the next is tried. Skipped repos
// are not silently dropped: a final message names each one and where its
// memory lives, so the model reads it when it works there. The second return
// value lists the skipped repos. Always-send sections spend what is left.
func formatScopedRepoMemoryMessages(repoMemories map[string]string, full []string, budgetChars int) ([]message.Message, []string) {
	if len(repoMemories) == 0 {
		return nil, nil
	}

	// Sort keys for deterministic ordering (prefix-cache stability).
	keys := make([]string, 0, len(repoMemories))
	for k := range repoMemories {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	memories := splitRepoMemories(repoMemories, keys)
	indexed := full != nil && indexesRepoMemories(repoMemories)
	inFull := make(map[string]bool, len(full))
	for _, repo := range full {
		inFull[repo] = true
	}
	if indexed {
		// A repo whose guide could not be split from the repo carrying it
		// (an unrecognized guide) still points there: send that repo too.
		for _, repo := range keys {
			if m := memories[repo]; inFull[repo] && m.unresolvedGuideIn != "" {
				inFull[m.unresolvedGuideIn] = true
			}
		}
	}

	var msgs []message.Message
	var omitted []string
	var index []indexedRepoMemory
	omittedSizes := map[string]int{}
	sentSections := map[string]string{} // section -> the message carrying it
	sentGuides := map[string]bool{}     // guide id -> sent
	remaining := budgetChars
	for _, repo := range keys {
		m := memories[repo]
		if m.empty() {
			continue
		}
		if indexed && !inFull[repo] {
			index = append(index, indexedRepoMemory{repo: repo, size: len(m.own), guide: m.guide, always: alwaysSendSections(m.own)})
			continue
		}
		var parts []string
		carried := map[string]string{}
		if g := m.guide; g != nil && !sentGuides[g.id] {
			label := fmt.Sprintf("forge framework guide for %s", g.reposList())
			deduped, sections := dedupRepoMemorySections(label, g.text, sentSections)
			parts = append(parts, fmt.Sprintf("<system-memory forge-framework repos=%q>\n%s\n</system-memory>", strings.Join(g.repos, ","), deduped))
			for section, carrier := range sections {
				carried[section] = carrier
			}
		}
		if m.own != "" {
			deduped, sections := dedupRepoMemorySections(fmt.Sprintf("`%s` repo memory", repo), m.own, mergedSections(sentSections, carried))
			parts = append(parts, fmt.Sprintf("<system-memory repo=%s>\n%s\n</system-memory>", repo, deduped))
			for section, carrier := range sections {
				carried[section] = carrier
			}
		}
		size := 0
		for _, part := range parts {
			size += len(part)
		}
		if size > remaining {
			omitted = append(omitted, repo)
			omittedSizes[repo] = m.size()
			continue
		}
		remaining -= size
		for section, carrier := range carried {
			sentSections[section] = carrier
		}
		if m.guide != nil {
			sentGuides[m.guide.id] = true
		}
		for _, part := range parts {
			msgs = append(msgs, systemText(part))
		}
	}

	if len(index) > 0 {
		msgs = append(msgs, systemText(formatRepoMemoryIndex(index, sentGuides, &remaining)))
	}

	if len(omitted) > 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "<system-memory-omitted>\nThese nested repos have memory files that were NOT included above: "+
			"together the repo memories exceed %.0f%% of this model's context window, which every request "+
			"carries and no compaction can reclaim.\n", repoMemoryBudgetFraction*100)
		for _, repo := range omitted {
			fmt.Fprintf(&sb, "- %s (%d KB): read %s/reliant.md (and %s/reliant.local.md if present) before working in it\n",
				repo, (omittedSizes[repo]+1023)/1024, repo, repo)
		}
		sb.WriteString("</system-memory-omitted>")
		msgs = append(msgs, systemText(sb.String()))
	}
	return msgs, omitted
}

func mergedSections(a, b map[string]string) map[string]string {
	if len(b) == 0 {
		return a
	}
	out := make(map[string]string, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// The daemon's markers around a forge framework guide (daemonruntime's
// forgeGuideOpen and forgeGuideClose), and the lines it writes in place of a
// guide or a memory another repo carries. Daemons have written the pointer
// lines since #648 and the markers since they were added; a guide from a
// daemon that predates the markers is recognized by how forge's guide begins
// and ends (legacyGuideStart, legacyGuideEnd).
const (
	forgeGuideOpen  = "<!-- reliant:forge-guide -->"
	forgeGuideClose = "<!-- /reliant:forge-guide -->"

	guidePointerPrefix = "This repo is also a Forge project: the Forge framework guide included with the `"
	guidePointerSuffix = "` repo's memory applies here too."
	samePointerPrefix  = "This repo's memory is identical to the `"
	samePointerSuffix  = "` repo's memory; see that entry."

	legacyGuideStart = "<!-- forge:version="
	legacyGuideEnd   = "<!-- Add project-specific context, conventions, and open questions here. -->"
)

// forgeGuide is one forge framework guide and the repos it applies to.
type forgeGuide struct {
	id    string // the first repo carrying it
	text  string
	repos []string // sorted
}

func (g *forgeGuide) reposList() string {
	quoted := make([]string, len(g.repos))
	for i, r := range g.repos {
		quoted[i] = "`" + r + "`"
	}
	return strings.Join(quoted, ", ")
}

// repoMemory is one repo's memory, split.
type repoMemory struct {
	own   string      // the repo's own memory: its reliant.md and reliant.local.md
	guide *forgeGuide // the forge framework guide that applies to it, if any
	// unresolvedGuideIn names the repo this one's guide pointer names when
	// that repo's guide could not be split out; the pointer stays in own.
	unresolvedGuideIn string
}

func (m repoMemory) empty() bool { return m.own == "" && m.guide == nil }

func (m repoMemory) size() int {
	if m.guide != nil {
		return len(m.own) + len(m.guide.text)
	}
	return len(m.own)
}

// splitRepoMemories splits every repo's memory into its own part and the
// forge guide that applies to it, resolving the daemon's pointers. Guides
// with the same text are one guide.
func splitRepoMemories(repoMemories map[string]string, keys []string) map[string]repoMemory {
	type raw struct {
		own, guide, guideIn, sameAs string
	}
	raws := make(map[string]raw, len(keys))
	for _, repo := range keys {
		// A nested repo's reliant.md may have been scaffolded as a project
		// root once, with the routing guide the system prompt now carries.
		content := strings.TrimSpace(withoutScaffoldedCapabilities(repoMemories[repo]))
		var r raw
		if target, ok := wholeLinePointer(content, samePointerPrefix, samePointerSuffix); ok && target != repo {
			r.sameAs = target
		} else {
			r.guide, content = splitForgeGuide(content)
			if r.guide == "" {
				if target, rest, ok := leadingPointer(content, guidePointerPrefix, guidePointerSuffix); ok && target != repo {
					r.guideIn, content = target, rest
				}
			}
			r.own = strings.TrimSpace(content)
		}
		raws[repo] = r
	}
	// An identical memory is the other repo's, guide and all.
	for repo, r := range raws {
		if r.sameAs == "" {
			continue
		}
		if target, ok := raws[r.sameAs]; ok && target.sameAs == "" {
			raws[repo] = target
		} else {
			raws[repo] = raw{own: strings.TrimSpace(repoMemories[repo])}
		}
	}

	guides := map[string]*forgeGuide{} // guide text -> guide
	out := make(map[string]repoMemory, len(keys))
	attach := func(repo, text string) *forgeGuide {
		g, ok := guides[text]
		if !ok {
			g = &forgeGuide{id: repo, text: text}
			guides[text] = g
		}
		g.repos = append(g.repos, repo)
		return g
	}
	for _, repo := range keys { // sorted: a guide's id is its first repo
		r := raws[repo]
		m := repoMemory{own: r.own}
		switch {
		case r.guide != "":
			m.guide = attach(repo, r.guide)
		case r.guideIn != "":
			if carrier := raws[r.guideIn].guide; carrier != "" {
				m.guide = attach(repo, carrier)
			} else {
				m.own = strings.TrimSpace(guidePointerPrefix + r.guideIn + guidePointerSuffix + "\n\n" + m.own)
				m.unresolvedGuideIn = r.guideIn
			}
		}
		out[repo] = m
	}
	return out
}

// splitForgeGuide splits a forge guide off the front of content: the marked
// block a daemon writes, or forge's guide as a daemon that predates the
// markers sent it. It returns "" and content unchanged when there is none.
func splitForgeGuide(content string) (guide, rest string) {
	if after, ok := strings.CutPrefix(content, forgeGuideOpen); ok {
		if inner, tail, ok := strings.Cut(after, forgeGuideClose); ok {
			return strings.TrimSpace(inner), strings.TrimSpace(tail)
		}
	}
	if strings.HasPrefix(content, legacyGuideStart) {
		if i := strings.Index(content, legacyGuideEnd); i >= 0 {
			end := i + len(legacyGuideEnd)
			return strings.TrimSpace(content[:end]), strings.TrimSpace(content[end:])
		}
	}
	return "", content
}

// leadingPointer reads a pointer line (prefix, a repo, suffix) at the start
// of content and returns the repo and what follows the line.
func leadingPointer(content, prefix, suffix string) (target, rest string, ok bool) {
	after, ok := strings.CutPrefix(content, prefix)
	if !ok {
		return "", content, false
	}
	target, tail, ok := strings.Cut(after, suffix)
	if !ok || target == "" || strings.ContainsAny(target, "`\n") {
		return "", content, false
	}
	return target, strings.TrimSpace(tail), true
}

// wholeLinePointer reads a pointer line that is the whole of content.
func wholeLinePointer(content, prefix, suffix string) (string, bool) {
	target, rest, ok := leadingPointer(content, prefix, suffix)
	return target, ok && rest == ""
}

// indexedRepoMemory is a repo whose memory this turn names instead of sending.
type indexedRepoMemory struct {
	repo   string
	size   int // of its own memory
	guide  *forgeGuide
	always string
}

// formatRepoMemoryIndex is the message naming the indexed repos. Each one's
// always-send sections are included while they fit what is left of the
// budget (*remaining, which it spends); one that does not is named instead.
func formatRepoMemoryIndex(index []indexedRepoMemory, sentGuides map[string]bool, remaining *int) string {
	var sb strings.Builder
	sb.WriteString("<system-memory-index>\nThese nested repos' memory files are not included above: this thread has not worked in them, " +
		"and together the project's repo memories are too large to send on every request. A repo's full memory is " +
		"added once you work in it (a tool call with `repo` set to it, or a path under it).\n")
	var always strings.Builder
	for _, entry := range index {
		if entry.size > 0 {
			fmt.Fprintf(&sb, "- %s (%d KB): read %s/reliant.md (and %s/reliant.local.md if present) before working there",
				entry.repo, (entry.size+1023)/1024, entry.repo, entry.repo)
		} else {
			fmt.Fprintf(&sb, "- %s: no reliant.md of its own", entry.repo)
		}
		switch {
		case entry.guide == nil:
		case sentGuides[entry.guide.id]:
			sb.WriteString("; it is a Forge project, and the forge framework guide above applies to it")
		default:
			fmt.Fprintf(&sb, "; it is a Forge project, and its forge framework guide (%d KB) is added with its memory",
				(len(entry.guide.text)+1023)/1024)
		}
		if entry.always != "" {
			block := fmt.Sprintf("<system-memory repo=%s always-send>\n%s\n</system-memory>\n", entry.repo, entry.always)
			if len(block) <= *remaining {
				*remaining -= len(block)
				always.WriteString(block)
				sb.WriteString("; its always-send section is below")
			} else {
				sb.WriteString("; its always-send section is too large to include here, so read it there now")
			}
		}
		sb.WriteString("\n")
	}
	sb.WriteString(always.String())
	sb.WriteString("</system-memory-index>")
	return sb.String()
}

// The always-send marker. A repo's reliant.md wraps the rules every agent in
// the project must see, wherever it works, in
//
//	<!-- reliant:always -->
//	…
//	<!-- /reliant:always -->
//
// and they are sent even while the repo's memory is only indexed. Several
// marked sections are sent in order. An unclosed marker marks nothing.
var alwaysSendSection = regexp.MustCompile(`(?s)<!--\s*reliant:always\s*-->(.*?)<!--\s*/reliant:always\s*-->`)

// alwaysSendSections is the text of content's always-send sections, joined.
func alwaysSendSections(content string) string {
	var parts []string
	for _, m := range alwaysSendSection.FindAllStringSubmatch(content, -1) {
		if part := strings.TrimSpace(m[1]); part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n\n")
}

// minSharedSectionChars is the smallest section worth replacing with a
// pointer: below it the pointer saves too little to be worth the indirection.
const minSharedSectionChars = 300

// dedupRepoMemorySections replaces each "## " section of a memory that is
// byte-identical (ignoring surrounding whitespace) to one sent already — sent
// maps it to the label of the message carrying it — with its heading and a
// line pointing there. It returns the memory and the sections it carries
// itself (under label), for the caller to add to sent once it is admitted.
func dedupRepoMemorySections(label, content string, sent map[string]string) (string, map[string]string) {
	preamble, sections := memorySections(content)
	carried := map[string]string{}
	var sb strings.Builder
	sb.WriteString(preamble)
	for _, section := range sections {
		key := strings.TrimSpace(section)
		if len(key) >= minSharedSectionChars {
			if carrier, ok := sent[key]; ok {
				heading, _, _ := strings.Cut(key, "\n")
				fmt.Fprintf(&sb, "%s\n\nSame as this section in the %s above; it applies here too.\n\n", heading, carrier)
				continue
			}
			carried[key] = label
		}
		sb.WriteString(section)
	}
	return strings.TrimSpace(sb.String()), carried
}

// memorySections splits markdown into the text before its first "## "
// heading and its "## " sections, each running to the next. A heading inside
// a fenced code block does not split. Joined, they are content.
func memorySections(content string) (string, []string) {
	var sections []string
	start := -1 // start of the current section; -1 while in the preamble
	preambleEnd := len(content)
	inFence := false
	for offset := 0; offset < len(content); {
		end := strings.IndexByte(content[offset:], '\n')
		next := len(content)
		if end >= 0 {
			next = offset + end + 1
		}
		line := content[offset:next]
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			inFence = !inFence
		case !inFence && strings.HasPrefix(line, "## "):
			if start < 0 {
				preambleEnd = offset
			} else {
				sections = append(sections, content[start:offset])
			}
			start = offset
		}
		offset = next
	}
	if start >= 0 {
		sections = append(sections, content[start:])
	}
	return content[:preambleEnd], sections
}

func systemText(text string) message.Message {
	return message.Message{
		Role:  message.System,
		Parts: []message.ContentPart{message.TextContent{Text: text}},
	}
}

// repoMemoryOmissionNotices warns once per project and omitted set: the same
// project omits the same repos on every request until its memories change.
type repoMemoryOmissionNotices struct {
	lastWarned sync.Map // projectID -> omitted set, joined
}

var repoMemoryOmissions = &repoMemoryOmissionNotices{}

func (n *repoMemoryOmissionNotices) warn(projectID string, omitted []string, budgetChars int) {
	set := strings.Join(omitted, ",")
	if previous, seen := n.lastWarned.Swap(projectID, set); seen && previous.(string) == set {
		return
	}
	logging.Warn("[CallLLM] Repo memories exceed their share of the context window; omitting some",
		"projectID", projectID,
		"omitted", omitted,
		"budgetChars", budgetChars,
		"budgetFraction", repoMemoryBudgetFraction)
}
