// Copyright (c) 2025 Reliant Labs
//
// Temporal workflow/activity code. The exported functions are registered with
// the Temporal SDK by name and invoked by the runtime, not through a Go
// interface a caller could substitute. Determinism constraints, not an
// interface, define this boundary.
//
//forge:exclude-contract: pure conversion between db messages and model messages
package messageconv

import (
	"context"
	"fmt"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	attachutil "github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// ProtoMessageRoleToModelRole converts a proto MessageRole to a model MessageRole.
func ProtoMessageRoleToModelRole(role reliantv1.MessageRole) message.MessageRole {
	name := strings.TrimPrefix(role.String(), "MESSAGE_ROLE_")
	if name == "" {
		return message.User
	}
	return message.MessageRole(strings.ToLower(name))
}

// DbMessageToMessage converts a DB message to a message.Message, loading the
// message's content blocks and context window on demand.
//
// Converting a whole thread this way is one round trip per message per lookup.
// Prefer DbMessagesToMessages, which fetches both in bulk.
func DbMessageToMessage(ctx context.Context, dbMsg *db.Message, repo Store) (message.Message, error) {
	blocks, err := repo.ListContentBlocks(ctx, dbMsg.ID)
	if err != nil {
		return message.Message{}, fmt.Errorf("failed to load content blocks: %w", err)
	}

	cw, err := repo.GetContextWindow(ctx, dbMsg.ContextWindowID)
	if err != nil {
		return message.Message{}, fmt.Errorf("failed to get context window for message %s: %w", dbMsg.ID, err)
	}

	described, err := describeAttachments(ctx, blocks, repo)
	if err != nil {
		return message.Message{}, err
	}

	return buildMessage(ctx, dbMsg, blocks, cw, repo, described), nil
}

// DbMessagesToMessages converts a batch of DB messages, fetching content
// blocks, context windows and what describes the attachments in bulk rather
// than per message.
//
// The per-message path issues two queries for every message, so a long thread
// becomes hundreds of sequential round trips. That is slow, and it holds the
// caller's context open across all of them — which turns any mid-flight
// cancellation into a failure of the whole history load.
func DbMessagesToMessages(ctx context.Context, dbMessages []*db.Message, repo Store) ([]message.Message, error) {
	if len(dbMessages) == 0 {
		return []message.Message{}, nil
	}

	messageIDs := make([]string, 0, len(dbMessages))
	for _, dbMsg := range dbMessages {
		messageIDs = append(messageIDs, dbMsg.ID)
	}

	allBlocks, err := repo.ListContentBlocksForMessages(ctx, messageIDs)
	if err != nil {
		return nil, fmt.Errorf("failed to load content blocks: %w", err)
	}

	blocksByMessage := make(map[string][]*db.MessageContentBlock, len(dbMessages))
	for _, block := range allBlocks {
		blocksByMessage[block.MessageID] = append(blocksByMessage[block.MessageID], block)
	}

	described, err := describeAttachments(ctx, allBlocks, repo)
	if err != nil {
		return nil, err
	}

	// Context windows repeat heavily across a thread, so resolve each distinct
	// one once.
	windows := make(map[string]*db.ContextWindow)
	for _, dbMsg := range dbMessages {
		if _, seen := windows[dbMsg.ContextWindowID]; seen {
			continue
		}
		cw, err := repo.GetContextWindow(ctx, dbMsg.ContextWindowID)
		if err != nil {
			return nil, fmt.Errorf("failed to get context window for message %s: %w", dbMsg.ID, err)
		}
		windows[dbMsg.ContextWindowID] = cw
	}

	msgs := make([]message.Message, 0, len(dbMessages))
	for _, dbMsg := range dbMessages {
		msgs = append(msgs, buildMessage(ctx, dbMsg, blocksByMessage[dbMsg.ID], windows[dbMsg.ContextWindowID], repo, described))
	}
	return msgs, nil
}

// describeAttachments reads the attachments the IMAGE and DOCUMENT blocks
// name, by id and without their content, in one query. Most of a history's
// bytes can be in files a model is never sent (a video, a PDF it reads page by
// page), and they were all read again for every turn.
//
// An error fails the conversion, as one for the blocks themselves does, and
// the step is tried again: without the descriptions every attachment of the
// history would hang on this one read.
func describeAttachments(ctx context.Context, blocks []*db.MessageContentBlock, repo Store) (map[string]*db.Attachment, error) {
	var ids []string
	seen := map[string]bool{}
	for _, block := range blocks {
		if block.Content == nil || seen[*block.Content] ||
			(block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE &&
				block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT) {
			continue
		}
		seen[*block.Content] = true
		ids = append(ids, *block.Content)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	found, err := repo.GetAttachmentsByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("failed to load attachments: %w", err)
	}
	described := make(map[string]*db.Attachment, len(found))
	for _, att := range found {
		described[att.ID] = att
	}
	return described, nil
}

// describedAttachment answers a block's read with what describeAttachments
// found.
type describedAttachment struct{ att *db.Attachment }

func (d describedAttachment) GetAttachment(context.Context, string) (*db.Attachment, error) {
	return d.att, nil
}

// readerFor is what converting block reads its attachment from: the
// description when no byte of it reaches the model, else repo. A described
// attachment only ever saves a read, so one not in described (it does not
// exist) is read, and fails, as it always was.
func readerFor(role message.MessageRole, block *db.MessageContentBlock, repo AttachmentReader, described map[string]*db.Attachment) AttachmentReader {
	if block.Content == nil {
		return repo
	}
	att := described[*block.Content]
	if att == nil {
		return repo
	}
	// A document is a pointer to read_attachment, except in a tool's result,
	// which carries the pages (foldToolResultMedia).
	pointer := block.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT && role != message.Tool
	if pointer || userOnlyMedia(att.MimeType, att.AttachmentType) {
		return describedAttachment{att}
	}
	return repo
}

// buildMessage assembles a message.Message from already-loaded rows. described
// holds the attachments describeAttachments found; without it each one is read
// whole.
func buildMessage(ctx context.Context, dbMsg *db.Message, blocks []*db.MessageContentBlock, cw *db.ContextWindow, repo AttachmentReader, described map[string]*db.Attachment) message.Message {
	role := ProtoMessageRoleToModelRole(dbMsg.Role)
	parts := make([]message.ContentPart, 0, len(blocks))
	for _, block := range blocks {
		repo := readerFor(role, block, repo, described)
		if role == message.Tool && foldToolResultMedia(ctx, dbMsg.ChatID, block, parts, repo) {
			continue
		}
		if role == message.User && block.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE {
			parts = append(parts, userMediaParts(ctx, dbMsg.ChatID, block, repo)...)
			continue
		}
		if part := ContentBlockToPart(ctx, dbMsg.ChatID, block, repo); part != nil {
			parts = append(parts, part)
		}
	}

	// Get context_sequence from context_window for API compatibility
	var contextSequence int64
	if cw != nil {
		contextSequence = int64(cw.Sequence)
	}

	msg := message.Message{
		ID:              dbMsg.ID,
		Role:            role,
		Ordinal:         dbMsg.Ordinal,
		Thread:          dbMsg.ThreadID, // Direct access
		ContextSequence: contextSequence,
		Parts:           parts,
		Hidden:          dbMsg.DisplayStyle != nil && *dbMsg.DisplayStyle == reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN,
	}

	// Copy token count for context estimation, and the model it was counted
	// for: a count is only meaningful against that model's window.
	if dbMsg.TokenCount != nil {
		msg.TokenCount = int64(*dbMsg.TokenCount)
	}
	if dbMsg.Model != nil {
		msg.Model = models.ModelID(*dbMsg.Model)
	}
	if dbMsg.ProviderAccountID != nil {
		msg.ProviderAccountID = *dbMsg.ProviderAccountID
	}

	return msg
}

// userMediaParts is what the model gets for an IMAGE block of a user's message.
//
// The vision payload lets the model see an upload, but its bytes do not carry
// the stored ID. Give it the reference alongside the preview so it can save the
// original without recreating it.
//
// Media no model is sent (userOnlyMedia) leaves a line in its place: a person
// attached it to be worked with, so unlike a tool's it must not vanish.
func userMediaParts(ctx context.Context, chatID string, block *db.MessageContentBlock, repo AttachmentReader) []message.ContentPart {
	attachment := loadImageBlock(ctx, chatID, block, repo)
	if attachment == nil {
		return nil
	}
	if userOnlyMedia(attachment.MimeType, attachment.Type) {
		return []message.ContentPart{message.TextContent{Text: userOnlyMediaReference(*block.Content, attachment)}}
	}
	image := message.BinaryContent{MIMEType: attachment.MimeType, Data: attachment.Content}
	if strings.HasPrefix(image.MIMEType, "image/") && len(image.Data) > 0 {
		return []message.ContentPart{message.TextContent{Text: userImageReference(*block.Content, image.MIMEType)}, image}
	}
	return []message.ContentPart{image}
}

// userOnlyMediaReference is the text a user's attached video replays with, or
// a picture a tool had shown them (attachment.TypeDisplay): the model never
// gets its bytes, so the line says so and how to get at the file.
func userOnlyMediaReference(attachmentID string, attachment *message.Attachment) string {
	kind, cannot := "video", "watch"
	if attachutil.AttachmentType(attachment.Type).IsDisplay() {
		kind, cannot = "image", "see"
	}
	return fmt.Sprintf(
		"[Attached %s: %s (attachment_id=%s, %s). You cannot %s it here. To work with the file, copy it into the workspace "+
			"with save_attachment and this attachment_id (load_tool it first if you were not handed it).]",
		kind, attachment.FileName, attachmentID, attachment.MimeType, cannot)
}

// userImageReference is the text a user's attached image replays with.
//
// It names the stored type because a model that only SEES the image cannot
// tell a PNG from a JPEG, and picks the file extension from that guess. And it
// says a sub-agent cannot see the image, because the usual failure is not this
// agent's save but a delegated one: the agent that is told to "use the image
// the user sent" starts with only its prompt, so the id has to travel in it.
func userImageReference(attachmentID, mimeType string) string {
	return fmt.Sprintf(
		"[Attached image (attachment_id=%s, %s). To copy the original file into the workspace, use save_attachment "+
			"with this attachment_id and a file extension that matches %s (load_tool it first if you were not handed it). A sub-agent cannot see this image: "+
			"to delegate work on it, pass the attachment_id in the sub-agent's prompt, or save the file first and pass its path.]",
		attachmentID, mimeType, mimeType)
}

// foldToolResultMedia attaches an IMAGE or DOCUMENT block of a tool message to
// the tool result before it, reporting whether the block was consumed.
//
// A tool's image or PDF is persisted as an attachment row plus a sibling block
// right after its tool_result block (threads.buildToolContentBlocks). Every
// driver encodes tool media from ToolResult.BinaryParts — inside the
// tool_result where the provider accepts it, as a follow-up user turn where it
// does not — and none reads a bare BinaryContent part on a tool message. So
// left as a sibling part the bytes loaded and then went nowhere: the model got
// the tool's text ("Image file: … (image/png, 241.0KB)") and never the image.
//
// A DOCUMENT here carries its bytes, unlike a user's attached document, which
// replays as a read_attachment pointer: the tool already chose the pages to
// show (view and read_attachment cap a request at 20), so the result is what
// the model asked to read.
//
// Only a block that follows a tool result is consumed. One with no result
// before it is left to ContentBlockToPart, as any other message's block is.
// A block whose attachment cannot be loaded is not dropped silently: the
// result gains a note naming the attachment, so the model knows media is
// missing and can ask for it again. Generated video and a presented image
// (attachment.TypeDisplay) are consumed without a note: they are for the
// user, never the model, and the result's text names them.
func foldToolResultMedia(ctx context.Context, chatID string, block *db.MessageContentBlock, parts []message.ContentPart, repo AttachmentReader) bool {
	if block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE &&
		block.BlockType != reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT {
		return false
	}
	if block.Content == nil {
		return true
	}
	last := len(parts) - 1
	if last < 0 {
		return false
	}
	result, ok := parts[last].(message.ToolResult)
	if !ok {
		return false
	}
	attachment, err := LoadAttachment(ctx, chatID, *block.Content, repo)
	if err != nil {
		logging.ErrorContext(ctx, "Failed to load tool result attachment for LLM context",
			"attachment_id", *block.Content, "chat_id", chatID, "error", err)
		result.Content += fmt.Sprintf("\n\n[Attachment %s of this result could not be loaded and is not shown; run the tool again to see it.]", *block.Content)
		parts[last] = result
		return true
	}
	// Generated video and presented images are for the user, never the
	// model (see ContentBlockToPart). The result's text already tells the
	// model what the user was shown.
	if userOnlyMedia(attachment.MimeType, attachment.Type) {
		return true
	}
	result.BinaryParts = append(result.BinaryParts, message.BinaryContent{
		Path:     attachment.FileName,
		MIMEType: attachment.MimeType,
		Data:     attachment.Content,
	})
	parts[last] = result
	return true
}

// ContentBlockToPart converts a content block to a message part.
func ContentBlockToPart(ctx context.Context, chatID string, block *db.MessageContentBlock, repo AttachmentReader) message.ContentPart {
	switch block.BlockType {
	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT:
		if block.Content != nil {
			// Phase rides along so the Responses drivers can resend it when
			// this block is replayed as assistant history. Nil column stays
			// empty — see responseswire.AssistantHistoryItem.
			phase := ""
			if block.Phase != nil {
				phase = *block.Phase
			}
			return message.TextContent{Text: *block.Content, Phase: phase}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE:
		// Generated video is for the user, never the model: no chat model
		// we route accepts it, and the bytes would bloat every replay.
		// A presented image is the same: it was shown to a person.
		attachment := loadImageBlock(ctx, chatID, block, repo)
		if attachment == nil || userOnlyMedia(attachment.MimeType, attachment.Type) {
			return nil
		}
		return message.BinaryContent{
			MIMEType: attachment.MimeType,
			Data:     attachment.Content,
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT:
		// Documents (PDFs) are NOT injected whole — that would flood the context
		// window. Instead we surface a reference the model can read on demand,
		// paginated, via the read_attachment tool.
		if block.Content != nil {
			attachmentID := *block.Content
			attachment, err := LoadAttachment(ctx, chatID, attachmentID, repo)
			if err != nil {
				logging.ErrorContext(ctx, "Failed to load document attachment for LLM context",
					"attachment_id", attachmentID,
					"chat_id", chatID,
					"error", err)
				return nil
			}
			return message.TextContent{
				Text: fmt.Sprintf(
					"[Attached document: %s (attachment_id=%s). Use the read_attachment tool with this "+
						"attachment_id to read it. For PDFs, pass a pages range (e.g. pages=\"1-5\"). "+
						"To copy the file into the workspace, use save_attachment with this attachment_id. Load either tool with load_tool first if you were not handed it.]",
					attachment.FileName, attachmentID),
			}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE:
		// File reference: read file content and return as text
		if block.Content != nil {
			attachmentID := *block.Content
			fileContent, filename, err := LoadFileReference(ctx, chatID, attachmentID, repo)
			if err != nil {
				logging.ErrorContext(ctx, "Failed to load file reference for LLM context",
					"attachment_id", attachmentID,
					"chat_id", chatID,
					"error", err)
				// Return error message as text so the LLM knows the file couldn't be read
				return message.TextContent{
					Text: fmt.Sprintf("[Error: Could not read file '%s': %v]", attachmentID, err),
				}
			}
			// Format as text with filename header for context
			return message.TextContent{
				Text: fmt.Sprintf("Contents of %s:\n```\n%s\n```", filename, fileContent),
			}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL:
		if block.ToolCallID != nil && block.ToolName != nil {
			input := ""
			if block.ToolInput != nil {
				input = *block.ToolInput
			}
			thoughtSig := ""
			if block.ThoughtSignature != nil {
				thoughtSig = *block.ThoughtSignature
			}
			return message.ToolCall{
				ID:               *block.ToolCallID,
				Name:             *block.ToolName,
				Input:            input,
				ThoughtSignature: thoughtSig,
			}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT:
		if block.ToolCallID != nil && block.Content != nil {
			isError := false
			if block.IsError != nil {
				isError = *block.IsError
			}
			return message.ToolResult{
				ToolCallID: *block.ToolCallID,
				Content:    *block.Content,
				IsError:    isError,
			}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_THINKING:
		if block.Content != nil {
			signature := ""
			if block.ThoughtSignature != nil {
				signature = *block.ThoughtSignature
			}
			return message.ReasoningContent{
				Thinking:  *block.Content,
				Signature: signature,
			}
		}

	case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_REDACTED_THINKING:
		// The sealed payload lives in Content. It is not readable text and
		// never becomes ReasoningContent — see RedactedReasoningContent.
		if block.Content != nil && *block.Content != "" {
			return message.RedactedReasoningContent{Data: *block.Content}
		}
	}
	return nil
}

// loadImageBlock loads the attachment an IMAGE block names, or nil when it
// names none or it cannot be loaded.
func loadImageBlock(ctx context.Context, chatID string, block *db.MessageContentBlock, repo AttachmentReader) *message.Attachment {
	if block.Content == nil {
		return nil
	}
	attachment, err := LoadAttachment(ctx, chatID, *block.Content, repo)
	if err != nil {
		logging.ErrorContext(ctx, "Failed to load attachment for LLM context",
			"attachment_id", *block.Content,
			"chat_id", chatID,
			"error", err)
		return nil
	}
	return attachment
}

// LoadAttachment loads an attachment from the database.
func LoadAttachment(ctx context.Context, chatID string, attachmentID string, repo AttachmentReader) (*message.Attachment, error) {
	att, err := repo.GetAttachment(ctx, attachmentID)
	if err != nil {
		return nil, fmt.Errorf("failed to get attachment: %w", err)
	}
	if att == nil {
		return nil, fmt.Errorf("attachment not found: %s", attachmentID)
	}

	return &message.Attachment{
		FileName: att.Filename,
		MimeType: att.MimeType,
		Content:  att.Content,
		Type:     att.AttachmentType,
	}, nil
}

// userOnlyMedia reports whether an attachment is shown to the user and never
// replayed to a model: a video (by MIME, which predates its type, or by type,
// since an upload's MIME is what its client claimed), or an image a tool
// presented to the user (attachment.TypeDisplay). A presented image may be far
// larger than a model accepts, and replaying it would charge its tokens on
// every later turn for a picture the model never asked to see.
func userOnlyMedia(mimeType, attachmentType string) bool {
	attType := attachutil.AttachmentType(attachmentType)
	return strings.HasPrefix(mimeType, "video/") || attType.IsVideo() || attType.IsDisplay()
}

// LoadFileReference loads a file reference and returns its text content, from
// the bytes the database captured when it was attached.
//
// A record with no stored content (one that predates content capture) is not
// read from att.FilePath: that path was the user's, named in the request that
// made the record, and this runs on a server, which holds none of the user's
// files and must touch no file a request names. It is reported unreadable,
// which the caller turns into a note to the model.
func LoadFileReference(ctx context.Context, chatID string, attachmentID string, repo AttachmentReader) (content string, filename string, err error) {
	att, err := repo.GetAttachment(ctx, attachmentID)
	if err != nil {
		return "", "", fmt.Errorf("failed to get attachment: %w", err)
	}
	if att == nil {
		return "", "", fmt.Errorf("attachment not found: %s", attachmentID)
	}
	if len(att.Content) == 0 {
		logging.WarnContext(ctx, "File reference has no stored content; it is not read from its path",
			"attachment_id", attachmentID, "chat_id", chatID)
		return "", att.Filename, fmt.Errorf("file reference %s has no stored content: attach the file again", att.Filename)
	}
	data := att.Content

	extracted, err := attachutil.ExtractTextFromFile(att.Filename, data)
	if err != nil {
		return "", att.Filename, err
	}

	return extracted, att.Filename, nil
}
