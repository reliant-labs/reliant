package authz

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// OwnAttachment reports whether att is one a chat of chatUserID, in chatOrgID
// (nil: none), takes from anywhere: that user's own (CanAccessPersonal),
// stamped with no org or with the chat's, and in an org they may still see
// (CanReadOwn). A nil attachment never is.
//
// A chat may also go on using what its own stored messages already hold,
// unless it is another user's (store.GetAttachmentsForChat). Nothing else: an
// attachment id is not a capability, and who may view a chat says nothing
// about whose its files are.
func OwnAttachment(ctx context.Context, chatUserID string, chatOrgID *string, att *core.Attachment) bool {
	if att == nil {
		return false
	}
	if att.OrgID != nil && orgOf(att.OrgID) != orgOf(chatOrgID) {
		return false
	}
	return CanAccessPersonal(ctx, chatUserID, att.UserID) && CanReadOwn(ctx, chatUserID, att.OrgID)
}
