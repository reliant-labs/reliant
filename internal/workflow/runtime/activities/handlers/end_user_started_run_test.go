// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// unreadableLaunch fails every read of a launch event.
type unreadableLaunch struct{ markedLaunch }

func (unreadableLaunch) GetTriggerEventByChat(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, errors.New("database unavailable")
}

// A run started from an end user's run changes no automation or workflow,
// whether an agent asks or a step; the owner's own runs do.
func TestEndUserStartedRunMayNotChangeWhatRunsLater(t *testing.T) {
	t.Parallel()
	withheld := []string{
		tools.ToolCreateTriggerActivation, tools.ToolUpdateTriggerActivation, tools.ToolEnableTrigger,
		tools.ToolPauseTrigger, tools.ToolDeleteTrigger,
		tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow,
	}
	ctx := context.Background()
	marked := &ExecuteToolsActivity{triggers: markedLaunch{}}
	unreadable := &ExecuteToolsActivity{triggers: unreadableLaunch{}}
	for _, name := range withheld {
		assert.Contains(t, marked.endUserStartedRefusal(ctx, "chat", name), "end users", name)
		assert.Contains(t, unreadable.endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Contains(t, (&ExecuteToolsActivity{}).endUserStartedRefusal(ctx, "chat", name), "could not be read", name)
		assert.Empty(t, (&ExecuteToolsActivity{triggers: &attendanceStore{}}).endUserStartedRefusal(ctx, "chat", name), name)
	}
	for _, name := range []string{tools.ToolFetch, tools.ToolListTriggers, tools.ToolGetWorkflow} {
		assert.Empty(t, unreadable.endUserStartedRefusal(ctx, "chat", name), name)
	}
}
