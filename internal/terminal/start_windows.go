// Copyright (c) 2025 Reliant Labs
//go:build windows

package terminal

import (
	"fmt"

	"github.com/aymanbagabas/go-pty"
)

// startShell starts session's shell on ptty, a ConPTY. Windows has no credential
// sandbox: a credentials-none shell gets the credentials-none environment
// only (env, built by the caller).
func startShell(session *Session, ptty pty.Pty, shell string, args []string, dir string, env []string, _ SessionOptions) error {
	cmd := ptty.Command(shell, args...)
	cmd.Dir, cmd.Env = dir, env
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start command: %w", err)
	}
	session.CMD = cmd
	return nil
}
