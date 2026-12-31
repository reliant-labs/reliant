// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// unreadLimitRefusal answers a call whose run's limit could not be read.
func unreadLimitRefusal(toolName string) string {
	return fmt.Sprintf("'%s' was not run: whether this run was started from an end user's run could not be read; try again", toolName)
}

// endUserStartedRefusal is why the run of chatID may not run toolName, having
// been started from an end user's run, or "". It refuses the tools no
// configuration gives an end user's run, however the call was made: an agent's
// call and a workflow step's alike, whatever set the call came with. A launch
// event that cannot be read refuses the call. (The rest of the end-user rules
// are applied with the turn's tool set and to each step, and a chat started for
// an end user is under them from the start.)
func (a *ExecuteToolsActivity) endUserStartedRefusal(ctx context.Context, chatID, toolName string) string {
	if !tools.EndUserNeverHas(toolName) {
		return ""
	}
	if a.triggers == nil {
		return unreadLimitRefusal(toolName)
	}
	limit, err := a.limits.read(ctx, a.triggers, chatID)
	if err != nil {
		slog.WarnContext(ctx, "[ExecuteTools] could not read the chat's launch event; refusing the call",
			"chatID", chatID, "tool", toolName, "error", err)
		return unreadLimitRefusal(toolName)
	}
	if !limit.Limited {
		return ""
	}
	return tools.EndUserNeverRefusal(toolName)
}

// unsetCallRefusal is why a call no model turn made may not run in a limited
// run, or "".
func (a *ExecuteToolsActivity) unsetCallRefusal(ctx context.Context, rtx RuntimeContext, toolName string) string {
	limited, err := a.limits.step(ctx, a.triggers, rtx)
	if err != nil {
		slog.WarnContext(ctx, "[ExecuteTools] could not read the chat's launch event; refusing the call",
			"chatID", rtx.ChatID, "tool", toolName, "error", err)
		return unreadLimitRefusal(toolName)
	}
	return endUserStepRefusal(limited, toolName, nil)
}
