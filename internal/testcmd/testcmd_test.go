// Copyright (c) 2026 Reliant Labs

//go:build unix

package testcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUntil(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "gate")
	for _, shell := range []string{"sh", "bash"} {
		cmd := exec.Command(shell, "-c", until("[ -e "+gate+" ]", 3)+"; exit 7")
		require.Error(t, cmd.Run())
		require.Equal(t, GaveUp, cmd.ProcessState.ExitCode(), "%s: nobody opens the gate", shell)
		require.NoError(t, exec.Command(shell, "-c", "false && "+until("false", 3)+"; exit 0").Run(), "%s: it is one command", shell)
	}
	require.NoError(t, os.WriteFile(gate, nil, 0o600))
	for _, shell := range []string{"sh", "bash"} {
		cmd := exec.Command(shell, "-c", Until("[ -e "+gate+" ]")+"; exit 7")
		require.Error(t, cmd.Run())
		require.Equal(t, 7, cmd.ProcessState.ExitCode(), "%s: the gate is open", shell)
	}
}
