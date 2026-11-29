package tools

import (
	"context"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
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
// (attachments.org_id): the chat's org, once ownerID is verified a live
// member of it now. That is all the stamp means, the same as an upload's
// (handlers/attachment.uploadOrg): the owner was a member of the org when the
// attachment was stored. A chat's org is fixed at its creation and the chat
// outlives its owner's membership (a video job can finish after the owner was
// removed), so the chat row alone is never trusted.
//
// It fails closed to nil: a chat in no org, an owner who is not a member, a
// deployment with no orgs, a membership that cannot be checked (an outage, or
// a context authz was never wired on) and a credential bound to another org
// all stamp none, and an org-scoped read (store.GetAttachmentForUserInOrg)
// never takes such an attachment. Membership is the one every activity's
// context carries (authz.WithMembership, workersetup), else the process's.
func AttachmentOrg(ctx context.Context, ownerID string, chat *db.Chat) *string {
	if chat == nil || chat.OrgID == nil || *chat.OrgID == "" {
		return nil
	}
	org := *chat.OrgID
	if err := authz.OrgMemberDenial(ctx, ownerID, org); err != nil {
		logging.InfoContext(ctx, "[attachment] the owner is not verified a member of the chat's org; storing the attachment with no org",
			"user_id", ownerID, "org_id", org, "chat_id", chat.ID, "reason", err)
		return nil
	}
	return &org
}
