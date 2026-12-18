// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// CoreMemory builds the core memory block (MEMORY_DESIGN.md §5.2): the small
// always-in-prompt system message of facts Reliant remembers, chosen once per
// context window. memory.Service satisfies it.
type CoreMemory interface {
	CoreBlock(ctx context.Context, req memory.CoreRequest) (*memory.CoreBlock, error)
}

// coreMemoryTimeout bounds the block's reads: a slow memory store costs a
// turn its block, never the turn.
const coreMemoryTimeout = 5 * time.Second

// WithCoreMemory wires the core memory block into every turn not excluded
// from ambient memory. Unwired (nil), turns carry no block: tests, and
// deployments without the memory store. It is not a rollout gate.
func (a *CallLLMActivity) WithCoreMemory(m CoreMemory) *CallLLMActivity {
	a.coreMemory = m
	return a
}

// coreMemoryMessage is the turn's core memory block as one system message, or
// nil for none. Its caller places it inside the ambient-memory exclusion
// check, after the rule files (reliant.md, repo memories).
//
// It fails open: memory is an aid, so an error reading it (or recording which
// facts the block shows) logs and sends the turn without the block, never
// fails the turn.
func (a *CallLLMActivity) coreMemoryMessage(ctx context.Context, chat *db.Chat, thread string, rtx RuntimeContext, contextTokens int64) *message.Message {
	if a.coreMemory == nil || chat == nil || chat.UserID == "" || thread == "" {
		return nil
	}
	logger := activity.GetLogger(ctx)
	cw, err := a.repo.GetLatestContextWindow(ctx, thread)
	if err != nil || cw == nil {
		logger.Warn("[CallLLM] No context window for the core memory block; sending without it", "chatID", chat.ID, "thread", thread, "error", err)
		return nil
	}
	req := memory.CoreRequest{
		ActorUserID:     chat.UserID,
		ChatID:          chat.ID,
		ThreadID:        thread,
		ContextWindowID: cw.ID,
		WindowStart:     cw.CreatedAt,
		ContextTokens:   int(contextTokens),
	}
	if p := rtx.MemoryPolicy; p != nil {
		req.Policy = &memory.Policy{Read: p.Read, Write: p.Write}
		req.PolicyFrom = p.From
	}
	readCtx, cancel := context.WithTimeout(ctx, coreMemoryTimeout)
	defer cancel()
	block, err := a.coreMemory.CoreBlock(readCtx, req)
	if err != nil {
		logger.Warn("[CallLLM] Core memory block unavailable; sending without it", "chatID", chat.ID, "thread", thread, "error", err)
		return nil
	}
	if block == nil || block.Text == "" {
		return nil
	}
	return &message.Message{Role: message.System, Parts: []message.ContentPart{message.TextContent{Text: block.Text}}}
}
