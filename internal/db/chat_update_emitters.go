// This is the database component: the exported surface is concrete data types
// (the core aliases, the typed update emitters, the pools and the test
// harness), and the queries live in internal/store, consumed through the
// interfaces the calling services declare for themselves (the
// narrow-consumer-interface pattern, as in internal/runs/contract.go). A
// contract.go here would be one wide interface no caller consumes.
//
//forge:exclude-contract: the database component (pools, migrator, core aliases, test harness); the queries are internal/store's, behind roles each consumer declares
package db

import (
	"context"
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ============================================================================
// TYPED CHAT UPDATE EMITTERS
// ============================================================================
// These methods provide type-safe emission of chat updates, replacing manual
// map[string]interface{} construction throughout the codebase.
//
// Each emitter:
// 1. Sets the update_type field automatically
// 2. Generates a consistent entity ID
// 3. Marshals to JSON
// 4. Calls CreateChatUpdate
// ============================================================================

// ChatUpdateWriter is where the typed emitters write (each takes one rather
// than being a repository method, so a caller's role names only the append).
// chatupdates.Service and rowreads.Updates satisfy it.
type ChatUpdateWriter interface {
	CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error
}

// EmitToolCallUpdate emits a tool call status update to chat_updates
func EmitToolCallUpdate(ctx context.Context, w ChatUpdateWriter, chatID string, update ToolCallUpdate) error {
	update.UpdateType = UpdateTypeToolCall
	data, err := MarshalUpdate(update)
	if err != nil {
		return fmt.Errorf("failed to marshal tool call update: %w", err)
	}
	return w.CreateChatUpdate(ctx, chatID, UpdateTypeToolCall, EntityIDForToolCall(update.ToolCallID), data)
}

// EmitToolCallCancelledUpdate emits a tool call cancelled update
func EmitToolCallCancelledUpdate(ctx context.Context, w ChatUpdateWriter, chatID string, update ToolCallUpdate) error {
	update.UpdateType = UpdateTypeToolCall
	update.Status = ToolCallStatusCancelled
	data, err := MarshalUpdate(update)
	if err != nil {
		return fmt.Errorf("failed to marshal tool call cancelled update: %w", err)
	}
	return w.CreateChatUpdate(ctx, chatID, UpdateTypeToolCall, EntityIDForToolCancelled(update.ToolCallID), data)
}

// EmitStreamFinalizedUpdate emits a stream_finalized marker for a
// pre-allocated assistant message id (delta identity protocol). entity_id is
// the message id itself so snapshot dedup keeps exactly one marker per message.
func EmitStreamFinalizedUpdate(ctx context.Context, w ChatUpdateWriter, chatID string, update StreamFinalizedUpdate) error {
	update.UpdateTypeName = "stream_finalized"
	data, err := MarshalUpdate(update)
	if err != nil {
		return fmt.Errorf("failed to marshal stream finalized update: %w", err)
	}
	return w.CreateChatUpdate(ctx, chatID, UpdateTypeStreamFinalized, update.MessageID, data)
}

// EmitAgentMessagesDrainedUpdate announces the mailbox rows a drain just
// turned into transcript messages, so the pending-queue strip can drop them in
// the same commit those messages appear in rather than waiting for its next
// poll.
//
// Callers MUST pass the transaction context the drain's saves run in. Emitted
// outside it, this would be visible to a reader before the messages it
// announces, and the strip would clear against a transcript that has not shown
// them yet -- the same message missing from both places, which is worse than
// showing it in both.
//
// entity_id is unique per drain (not per thread): every drain is a distinct
// event naming a distinct set of ids, so collapsing two of them under one
// entity in the snapshot dedup would lose the older one's ids.
func EmitAgentMessagesDrainedUpdate(ctx context.Context, w ChatUpdateWriter, chatID string, update AgentMessagesDrainedUpdate) error {
	update.UpdateTypeName = "agent_messages_drained"
	data, err := MarshalUpdate(update)
	if err != nil {
		return fmt.Errorf("failed to marshal agent messages drained update: %w", err)
	}
	return w.CreateChatUpdate(ctx, chatID, UpdateTypeAgentMessagesDrained,
		EntityIDForAgentMessagesDrained(update.Thread), data)
}

// EmitToolCallBackgroundedUpdate emits a tool call backgrounded update
func EmitToolCallBackgroundedUpdate(ctx context.Context, w ChatUpdateWriter, chatID string, update ToolCallUpdate) error {
	update.UpdateType = UpdateTypeToolCall
	update.Status = ToolCallStatusBackgrounded
	data, err := MarshalUpdate(update)
	if err != nil {
		return fmt.Errorf("failed to marshal tool call backgrounded update: %w", err)
	}
	return w.CreateChatUpdate(ctx, chatID, UpdateTypeToolCall, EntityIDForToolBackgrounded(update.ToolCallID), data)
}
