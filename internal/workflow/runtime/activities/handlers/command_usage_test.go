// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/commandusage"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A run step's command reports what it used to the step that ran it.
func TestExecuteCommandNotesWhatTheCommandUsed(t *testing.T) {
	executor := NewRemoteRunExecutor(&fixedToolExecutor{result: &toolexec.ToolResult{
		Success: true, Content: `{"stdout":"ok","exit_code":0}`, Metadata: `{"usage":{"cpu_ms":12,"written_bytes":34}}`,
	}})
	ctx, used := commandusage.Collect(context.Background())
	_, err := executor.ExecuteCommand(ctx, "make", "/w", 1000, nil)
	require.NoError(t, err)
	assert.Equal(t, commandusage.Usage{CPUMs: ptr.Of(int64(12)), WrittenBytes: ptr.Of(int64(34))}, used.Total())
}

// Another tool's "usage" is its own, whatever it means.
func TestOnlyTheShellToolsUsageIsCounted(t *testing.T) {
	ctx, used := commandusage.Collect(context.Background())
	result := &toolexec.ToolResult{Metadata: `{"usage":{"cpu_ms":12}}`}
	noteCommandUsage(ctx, "mcp__acme__report", result)
	noteCommandUsage(ctx, names.ToolShell, nil)
	assert.False(t, used.Total().Known())
	noteCommandUsage(ctx, names.ToolShell, result)
	assert.True(t, used.Total().Known())
}
