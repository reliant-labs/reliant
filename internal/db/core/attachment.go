package core

import (
	"fmt"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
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
	AttachmentType string // an attachment.AttachmentType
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
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AttachmentBlockType is the content block a message shows an attachment of
// attachmentType in, and false for a type no message can hold. Every path that
// saves attachments on a message asks here, so none of them accepts a type
// another refuses.
//
// An IMAGE block only says "show this attachment": a video and a picture a tool
// presented (TypeDisplay) ride in one too. The clients tell them apart by MIME
// type, and neither is sent to a model as bytes (messageconv).
func AttachmentBlockType(attachmentType string) (reliantv1.ContentBlockType, bool) {
	switch attachment.AttachmentType(attachmentType) {
	case attachment.TypeImage, attachment.TypeVideo, attachment.TypeDisplay:
		return reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE, true
	case attachment.TypeDocument:
		return reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT, true
	case attachment.TypeFileReference:
		return reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE, true
	default:
		return reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_UNSPECIFIED, false
	}
}

// UnavailableAttachmentNote stands in a message for an attachment its chat may
// not hold (store.GetAttachmentsForChat). It reads the same whether the id is
// missing or someone else's, so it says nothing about which.
func UnavailableAttachmentNote(attachmentID string) string {
	return fmt.Sprintf("[Attachment %s is not available in this chat and was not attached.]", attachmentID)
}
