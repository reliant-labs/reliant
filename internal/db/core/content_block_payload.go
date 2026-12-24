// Copyright (c) 2025 Reliant Labs
package core

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ContentBlockPayloadsWithToolCalls serializes content blocks for the
// `content_blocks` field of a live message update — the wire shape the client
// parses through MessageSchema — with each tool-call block's status, timing
// and child_workflow_id taken from its durable tool_calls row in
// toolCallsByID. It is the one serializer of that shape: when four writers
// open-coded it, a field (child_workflow_id) reached only some of them, and a
// spawn's preview rendered only after a reload. The reading half that loads
// the rows is chatupdates' message-update enrichment.
func ContentBlockPayloadsWithToolCalls(
	blocks []*MessageContentBlock,
	toolCallsByID map[string]*ToolCall,
) []map[string]interface{} {
	payloads := make([]map[string]interface{}, 0, len(blocks))
	for _, block := range blocks {
		blockData := map[string]interface{}{
			"id":    block.ID,
			"type":  block.BlockType,
			"index": block.Position,
		}

		if block.Content != nil {
			blockData["content"] = *block.Content
			if ProviderOnlyContent(block.BlockType) {
				blockData["content"] = ""
			}
		}
		if block.ToolName != nil {
			blockData["tool_name"] = *block.ToolName
		}
		if block.ToolInput != nil {
			blockData["input"] = *block.ToolInput
		}
		if block.IsError != nil {
			blockData["is_error"] = *block.IsError
		}
		if block.ToolCallID != nil {
			blockData["tool_call_id"] = *block.ToolCallID

			if call, found := toolCallsByID[*block.ToolCallID]; found {
				blockData["tool_call_status"] = call.Status
				if call.StartedAt != nil {
					blockData["started_at"] = call.StartedAt.Format(timestampLayout)
				}
				if call.CompletedAt != nil {
					blockData["completed_at"] = call.CompletedAt.Format(timestampLayout)
				}
				// Only when a child really exists. An empty string would make
				// "this spawn owns a thread" indistinguishable from "it does
				// not", which is the ambiguity the consumer must not have.
				if call.ChildWorkflowID != nil && *call.ChildWorkflowID != "" {
					blockData["child_workflow_id"] = *call.ChildWorkflowID
				}
			}
		}

		payloads = append(payloads, blockData)
	}
	return payloads
}

// ProviderOnlyContent reports whether a block type's content is for the model
// provider alone and must never reach a client. A REDACTED_THINKING block's
// content is Anthropic's sealed ciphertext: the next turn replays it to the
// provider unchanged, reading it from this table (messageconv), and no client
// has a use for it. Every client-facing serialization sends such a block with
// its type and position and an empty content, so a client still sees that the
// block exists. The stored row is never changed.
func ProviderOnlyContent(t reliantv1.ContentBlockType) bool {
	return t == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_REDACTED_THINKING
}

// AttachmentIDsFromBlocks returns the attachment ids referenced by image and
// file_reference blocks, in block order.
func AttachmentIDsFromBlocks(blocks []*MessageContentBlock) []string {
	ids := []string{}
	for _, block := range blocks {
		if (block.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE ||
			block.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE) &&
			block.Content != nil {
			ids = append(ids, *block.Content)
		}
	}
	return ids
}

// timestampLayout matches the format the read paths use for these fields, so
// a block looks the same whether it arrived live or on reload.
const timestampLayout = "2006-01-02T15:04:05.999999999Z07:00"
