// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
)

func processOf(t *testing.T, id string) *shell.BackgroundProcess {
	t.Helper()
	p, err := shell.GetBackgroundManager().GetProcess(id)
	require.NoError(t, err)
	return p
}

func lastActive(t *testing.T, id string) time.Time {
	return shell.GetBackgroundManager().ReapOutlook(processOf(t, id)).LastActive
}
