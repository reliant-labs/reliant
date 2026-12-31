// Copyright (c) 2025 Reliant Labs
package authz

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// An attachment belongs to the end user its run acts for. It records that end
// user when the run stores it (attachments.end_user_id, chatattach.Stamp), and
// this file is where it is compared with the chat that asks for it. A run of a
// chat with no end user has none, and a file of none is not an end user's.
//
// Both marks outlive the end user. Deleting one changes neither the chat's
// end_user_id nor the file's, so that end user's chats, and branches of them,
// go on taking the files by id, and no other chat ever does: the id is never
// used again. A chat that no longer names them takes none of their files.

type personAttachesKey struct{}

// WithPersonAttaching returns ctx saying that the ids of the read made with it
// are ones a person attached to a message by hand, not ones a run named. Put
// it on that one read (store.GetAttachmentsForChat), never on a context a run
// goes on with.
func WithPersonAttaching(ctx context.Context) context.Context {
	return context.WithValue(ctx, personAttachesKey{}, true)
}

// PersonAttaches reports whether ctx was made by WithPersonAttaching.
func PersonAttaches(ctx context.Context) bool {
	person, _ := ctx.Value(personAttachesKey{}).(bool)
	return person
}

type runEndUserKey struct{}

// WithRunEndUser returns ctx saying whom the run making this call was started
// for: an end user, or "" for none. The worker puts it on every activity's
// context from the run's recorded start (RuntimeContext.Attribution), so it
// holds though the end user is deleted while the call works. A context without
// it says nothing either way. It binds no credential (WithEndUser does): it is
// what chatattach.Stamp checks the chat against.
func WithRunEndUser(ctx context.Context, endUserID string) context.Context {
	return context.WithValue(ctx, runEndUserKey{}, endUserID)
}

// RunEndUser is what WithRunEndUser put on ctx, and whether it put anything.
func RunEndUser(ctx context.Context) (endUserID string, known bool) {
	endUserID, known = ctx.Value(runEndUserKey{}).(string)
	return endUserID, known
}

// SameEndUser reports whether chat's runs act for the end user att was made
// for, or neither names one. A nil chat or attachment never does.
func SameEndUser[C chatRecord](chat C, att *core.Attachment) bool {
	return chat != nil && att != nil && ChatEndUser(chat) == orgOf(att.EndUserID)
}

// OwnAttachment reports whether att is one chat takes from anywhere: its
// owner's own (CanAccessPersonal), made for the end user its runs act for
// (SameEndUser), stamped with no org or with the chat's, and in an org they
// may still see (CanReadOwn).
//
// A chat may also go on using what its own stored messages already hold
// (HeldAttachment). Nothing else: an attachment id is not a capability, and
// who may view a chat says nothing about whose its files are.
func OwnAttachment[C chatRecord](ctx context.Context, chat C, att *core.Attachment) bool {
	if !SameEndUser(chat, att) {
		return false
	}
	userID, _ := chatOwner(chat)
	var chatOrg *string
	switch c := any(chat).(type) {
	case *core.Chat:
		chatOrg = c.OrgID
	case *core.ChatRow:
		chatOrg = c.OrgID
	}
	if att.OrgID != nil && orgOf(att.OrgID) != orgOf(chatOrg) {
		return false
	}
	return CanAccessPersonal(ctx, userID, att.UserID) && CanReadOwn(ctx, userID, att.OrgID)
}

// HeldAttachment reports whether chat may take att on the strength of its own
// history holding it: a file OwnAttachment does not settle, one stamped with
// another org or with no owner. Never another user's, and never one made for
// an end user chat's runs do not act for.
func HeldAttachment[C chatRecord](chat C, att *core.Attachment) bool {
	if chat == nil || att == nil {
		return false
	}
	userID, endUser := chatOwner(chat)
	if att.UserID != "" && att.UserID != userID {
		return false
	}
	return att.EndUserID == nil || *att.EndUserID == endUser
}
