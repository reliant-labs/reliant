// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The attachment rows. Every area that saves, converts or shows a message's
// attachments (threads, messageconv, the message and chat handlers, the
// media tools) names these in its store role, so they ride with the by-id
// reads rather than in a role of their own. They check no owner: each caller
// holds a message or chat it already authorized, and the owner-scoped read is
// store.GetAttachmentForUserInOrg.

// CreateAttachment stores a new attachment (store.InsertAttachment).
func (r Reads) CreateAttachment(ctx context.Context, attachment *core.Attachment) error {
	if r.fileAttachments == nil {
		return ErrNoDatabase
	}
	return r.fileAttachments.InsertAttachment(ctx, attachment)
}

// GetAttachment reads an attachment, or (nil, nil) when there is none.
func (r Reads) GetAttachment(ctx context.Context, id string) (*core.Attachment, error) {
	if r.fileAttachments == nil {
		return nil, ErrNoDatabase
	}
	return r.fileAttachments.GetAttachment(ctx, id)
}

// GetAttachmentsForChat reads those of ids a message of chatID may hold, by id
// (store.GetAttachmentsForChat).
func (r Reads) GetAttachmentsForChat(ctx context.Context, chatID string, ids []string) (map[string]*core.Attachment, error) {
	if r.fileAttachments == nil {
		return nil, ErrNoDatabase
	}
	return r.fileAttachments.GetAttachmentsForChat(ctx, chatID, ids)
}

// ChatRunNamesEndUser reports whether a run in chatID was started for an end
// user (store.ChatRunNamesEndUser): chatattach.Stamp asks it.
func (r Reads) ChatRunNamesEndUser(ctx context.Context, chatID string) (bool, error) {
	if r.engineRuns == nil {
		return false, ErrNoDatabase
	}
	return r.engineRuns.ChatRunNamesEndUser(ctx, chatID)
}

// GetAttachmentsByIDs reads the attachments among ids that exist.
func (r Reads) GetAttachmentsByIDs(ctx context.Context, ids []string) ([]*core.Attachment, error) {
	if r.fileAttachments == nil {
		return nil, ErrNoDatabase
	}
	return r.fileAttachments.GetAttachmentsByIDs(ctx, ids)
}
