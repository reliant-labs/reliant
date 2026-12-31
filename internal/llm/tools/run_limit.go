// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// callerLimit is the limit on the run the calling chat is in: its end user's,
// or what its launch marked (authz.LimitOf). A turn made under the end-user
// rules limits it whatever the launch says.
func callerLimit(ctx context.Context, chat *db.Chat) (authz.RunLimit, error) {
	limit, err := authz.LimitOf(ctx, chat)
	if err != nil {
		return limit, err
	}
	if caps := CapabilitiesFrom(ctx); caps != nil && caps.EndUserRun {
		limit.Limited = true
	}
	return limit, nil
}

// startedByChat reports whether chatID's run is one parentChatID started
// itself with start_run, from a run started from an end user's run.
func startedByChat(ctx context.Context, launches runevents.LaunchEvents, parentChatID, chatID string) (bool, error) {
	event, err := launches.GetTriggerEventByChat(ctx, core.TriggerEventKindAgentStartRun, chatID)
	if errors.Is(err, core.ErrTriggerEventNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	parent, _ := event.Payload["parent_chat_id"].(string)
	return parent == parentChatID && runevents.IsEndUserRun(event.Payload), nil
}
