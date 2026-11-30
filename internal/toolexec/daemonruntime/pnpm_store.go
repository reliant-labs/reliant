// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"github.com/reliant-labs/reliant/internal/idlereclaim"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// pnpmStoreRoots are the mounts a sandboxed command's pnpm keeps a store at
// the root of (internal/credsandbox, pnpm_linux.go): the worktree root and
// the scratch root, besides the store the environment names and pnpm's
// default, which pnpmstore.Stores adds itself.
func pnpmStoreRoots() []string {
	var roots []string
	if r, err := worktreereclaim.DefaultRoot(); err == nil {
		roots = append(roots, r)
	}
	if r, err := idlereclaim.DefaultScratchRoot(); err == nil {
		roots = append(roots, r)
	}
	return roots
}
