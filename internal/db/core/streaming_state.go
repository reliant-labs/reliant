// Copyright (c) 2025 Reliant Labs
package core

import (
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// StreamingStateInfo contains computed streaming state information
type StreamingStateInfo struct {
	State       string     // "streaming", "complete", "failed"
	StartedAt   *time.Time // When streaming started (first block created)
	CompletedAt *time.Time // When streaming completed (all blocks valid)
	IsComplete  bool       // Convenience flag
	IsStreaming bool       // Convenience flag
}

// ComputeStreamingState derives streaming state from message content blocks
// This is the new single source of truth - no mutable state fields needed
//
// Algorithm: Single pass through blocks for efficiency
// - Track first/last timestamps, validity, and orphaned tool calls in one pass
// - Early exit on invalid blocks
func ComputeStreamingState(blocks []MessageContentBlock) StreamingStateInfo {
	if len(blocks) == 0 {
		// No blocks means message creation started but never completed streaming
		return StreamingStateInfo{
			State:       "streaming",
			IsStreaming: true,
		}
	}

	// Single pass: track timestamps and validity
	var firstCreatedAt *time.Time
	var lastCreatedAt *time.Time

	for i := range blocks {
		block := &blocks[i]

		// Track first and last timestamps
		if firstCreatedAt == nil || block.CreatedAt.Before(*firstCreatedAt) {
			firstCreatedAt = &block.CreatedAt
		}
		if lastCreatedAt == nil || block.CreatedAt.After(*lastCreatedAt) {
			lastCreatedAt = &block.CreatedAt
		}

		// Early exit: if ANY block is invalid, streaming is incomplete
		if !IsBlockValid(block) {
			return StreamingStateInfo{
				State:       "streaming",
				StartedAt:   firstCreatedAt,
				IsStreaming: true,
			}
		}
	}

	// All blocks valid - message streaming is complete
	// Note: Whether tool execution has occurred is a separate concern checked at conversation level
	// Tool results are stored in separate TOOL role messages, not in the assistant message
	return StreamingStateInfo{
		State:       "complete",
		StartedAt:   firstCreatedAt,
		CompletedAt: lastCreatedAt,
		IsComplete:  true,
	}
}

// IsBlockValid checks if a content block has all required fields
func IsBlockValid(block *MessageContentBlock) bool {
	switch block.BlockType {
	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT:
		return block.Content != nil && *block.Content != ""

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL:
		return block.ToolCallID != nil && *block.ToolCallID != ""

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT:
		return block.ToolCallID != nil && *block.ToolCallID != "" && block.Content != nil

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_THINKING:
		// A signature with no readable text is a VALID thinking block. The
		// provider signs reasoning it does not always return in text form, and
		// the signature is what lets the next turn replay the block and
		// continue — requiring Content here would filter out exactly the rows
		// that keep a thread moving.
		if block.Content != nil && *block.Content != "" {
			return true
		}
		return block.ThoughtSignature != nil && *block.ThoughtSignature != ""

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_REDACTED_THINKING:
		// The sealed payload lives in Content and is the whole block.
		return block.Content != nil && *block.Content != ""

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
		reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE:
		return block.Content != nil && *block.Content != ""

	default:
		// Unknown block type - consider invalid
		return false
	}
}
