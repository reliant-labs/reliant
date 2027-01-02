// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The scratch directories the system prompt gives every chat
// (~/.reliant/scratch/<chat>/), and the promises it makes about them
// (scratchDirGuidance in the workflow handlers). Two clean-ups act in them:
// the idle reclaim (internal/idlereclaim), and the machine sweep, which finds
// every linked worktree on the machine, the ones agents make in scratch
// included. Both read the rules here, so a .keep or a limit means the same to
// each.

const (
	// KeepFile is the marker that keeps a scratch directory whole: a file (or
	// directory) of this name at its top.
	KeepFile = ".keep"
	// DefaultScratchStripIdle is how long a scratch directory must have gone
	// unused before its regenerable output and clean, pushed worktrees go.
	// The machine sweep reclaims no worktree in one sooner (cleanIdleFor).
	DefaultScratchStripIdle = 48 * time.Hour
)

// DefaultScratchRoot is ~/.reliant/scratch, the directory the system prompt
// gives each chat a directory under.
func DefaultScratchRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".reliant", "scratch"), nil
}

// agentDirName matches a sub-agent's directory in its chat's scratch
// directory: the system prompt gives each sub-agent <chat dir>/<agent id>/,
// and an agent id is a UUID.
var agentDirName = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// IsAgentScratchDir reports whether name, in a chat's scratch directory, is a
// sub-agent's directory.
func IsAgentScratchDir(name string) bool { return agentDirName.MatchString(name) }

// KeptScratchDir is the scratch directory under root that holds path and has
// a KeepFile at its top, or "". The directories that count are the chat's
// (<root>/<chat>) and a sub-agent's in it (<root>/<chat>/<agent id>); a
// KeepFile anywhere else is a file like any other. One that cannot be read
// counts as there.
func KeptScratchDir(root, path string) string {
	if root == "" || !within(root, path) {
		return ""
	}
	root = resolvePath(root)
	rel, err := filepath.Rel(root, resolvePath(path))
	if err != nil {
		return ""
	}
	parts := strings.Split(rel, string(filepath.Separator))
	chat := filepath.Join(root, parts[0])
	if hasKeepFile(chat) {
		return chat
	}
	if len(parts) > 1 && IsAgentScratchDir(parts[1]) {
		if agent := filepath.Join(chat, parts[1]); hasKeepFile(agent) {
			return agent
		}
	}
	return ""
}

func hasKeepFile(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, KeepFile))
	return !errors.Is(err, fs.ErrNotExist)
}

// scratchKeep is why the checkout at path stays whatever its state, or "": it
// is in a scratch directory with a KeepFile.
func (r *Reclaimer) scratchKeep(path string) string {
	if dir := KeptScratchDir(r.ScratchRoot, path); dir != "" {
		return "its scratch directory " + dir + " has a " + KeepFile + " file"
	}
	return ""
}

// cleanIdleFor is how long the checkout at path must have been untouched
// before the sweep considers it: CleanIdle, and in a scratch directory at
// least the time the system prompt promises.
func (r *Reclaimer) cleanIdleFor(path string, opts SweepOptions) time.Duration {
	if r.ScratchRoot != "" && within(r.ScratchRoot, path) {
		return max(opts.CleanIdle, DefaultScratchStripIdle)
	}
	return opts.CleanIdle
}
