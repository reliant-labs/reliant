// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authortag"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// defaultReadLimit is how many updates a read returns when its caller names
// no limit.
const defaultReadLimit = 100

func (s *service) GetLatestUpdateSequence(ctx context.Context, chatID string) (int64, error) {
	return s.log.LatestChatUpdateSequence(ctx, chatID)
}

func (s *service) GetChatCompactedThrough(ctx context.Context, chatID string) (int64, error) {
	return s.log.ChatCompactedThrough(ctx, chatID)
}

func (s *service) ListErrorUpdatesInRange(ctx context.Context, chatID string, from *time.Time, thread string, beforeSeq int64) ([]core.ChatUpdate, error) {
	return s.log.ErrorUpdatesInRange(ctx, chatID, from, thread, beforeSeq)
}

func (s *service) GetLatestWorkflowNodeUpdates(ctx context.Context, chatID, workflowID string) ([]core.ChatUpdate, error) {
	return s.log.LatestWorkflowNodeUpdates(ctx, chatID, workflowID)
}

func (s *service) GetLatestUserUpdateSequence(ctx context.Context, userID string) (int64, error) {
	return s.log.LatestUserUpdateSequence(ctx, userID)
}

func (s *service) GetUserUpdatesSince(ctx context.Context, userID string, sinceSeq int64, limit int) ([]core.UserUpdate, error) {
	if limit <= 0 {
		limit = defaultReadLimit
	}
	return s.log.UserUpdatesSince(ctx, userID, sinceSeq, limit)
}

func (s *service) GetUpdatesSince(ctx context.Context, chatID string, sinceSeq int64, limit int) ([]core.ChatUpdate, error) {
	if limit <= 0 {
		limit = defaultReadLimit
	}
	updates, err := s.log.ChatUpdatesSince(ctx, chatID, sinceSeq, limit)
	if err != nil {
		return nil, err
	}
	for i := range updates {
		update := &updates[i]
		if update.UpdateType != reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE {
			continue
		}
		// Only a minimal message update (no content_blocks yet) is completed.
		// Only the top-level keys are needed, so the blocks stay undecoded.
		var dataMap map[string]json.RawMessage
		if err := json.Unmarshal(update.Data, &dataMap); err != nil {
			continue
		}
		if _, hasContentBlocks := dataMap["content_blocks"]; hasContentBlocks {
			continue
		}
		enrichedData, err := s.enrichMessageUpdate(ctx, *update)
		if err != nil {
			// The update still goes out, as written.
			logging.WarnContext(ctx, "Failed to enrich message update",
				"error", err,
				"messageID", update.EntityID,
				"sequence", update.SequenceNumber)
			continue
		}
		update.Data = enrichedData
	}
	return updates, nil
}

// enrichMessageUpdate completes a message update with the message's content
// blocks and attachments, so a stream client receives the whole
// MessageWithBlocks object.
func (s *service) enrichMessageUpdate(ctx context.Context, update core.ChatUpdate) (json.RawMessage, error) {
	if s.messages == nil {
		return nil, fmt.Errorf("no message reads to enrich with")
	}
	var updateData map[string]interface{}
	if err := json.Unmarshal(update.Data, &updateData); err != nil {
		return nil, fmt.Errorf("failed to parse update data: %w", err)
	}
	messageID, ok := updateData["id"].(string)
	if !ok {
		return nil, fmt.Errorf("message ID not found in update data")
	}

	msg, err := s.messages.FindMessage(ctx, messageID)
	if err == nil && msg == nil {
		err = fmt.Errorf("%w: %s", svcerr.NotFound("message"), messageID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get message: %w", err)
	}

	blocks, err := s.messages.ListContentBlocks(ctx, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get content blocks: %w", err)
	}

	// Streaming state is derived from the blocks; no column stores it.
	blockValues := make([]core.MessageContentBlock, len(blocks))
	for i, block := range blocks {
		if block != nil {
			blockValues[i] = *block
		}
	}
	streamingState := core.ComputeStreamingState(blockValues)

	attachments := s.attachmentPayloads(ctx, messageID, blocks)
	contentBlocks := s.contentBlockPayloads(ctx, blocks)

	// context_sequence, from the context window, for frontend compatibility.
	var contextSequence int
	cw, err := s.messages.GetContextWindow(ctx, msg.ContextWindowID)
	if err != nil {
		return nil, fmt.Errorf("failed to get context window for message %s: %w", msg.ID, err)
	}
	if cw != nil {
		contextSequence = cw.Sequence
	}

	// seq is the chat-global order the client sorts by. Omitting it makes a
	// live message deserialize with seq 0, which sorts it to the top of the
	// transcript instead of the bottom — the message arrives but appears to
	// go missing. `ordinal` rides along only for consumers that have not
	// moved off it yet; nothing orders by it.
	enrichedData := core.MessageUpdateData{
		UpdateType:      "message",
		ID:              msg.ID,
		Role:            msg.Role,
		Seq:             msg.Seq,
		Ordinal:         msg.Ordinal,
		Thread:          msg.ThreadID,
		ContextSequence: &contextSequence,
		ContextWindowID: msg.ContextWindowID,
		StreamingState:  streamingState.State,
		CreatedAt:       msg.CreatedAt.Format(time.RFC3339),
		UpdatedAt:       msg.UpdatedAt.Format(time.RFC3339),
		ContentBlocks:   contentBlocks,
		Attachments:     &attachments, // for image preview
	}
	if msg.TokenCount != nil {
		enrichedData.TokenCount = msg.TokenCount
	}
	// See the note in messagewrite.SaveMessageToThreadWithID: dropping display_style here
	// makes a HIDDEN message render until the next reload.
	if msg.DisplayStyle != nil {
		style := int32(*msg.DisplayStyle)
		enrichedData.DisplayStyle = &style
	}
	if msg.SenderThreadID != nil && msg.SenderKind != nil {
		var title *string
		if t, err := s.messages.GetThread(ctx, *msg.SenderThreadID); err == nil && t != nil {
			title = t.Title
		}
		var subject string
		if msg.SenderSubject != nil {
			subject = *msg.SenderSubject
		}
		enrichedData.Sender = core.NewMessageSenderPayload(*msg.SenderThreadID, title, *msg.SenderKind, subject)
	}
	enrichedData.AuthorUserID, enrichedData.AuthorName = authortag.Wire(msg.AuthorUserID, msg.AuthorName)

	enrichedJSON, err := json.Marshal(enrichedData)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal enriched data: %w", err)
	}
	return enrichedJSON, nil
}

// attachmentPayloads is the attachments the message's image and
// file_reference blocks name, with their stored metadata, or a placeholder
// for one whose row is not found.
func (s *service) attachmentPayloads(ctx context.Context, messageID string, blocks []*core.MessageContentBlock) []map[string]interface{} {
	attachmentIDs := core.AttachmentIDsFromBlocks(blocks)
	attachmentMap := make(map[string]*core.Attachment)
	if len(attachmentIDs) > 0 {
		attachmentsData, err := s.messages.GetAttachmentsByIDs(ctx, attachmentIDs)
		if err != nil {
			// Continue with placeholder data.
			logging.WarnContext(ctx, "Failed to fetch attachments for message update", "error", err, "messageID", messageID)
		} else {
			for _, att := range attachmentsData {
				attachmentMap[att.ID] = att
			}
		}
	}

	attachments := []map[string]interface{}{}
	for _, block := range blocks {
		if (block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE && block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE) || block.Content == nil {
			continue
		}
		attachmentID := *block.Content
		if att, found := attachmentMap[attachmentID]; found {
			attachments = append(attachments, map[string]interface{}{
				"id":        att.ID,
				"filename":  att.Filename,
				"size":      att.Size,
				"mime_type": att.MimeType,
				"url":       fmt.Sprintf("/api/attachments/%s", att.ID),
			})
			continue
		}
		defaultFilename := "file"
		defaultMime := "application/octet-stream"
		if block.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE {
			defaultFilename = "image"
			defaultMime = "image/jpeg"
		}
		logging.WarnContext(ctx, "Attachment not found in database, using placeholder", "attachmentID", attachmentID, "messageID", messageID)
		attachments = append(attachments, map[string]interface{}{
			"id":        attachmentID,
			"filename":  defaultFilename,
			"size":      0,
			"mime_type": defaultMime,
			"url":       fmt.Sprintf("/api/attachments/%s", attachmentID),
		})
	}
	return attachments
}

// contentBlockPayloads serializes blocks for the `content_blocks` field of a
// live message update (core.ContentBlockPayloadsWithToolCalls), with each
// tool-call block enriched from its durable tool_calls row, so status and
// child_workflow_id travel with the block the same way they do on the read
// paths (see messageproto.AssembleForDisplay). The rows are read by the ids
// the blocks name, not by tool_calls.message_id, which the live writers could
// not populate.
func (s *service) contentBlockPayloads(ctx context.Context, blocks []*core.MessageContentBlock) []map[string]interface{} {
	toolCallIDs := make([]string, 0, len(blocks))
	for _, block := range blocks {
		if block.ToolCallID != nil && *block.ToolCallID != "" {
			toolCallIDs = append(toolCallIDs, *block.ToolCallID)
		}
	}
	toolCallsByID := make(map[string]*core.ToolCall, len(toolCallIDs))
	if len(toolCallIDs) > 0 {
		if calls, err := s.messages.ListToolCallsByIDs(ctx, toolCallIDs); err != nil {
			// Non-fatal: the block still renders, without its durable
			// status. Logged so a systematic failure is visible instead of
			// showing up as spawns that never preview.
			logging.WarnContext(ctx, "Failed to load tool calls for content block payload", "error", err)
		} else {
			for _, call := range calls {
				toolCallsByID[call.ID] = call
			}
		}
	}
	return core.ContentBlockPayloadsWithToolCalls(blocks, toolCallsByID)
}

func (s *service) BackfillIncompleteChatUpdateHeads(ctx context.Context, batch int, pause time.Duration) (HeadsBackfillReport, error) {
	var report HeadsBackfillReport
	if batch <= 0 {
		return report, fmt.Errorf("backfill chat update heads: batch must be positive, got %d", batch)
	}
	after := ""
	for {
		chats, err := s.log.ChatsWithIncompleteHeads(ctx, after, batch)
		if err != nil {
			return report, fmt.Errorf("backfill chat update heads: list chats: %w", err)
		}
		if len(chats) == 0 {
			return report, nil
		}
		for _, chatID := range chats {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			did, err := s.log.BackfillChatUpdateHeads(ctx, chatID)
			switch {
			case err != nil:
				report.Failed++
				logging.WarnContext(ctx, "backfilling a chat's snapshot heads failed", "chatID", chatID, "error", err)
			case did:
				report.Backfilled++
			}
			if pause > 0 {
				select {
				case <-ctx.Done():
					return report, ctx.Err()
				case <-time.After(pause):
				}
			}
		}
		after = chats[len(chats)-1]
	}
}
