// Copyright (c) 2025 Reliant Labs
package handlers

import (
	_ "embed"
	"slices"
	"strings"
)

// reliantCapabilities is the "What Reliant can do" routing guide: which Reliant
// feature fits which kind of request (triggered workflows, integrations,
// approvals, forge), and when forge is the default for something that will be
// deployed — frontend-only work included.
//
// It is rendered by the harness into every turn's base system prompt
// (getSystemPrompts), for every project, chat and sub-agent, local or cloud.
// It used to live only in the reliant.md a new project was scaffolded with, and
// that file is written ONCE: a project created before the guide existed, or
// before it changed, never got the current text, so its agents never learned
// that forge serves a landing page as well as a backend. Rendering it live is
// the same choice the forge framework memory made for the same reason
// (daemonruntime/forge_memory.go): a copy on disk drifts, the binary does not.
//
// It is embedded, static bytes and sits in the first system block, so it is
// part of the cached prompt prefix and costs no cache misses turn to turn.
//
//go:embed guidance/reliant_capabilities.md
var reliantCapabilities string

// tasksRowStart begins the guide's Tasks row. Tasks is not every caller's, so
// the row is sent only to a run that can use its tools.
const tasksRowStart = "| Work on the team's board"

// capabilitiesGuide is the guide as one run is sent it.
func capabilitiesGuide(tasks bool) string {
	guide := strings.TrimSpace(reliantCapabilities)
	if tasks {
		return guide
	}
	lines := slices.DeleteFunc(strings.Split(guide, "\n"), func(line string) bool {
		return strings.HasPrefix(line, tasksRowStart)
	})
	return strings.Join(lines, "\n")
}
