// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/pdfutil"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// ReadAttachmentToolName is the registered name for the read_attachment tool.
const ReadAttachmentToolName = ToolReadAttachment

// ReadAttachmentParams identifies the attachment to read and, for PDFs, the
// page range to return.
type ReadAttachmentParams struct {
	AttachmentID string `json:"attachment_id" jsonschema:"required,description=The id of the attachment to read (shown in the attachment reference in the conversation)."`
	Pages        string `json:"pages,omitempty" jsonschema:"description=PDF attachments only. Page range to read (e.g. '1-5'\\, '3'\\, '10-20'). Maximum 20 pages per request. Required for PDFs larger than 10 pages; ignored for non-PDF attachments."`
}

const readAttachmentDescription = `Read the contents of a file the user attached to the conversation.

WHEN TO USE:
- When the conversation references an attachment (by id) whose contents you have not yet seen.
- Specifically for PDF attachments: their pages are read on demand through this tool.

HOW TO USE:
- Provide the attachment_id from the attachment reference.
- For PDFs: use the pages parameter to read a page range (e.g. "1-5"). PDFs larger than 10 pages require a page range; max 20 pages per request.

NOTES:
- PDF pages are returned as a native document block the model can read directly (text and layout).
- Image and text attachments are already provided inline in the conversation and do not need this tool.`

// ReadAttachmentTool reads attachment bytes straight from the database and, for
// PDFs, paginates them with pdfutil. It is a server-run tool because it needs
// database access; the bytes never touch the daemon filesystem.
type ReadAttachmentTool struct {
	repo readAttachmentStore
}

// NewReadAttachmentTool creates the read_attachment tool.
func NewReadAttachmentTool(repo readAttachmentStore) Tool {
	return NewToolWrapper(&ReadAttachmentTool{repo: repo})
}

func (t *ReadAttachmentTool) Name() string {
	return ReadAttachmentToolName
}

func (t *ReadAttachmentTool) Description() string {
	return readAttachmentDescription
}

func (t *ReadAttachmentTool) IsReadOnly() bool {
	return true
}

func (t *ReadAttachmentTool) RequiresPermission(params ReadAttachmentParams) (bool, error) {
	return false, nil
}

// Execute reads the attachment and returns its contents. For PDFs it paginates
// exactly like the view tool: a page range yields a document block; a large PDF
// with no range yields a text prompt asking for one; a small PDF is returned whole.
func (t *ReadAttachmentTool) Execute(rctx *rctx.ToolContext, params ReadAttachmentParams) (ToolResponse, error) {
	if t.repo == nil {
		return NewTextErrorResponse("attachment access is unavailable in this context"), nil
	}
	if params.AttachmentID == "" {
		return NewTextErrorResponse("attachment_id is required"), nil
	}

	att, denied := t.readableAttachment(rctx, params.AttachmentID)
	if denied != nil {
		return *denied, nil
	}
	if len(att.Content) == 0 {
		return NewTextErrorResponse(fmt.Sprintf("Attachment %s has no stored content", params.AttachmentID)), nil
	}

	if strings.ToLower(filepath.Ext(att.Filename)) == ".pdf" {
		return t.readPDF(att, params.Pages)
	}

	// Non-PDF: return the raw content as text. Text attachments are already
	// inlined in the conversation, so this is a best-effort fallback.
	return NewTextResponse(fmt.Sprintf("Contents of %s:\n```\n%s\n```", att.Filename, string(att.Content))), nil
}

// readableAttachment loads attachmentID if the calling chat may read it, or
// returns the response that says it cannot. The id is model input — from the
// user, a fetched page or another tool's output — so knowing one confers
// nothing: the attachment must be the chat owner's, and one stamped with an
// org (attachments.org_id) must be stamped with the chat's. A row stamped
// with none (every attachment stored before rows recorded an org) is the
// owner's alone. One that is not readable answers exactly as one that does
// not exist, so the tool cannot probe for other users' ids. With no chat to
// act for it reads nothing.
func (t *ReadAttachmentTool) readableAttachment(tc *rctx.ToolContext, attachmentID string) (*db.Attachment, *ToolResponse) {
	deny := func(text string) (*db.Attachment, *ToolResponse) {
		resp := NewTextErrorResponse(text)
		return nil, &resp
	}
	if tc.ChatID == "" {
		return deny("attachment access is unavailable in this context")
	}
	chat, err := t.repo.GetChat(tc.Context, tc.ChatID)
	if err != nil || chat == nil {
		return deny("attachment access is unavailable in this context: the calling chat could not be read")
	}
	att, err := t.repo.GetAttachment(tc.Context, attachmentID)
	if err != nil {
		return deny(fmt.Sprintf("Failed to load attachment %s: %v", attachmentID, err))
	}
	if att == nil || !attachmentReadableIn(tc.Context, chat, att) {
		return deny(fmt.Sprintf("Attachment %s not found", attachmentID))
	}
	return att, nil
}

// attachmentReadableIn reports whether chat may read att: an attachment
// stamped with an org is read only in a chat of that org, and the rest is
// authz's to decide: the chat's owner owns it (CanAccessPersonal) and may
// still see a row of its org, or of none (CanReadOwn).
func attachmentReadableIn(ctx context.Context, chat *db.Chat, att *db.Attachment) bool {
	if att.OrgID != nil && (chat.OrgID == nil || *chat.OrgID != *att.OrgID) {
		return false
	}
	return authz.CanAccessPersonal(ctx, chat.UserID, att.UserID) && authz.CanReadOwn(ctx, chat.UserID, att.OrgID)
}

func (t *ReadAttachmentTool) readPDF(att *db.Attachment, pages string) (ToolResponse, error) {
	if pages != "" {
		out, err := pdfutil.ExtractPages(att.Content, pages)
		if err != nil {
			return NewTextErrorResponse(fmt.Sprintf("Failed to read pages %q of %s: %v", pages, att.Filename, err)), nil
		}
		return NewImageResponse(
			fmt.Sprintf("PDF attachment: %s (pages %s)", att.Filename, pages),
			[]message.BinaryContent{{
				Path:     att.Filename,
				MIMEType: "application/pdf",
				Data:     out,
			}},
		), nil
	}

	pageCount, err := pdfutil.PageCount(att.Content)
	if err != nil {
		return NewTextErrorResponse(fmt.Sprintf("Failed to read PDF attachment %s: %v", att.Filename, err)), nil
	}

	if pageCount > PDFAutoInlinePageLimit {
		return NewTextResponse(fmt.Sprintf(
			"PDF attachment: %s has %d pages. Call read_attachment again with the pages parameter to read a range "+
				"(e.g. pages=%q). Maximum %d pages per request.",
			att.Filename, pageCount, fmt.Sprintf("1-%d", PDFAutoInlinePageLimit), pdfutil.MaxPagesPerRequest,
		)), nil
	}

	// Small PDF — return the whole document.
	return NewImageResponse(
		fmt.Sprintf("PDF attachment: %s (%d pages)", att.Filename, pageCount),
		[]message.BinaryContent{{
			Path:     att.Filename,
			MIMEType: "application/pdf",
			Data:     att.Content,
		}},
	), nil
}
