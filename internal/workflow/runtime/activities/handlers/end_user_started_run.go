// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// endUserStartedRefusal is why the run of chatID may not run toolName, having
// been started from an end user's run, or "". It holds for an agent's call and
// for a workflow step's. A launch event that cannot be read refuses the call.
// (A chat started for an end user is under the end-user rules instead.)
func (a *ExecuteToolsActivity) endUserStartedRefusal(ctx context.Context, chatID, toolName string) string {
	if !tools.WithheldFromEndUserStartedRun(toolName) {
		return ""
	}
	unread := fmt.Sprintf("'%s' was not run: whether this run was started from an end user's run could not be read; try again", toolName)
	if a.triggers == nil {
		return unread
	}
	marked, err := runevents.StartedFromEndUserRun(ctx, a.triggers, chatID)
	if err != nil {
		slog.WarnContext(ctx, "[ExecuteTools] could not read the chat's launch event; refusing the call",
			"chatID", chatID, "tool", toolName, "error", err)
		return unread
	}
	if !marked {
		return ""
	}
	return fmt.Sprintf("'%s' was not run: this run was started from the run of one of your end users, "+
		"so it can't use the go-to-market tools, fire an automation or run a scenario, or change automations, saved workflows, scenarios, machines, machine pools or Forge Changes", toolName)
}
