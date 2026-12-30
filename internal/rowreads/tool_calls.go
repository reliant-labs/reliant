// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The tool-call rows. Every area that records or shows a tool call names
// these in its store role, so they ride with the by-id reads rather than in
// a role of their own. The two writes are here for the same reason: a role
// that records a call's status also reads it back, and both run on the ctx
// they are given, so a call or result written inside the transaction that
// persists its message joins it. A call written outside that transaction
// would be visible (or lost) independently of the message it belongs to,
// which is exactly the call/result desynchronization these tables exist to
// prevent.

// GetToolCall reads one call; a missing row is svcerr.NotFound.
func (r Reads) GetToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	if r.toolCalls == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("tool call ID cannot be empty")
	}
	call, err := r.toolCalls.FindToolCall(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get tool call: %w", err)
	}
	if call == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("tool call"), id)
	}
	return call, nil
}

// UpsertToolCall writes a tool call, replacing the same chat's row with its
// id (store.UpsertToolCall: retry-idempotent; another chat's row is never
// replaced, core.ErrToolCallIDInAnotherChat).
func (r Reads) UpsertToolCall(ctx context.Context, call *core.ToolCall) error {
	if r.toolCalls == nil {
		return ErrNoDatabase
	}
	return r.toolCalls.UpsertToolCall(ctx, call)
}

// CreateToolCallStatus and UpdateToolCallStatus are db.UpsertToolCallStatus's
// two writes (store.CreateToolCallStatus, store.UpdateToolCallStatus).
func (r Reads) CreateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	if r.toolCalls == nil {
		return ErrNoDatabase
	}
	return r.toolCalls.CreateToolCallStatus(ctx, call)
}

func (r Reads) UpdateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	if r.toolCalls == nil {
		return ErrNoDatabase
	}
	return r.toolCalls.UpdateToolCallStatus(ctx, call)
}

// UpsertToolCallResult writes a result for chatID's call
// (store.UpsertToolCallResult: fails with core.ErrToolCallIDInAnotherChat
// unless the call exists and is chatID's).
func (r Reads) UpsertToolCallResult(ctx context.Context, chatID string, result *core.ToolCallResult) error {
	if r.toolCallResults == nil {
		return ErrNoDatabase
	}
	return r.toolCallResults.UpsertToolCallResult(ctx, chatID, result)
}

// FindToolCallResult reads the result recorded for one call, or (nil, nil) if
// none was ever written.
func (r Reads) FindToolCallResult(ctx context.Context, toolCallID string) (*core.ToolCallResult, error) {
	if r.toolCallResults == nil {
		return nil, ErrNoDatabase
	}
	return r.toolCallResults.FindToolCallResult(ctx, toolCallID)
}

// ListToolCallsByMessageIDs batches the message read path's tool-call lookup:
// loading a page of messages must not issue one query per message.
func (r Reads) ListToolCallsByMessageIDs(ctx context.Context, messageIDs []string) ([]*core.ToolCall, error) {
	if r.toolCalls == nil {
		return nil, ErrNoDatabase
	}
	calls, err := r.toolCalls.ListToolCallsByMessageIDs(ctx, messageIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list tool calls for messages: %w", err)
	}
	return calls, nil
}

// ListLiveToolCallsByChat reads a chat's non-terminal calls (pending,
// executing, backgrounded) without touching its terminal history.
func (r Reads) ListLiveToolCallsByChat(ctx context.Context, chatID string) ([]*core.ToolCall, error) {
	if r.toolCalls == nil {
		return nil, ErrNoDatabase
	}
	calls, err := r.toolCalls.ListLiveToolCallsByChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("failed to list live tool calls by chat: %w", err)
	}
	return calls, nil
}

// ListToolCallsByIDs reads calls by their own primary key.
//
// The by-message read above depends on tool_calls.message_id, which is a
// link the writer has to remember to set; when a live writer did not have a
// message in hand, that column was NULL and the by-message query could not
// see the row at all. A block always carries its tool_call_id, so keying off
// it is the lookup that cannot miss. Readers use both and merge (see
// messageproto.AssembleForDisplay).
func (r Reads) ListToolCallsByIDs(ctx context.Context, toolCallIDs []string) ([]*core.ToolCall, error) {
	if r.toolCalls == nil {
		return nil, ErrNoDatabase
	}
	calls, err := r.toolCalls.ListToolCallsByIDs(ctx, toolCallIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to list tool calls by id: %w", err)
	}
	return calls, nil
}
