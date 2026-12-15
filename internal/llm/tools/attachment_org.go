package tools

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
)

// chatGetter reads a chat by id; every attachment-writing tool's store is one.
type chatGetter interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// chatOrgID is the org stamped on an attachment ownerID makes in chatID
// (AttachmentOrg), or nil when there is no chat or it cannot be read.
func chatOrgID(ctx context.Context, chats chatGetter, chatID, ownerID string) *string {
	if chatID == "" {
		return nil
	}
	chat, err := chats.GetChat(ctx, chatID)
	if err != nil {
		return nil
	}
	return AttachmentOrg(ctx, ownerID, chat)
}

// AttachmentOrg is the org stamped on an attachment ownerID makes in chat
// (attachments.org_id): chatattach.Org, whose rule (the chat's org, once the
// owner is verified a live member of it now; nil otherwise) lives beside the
// org-scoped read that relies on it.
func AttachmentOrg(ctx context.Context, ownerID string, chat *db.Chat) *string {
	return chatattach.Org(ctx, ownerID, chat)
}
