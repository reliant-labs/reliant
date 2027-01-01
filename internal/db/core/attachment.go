package core

import (
	"fmt"
	"time"
)

// Attachment represents a file attachment.
//
// This lives in core so internal/store can return it without importing
// internal/db.
type Attachment struct {
	ID             string
	UserID         string
	Filename       string
	Size           int64
	MimeType       string
	FileHash       *string
	FilePath       string
	AttachmentType string // "image" or "file_reference"
	Content        []byte // File content bytes (nil for file_references)
	// OrgID is an organization the owner was a live member of when the
	// attachment was stored (attachments.org_id), or nil: none named or
	// verified, or stored before attachments recorded one. It does not say
	// which chat the attachment came from. An org-scoped read
	// (store.GetAttachmentForUserInOrg) never matches a nil one.
	OrgID *string
	// EndUserID is the Engine end user the run that made the file acted for
	// (attachments.end_user_id), or nil: none. It outlives the end user.
	EndUserID *string
	// MadeInChatID is the chat whose run made the file
	// (attachments.made_in_chat_id), or nil: none recorded. It outlives the
	// chat, and never decides whether a file is deleted.
	MadeInChatID *string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// UnavailableAttachmentNote stands in a message for an attachment its chat may
// not hold (store.GetAttachmentsForChat). It reads the same whether the id is
// missing or someone else's, so it says nothing about which.
func UnavailableAttachmentNote(attachmentID string) string {
	return fmt.Sprintf("[Attachment %s is not available in this chat and was not attached.]", attachmentID)
}
