// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ToolCallStatusStore is the slice of Repository UpsertToolCallStatus reads
// and writes, so a caller holding a narrower repository can still record a
// transition.
type ToolCallStatusStore interface {
	GetToolCall(ctx context.Context, id string) (*core.ToolCall, error)
	GetContentBlockByToolCallID(ctx context.Context, toolCallID string) (*MessageContentBlock, error)
	GetMessage(ctx context.Context, id string) (*Message, error)
	CreateToolCallStatus(ctx context.Context, call *core.ToolCall) error
	UpdateToolCallStatus(ctx context.Context, call *core.ToolCall) error
}

// UpsertToolCallStatus records a tool call status transition without losing
// what an earlier transition already established.
//
// Tool status is written from three independent places -- the execute_tools
// activity, the EmitToolCallStatus activity on the spawn path, and the
// CancelToolCall/ConvertToBackground handlers -- and each knows only part of
// the call. A handler cancelling a call knows nothing about the started_at the
// activity recorded. So a column the caller leaves unset keeps the row's value,
// and store.UpsertToolCall, which replaces the row, is not used here.
//
// Terminal is a one-way door, and the first terminal write wins: a call that
// has completed, failed or been cancelled keeps its outcome, whatever a writer
// that still believes it is running says later. Such a write is not an error:
// it is bookkeeping about a transition that has been overtaken by events. If it
// names the background process the call's command runs on as, the row takes
// that, and the reconciler follows the process.
//
// Those rules are the statement's (store.UpdateToolCallStatus,
// store.CreateToolCallStatus), not this function's, because two writers can
// overlap: a stop reads a running call, the tool ends, and the stop writes. The
// statement checks the row as it is when it writes. In a transaction whose
// snapshot is older than the row, it fails with 40001 and the transaction runs
// again. The read here only decides whether there is anything to write, whether
// the row may be created and whether the message must be looked up.
//
// The row must be THIS chat's. A tool call id is the model provider's, and a
// provider can hand two chats the same one. A write for a call another chat
// holds is refused with core.ErrToolCallIDInAnotherChat. A row deleted after
// the read is not made again: that is svcerr.NotFound.
func UpsertToolCallStatus(ctx context.Context, repo ToolCallStatusStore, call *core.ToolCall) error {
	if call == nil {
		return nil
	}

	// An unreadable row is written like a missing one: the statement finds it.
	write := repo.CreateToolCallStatus
	if existing, err := repo.GetToolCall(ctx, call.ID); err == nil && existing != nil && existing.ChatID == call.ChatID {
		if existing.Status.IsTerminal() && !call.Status.IsTerminal() && (call.BackgroundProcessID == nil || call.DaemonID == nil) {
			return nil // a call that is over stays so: the statement would write nothing
		}
		write = repo.UpdateToolCallStatus
		if call.MessageID == nil {
			call.MessageID = existing.MessageID
		}
		if call.ThreadID == nil {
			call.ThreadID = existing.ThreadID
		}
	}

	resolveToolCallMessage(ctx, repo, call)

	err := write(ctx, call)
	if errors.Is(err, core.ErrToolCallIDInAnotherChat) {
		logging.WarnContext(ctx, "[ToolCallStatus] Tool call id is already used by another chat's call; not recording this chat's status",
			"tool_call_id", call.ID, "chat_id", call.ChatID, "status", call.Status)
	}
	return err
}

// resolveToolCallMessage fills in message_id (and thread_id) from the call's
// own content block when the writer did not supply them.
//
// Only one of the writers that reach this function has a *db.Message in hand
// (the CancelToolCall / ConvertToBackground handlers). The two that run during
// a live tool call -- the execute_tools activity and the EmitToolCallStatus
// activity on the spawn path -- are workflow-side and never had one: a spawn's
// config carries toolCallID, childWorkflowID, prompt and preset, and the proto
// ToolCallMsg it is parsed from is only {id, name, input}. So the rows those
// writers create have message_id NULL.
//
// That NULL is not cosmetic. Every read path enriches tool-call blocks via
// ListToolCallsByMessageIDs, whose predicate is `WHERE message_id IN (...)` --
// a NULL row can never match it. The block therefore shipped without the
// child_workflow_id that names the thread a spawn owns, and the spawn's
// preview had nothing to render for the entire time it was running. It filled
// in on reload only because a later, message-aware write had populated the
// column by then.
//
// The link is recoverable because the ordering guarantees it: the assistant
// message and its tool_call block are persisted BEFORE tools execute. Measured
// on live data, the block predates its tool_calls row by 0.11-0.30s in every
// case, and all 124 historical rows with a NULL message_id have a block that
// carries one. So this is a lookup, not a guess.
//
// Best-effort, like everything else on this path: a tool call must never fail
// because its bookkeeping could not find a message.
func resolveToolCallMessage(ctx context.Context, repo ToolCallStatusStore, call *core.ToolCall) {
	if call.MessageID != nil && *call.MessageID != "" {
		return
	}
	if call.ID == "" {
		return
	}

	block, err := repo.GetContentBlockByToolCallID(ctx, call.ID)
	if err != nil || block == nil || block.MessageID == "" {
		return
	}
	// The lookup is by tool call id alone, so the block can be another chat's
	// call under the same provider-chosen id. Link only a message in this
	// call's chat: a call pointing at another chat's message is shown in that
	// chat's transcript.
	msg, err := repo.GetMessage(ctx, block.MessageID)
	if err != nil || msg == nil || msg.ChatID != call.ChatID {
		return
	}
	call.MessageID = &block.MessageID

	// The message's thread is the call's thread. Same reasoning: the writers
	// that lack a message usually lack the thread too.
	if (call.ThreadID == nil || *call.ThreadID == "") && msg.ThreadID != "" {
		call.ThreadID = &msg.ThreadID
	}
}
