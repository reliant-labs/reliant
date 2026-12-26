// Copyright (c) 2026 Reliant Labs
//
//forge:exclude-contract: holds the two functions the daemon and the CLI install to build git and gh commands; no I/O of its own

// Package gitrunner is how a package the server roles import for its types
// runs git on a daemon without linking the code that does. The daemon and the
// CLI commands that need it install the runner (gitutil's); a server role
// installs none, so there every command fails before anything starts.
package gitrunner

import (
	"context"
	"errors"
	"os/exec"
	"sync/atomic"
)

// ErrNotInstalled is what a command returns in a process that installed no
// runner.
var ErrNotInstalled = errors.New("git runs on the daemon only: this process installed no git runner")

// Runner builds git and gh commands; see gitutil.CommandEnv and GHCommand.
type Runner struct {
	Git func(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd
	GH  func(ctx context.Context, dir string, args ...string) *exec.Cmd
}

var installed atomic.Pointer[Runner]

// Install makes r this process's runner.
func Install(r Runner) { installed.Store(&r) }

// Git is a git command in dir with the environment env (nil: this process's).
func Git(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	if r := installed.Load(); r != nil && r.Git != nil {
		return r.Git(ctx, dir, env, args...)
	}
	return &exec.Cmd{Err: ErrNotInstalled}
}

// GH is a gh command in dir.
func GH(ctx context.Context, dir string, args ...string) *exec.Cmd {
	if r := installed.Load(); r != nil && r.GH != nil {
		return r.GH(ctx, dir, args...)
	}
	return &exec.Cmd{Err: ErrNotInstalled}
}
