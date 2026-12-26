package store

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
)

// ErrInheritedHistoryRefused is a chat reading on through a parent link into
// a chat of another owner. A branch belongs to the owner of the chat it was
// taken from, so no branch meets it.
var ErrInheritedHistoryRefused = svcerr.PermissionDenied("the history this chat continues from belongs to another chat owner")

// RequireInheritable refuses what chatID would inherit from parentChatID
// unless both have one owner (authz.SameChatOwner). Within one chat it reads
// nothing.
func RequireInheritable(ctx context.Context, db orm.Context, chatID, parentChatID string) error {
	if chatID == parentChatID {
		return nil
	}
	chat, err := GetChatRow(ctx, db, chatID)
	if err != nil {
		return fmt.Errorf("read the owner of chat %s: %w", chatID, err)
	}
	parent, err := GetChatRow(ctx, db, parentChatID)
	if err != nil {
		return fmt.Errorf("read the owner of chat %s: %w", parentChatID, err)
	}
	if !authz.SameChatOwner(chat, parent) {
		return ErrInheritedHistoryRefused
	}
	return nil
}
