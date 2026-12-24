// Copyright (c) 2026 Reliant Labs

// Package cputier names the CPU tiers a machine's commands are grouped in, and
// parses the weights a machine gives them.
//
// Why. Each command the daemon runs has a cgroup of its own, and a run's
// commands get the cpu.weight its root workflow declares (placement.cpu_weight,
// internal/proctree). With every command cgroup a sibling of every other, a
// kind of work's share of a saturated machine grows with how many commands it
// runs: eight PR checks at 100 outweigh one main gate at 400 (cicd and
// ovh-build-1, 2026-12-17). A tier is a parent cgroup with one weight from the
// machine's configuration, so the share of the work under it no longer scales
// with its command count:
//
//	commands/
//	├── release/      cpu.weight: the machine's release weight
//	│   └── cmd-<pid>-<n>/   cpu.weight: its run's placement.cpu_weight
//	├── gate/
//	├── pr/
//	├── automation/   workflow runs that declare no tier
//	├── chat/         interactive agent chats
//	└── default/      commands whose tier this machine does not configure
//
// The server picks a run's tier (ForRun) and sends it with each command; the
// daemon resolves it against its own configuration (Weights.Resolve).
//
//forge:exclude-contract: names and a parser shared by the workflow schema, the server's run context and the daemon's cgroups; pure values, no implementation to substitute
package cputier

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The well-known tiers. A workflow may declare any valid name (ValidName); a
// machine that does not configure it runs its commands in Default.
const (
	// Release is release work: the release train, a production hotfix.
	Release = "release"
	// Gate is the merge gate of a repository's main branch.
	Gate = "gate"
	// PR is the review pipeline of pull requests.
	PR = "pr"
	// Automation is every workflow run that declares no tier.
	Automation = "automation"
	// Chat is an interactive agent chat (builtin://agent started by a
	// person, not by a trigger) and everything it spawns.
	Chat = "chat"
	// Default holds the commands whose tier the machine does not configure,
	// and those a server older than tiers sends with none.
	Default = "default"
)

// WellKnown lists the well-known tiers, highest priority first.
var WellKnown = []string{Release, Gate, PR, Automation, Chat, Default}

// IsWellKnown reports whether name is one of WellKnown.
func IsWellKnown(name string) bool { return slices.Contains(WellKnown, name) }

// Recommended is the weight of each well-known tier the daemon setting
// cpu_tiers "on" applies: release work far above the main gate, the gate
// above pull requests 4:1, pull requests above automation and agents' chats.
// cpu.weight divides only CPU the tiers contend for: an idle machine still
// gives any tier all it asks for.
var Recommended = Weights{Release: 10000, Gate: 2500, PR: 600, Automation: 200, Chat: 100, Default: 100}

// The bounds the kernel puts on cpu.weight.
const (
	MinWeight = 1
	MaxWeight = 10000
)

// maxNameLen bounds a tier's name, which is a cgroup directory's.
const maxNameLen = 32

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// ValidName says why name cannot be a tier, nil when it can: lowercase
// letters, digits, '-' and '_', starting with a letter, at most 32 bytes. It
// names a cgroup directory beside the daemon's command cgroups, so it must
// not look like one (cmd-*).
func ValidName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("a tier name is empty")
	case len(name) > maxNameLen:
		return fmt.Errorf("tier %q is longer than %d characters", name, maxNameLen)
	case !namePattern.MatchString(name):
		return fmt.Errorf("tier %q must be lowercase letters, digits, '-' or '_', starting with a letter", name)
	case strings.HasPrefix(name, "cmd-"):
		return fmt.Errorf("tier %q may not start with cmd-, which names the daemon's command cgroups", name)
	}
	return nil
}

// ForRun is the tier of a run's commands: the one its root workflow declares
// (placement.tier); else Chat for an interactive chat; else Automation.
func ForRun(declared string, interactive bool) string {
	switch {
	case declared != "":
		return declared
	case interactive:
		return Chat
	default:
		return Automation
	}
}

// Weights is a machine's cpu.weight for each tier it configures. A nil
// Weights configures none: commands run without tiers, each command cgroup
// a sibling of every other.
type Weights map[string]int

// Resolve is the tier a command of tier is run in on this machine: tier
// itself when configured, else Default.
func (w Weights) Resolve(tier string) string {
	if _, ok := w[tier]; ok && tier != "" {
		return tier
	}
	return Default
}

// Names lists the configured tiers, highest weight first, then by name.
func (w Weights) Names() []string {
	names := make([]string, 0, len(w))
	for name := range w {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		if w[a] != w[b] {
			return w[b] - w[a]
		}
		return strings.Compare(a, b)
	})
	return names
}

// String is w in the form Parse reads, highest weight first.
func (w Weights) String() string {
	parts := make([]string, 0, len(w))
	for _, name := range w.Names() {
		parts = append(parts, name+"="+strconv.Itoa(w[name]))
	}
	return strings.Join(parts, ",")
}

// Parse reads the daemon setting cpu_tiers (env RELIANT_CPU_TIERS):
//
//   - "" or "off": nil, no tiers (the daemon's behaviour before tiers);
//   - "on": Recommended;
//   - "<tier>=<weight>,...", e.g. "release=10000,gate=2500,pr=600": those
//     tiers at those weights (1-10000), and Default at the kernel's 100
//     unless listed.
func Parse(s string) (Weights, error) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case "", "off":
		return nil, nil
	case "on":
		return maps.Clone(Recommended), nil
	}
	w := Weights{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, value, ok := strings.Cut(part, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !ok {
			return nil, fmt.Errorf("%q is not <tier>=<weight>", part)
		}
		if err := ValidName(name); err != nil {
			return nil, err
		}
		if _, dup := w[name]; dup {
			return nil, fmt.Errorf("tier %q is set twice", name)
		}
		n, err := strconv.Atoi(value)
		if err != nil || n < MinWeight || n > MaxWeight {
			return nil, fmt.Errorf("tier %s: weight %q is not a whole number from %d to %d", name, value, MinWeight, MaxWeight)
		}
		w[name] = n
	}
	if len(w) == 0 {
		return nil, fmt.Errorf("%q sets no tier: want off, on, or a list of <tier>=<weight>", s)
	}
	if _, ok := w[Default]; !ok {
		w[Default] = 100
	}
	return w, nil
}
