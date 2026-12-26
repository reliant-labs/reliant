// Copyright (c) 2025 Reliant Labs
package core

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// MessageAuthor is the person a human message saved or queued under a
// context is from (control-plane docs/design/chat-collaboration.md §6.1):
// messages.author_user_id / author_name, and the mailbox row's
// agent_messages.author_user_id / author_name, which the drain copies.
//
// It travels on the context for the reason MessageOrigin does: the send
// requests are public, and an author a client could set is an author a client
// could forge. Only the send path, after authorizing the sender, puts one on.
type MessageAuthor struct {
	// UserID is the author when that is not the chat's owner; empty for the
	// owner, whose rows keep author_user_id NULL (NULL means the owner).
	UserID string
	// Name is the author's display name at send time, the name the model's
	// transcript renders (internal/authortag). Set for the owner too, so the
	// owner's turns are named once a second person writes. Never an email or
	// an id; empty records nothing.
	Name string
	// OwnerVerified: the send path checked that the chat's owner sent this
	// themselves, not a machine holding their credential
	// (messages.owner_verified).
	OwnerVerified bool
}

type messageAuthorKey struct{}

// WithMessageAuthor returns ctx carrying author: the user-role messages saved
// or queued under it that no agent sent are recorded as theirs. A zero author
// carries none, so it also takes away one an outer context carried
// (WithoutMessageAuthor).
func WithMessageAuthor(ctx context.Context, author MessageAuthor) context.Context {
	author.UserID = strings.TrimSpace(author.UserID)
	author.Name = strings.TrimSpace(author.Name)
	if _, carried := MessageAuthorFrom(ctx); !carried && author == (MessageAuthor{}) {
		return ctx
	}
	return context.WithValue(ctx, messageAuthorKey{}, author)
}

// WithoutMessageAuthor returns ctx carrying no author: for a user-role
// message a send writes that is not the sender's words (the transcript of
// the owner's voice call, saved ahead of the message), which must never be
// recorded as a member's.
func WithoutMessageAuthor(ctx context.Context) context.Context {
	return WithMessageAuthor(ctx, MessageAuthor{})
}

// MessageAuthorFrom reports the author ctx carries, if any.
func MessageAuthorFrom(ctx context.Context) (MessageAuthor, bool) {
	author, ok := ctx.Value(messageAuthorKey{}).(MessageAuthor)
	return author, ok && author != (MessageAuthor{})
}

// memberClientIDSpace scopes a chat member's client message ids
// (MemberMessageID).
var memberClientIDSpace = uuid.MustParse("6f1d2a3c-8b4e-4d5f-9a60-c01ab0a7e510")

// MemberMessageID is the id a chat member's message is stored under: derived
// from the author and the id their client chose, so two people in one chat
// never share an id space, a member who learns the owner's client id cannot
// take it, and a retry of the member's own send still finds its message
// (control-plane docs/design/chat-collaboration.md §6.3). The owner's ids are
// stored as sent. "" stays "".
func MemberMessageID(sender, clientID string) string {
	if clientID == "" {
		return ""
	}
	return uuid.NewSHA1(memberClientIDSpace, []byte(sender+"\x00"+clientID)).String()
}

// AuthorColumns is the author ctx carries as the nullable author_user_id and
// author_name columns: both nil when it carries none, or when the message is
// an agent's (MessageOrigin), which has no human author.
func AuthorColumns(ctx context.Context) (userID, name *string) {
	if _, agent := MessageOriginFrom(ctx); agent {
		return nil, nil
	}
	author, ok := MessageAuthorFrom(ctx)
	if !ok {
		return nil, nil
	}
	if author.UserID != "" {
		id := author.UserID
		userID = &id
	}
	if author.Name != "" {
		n := author.Name
		name = &n
	}
	return userID, name
}

// OwnerVerifiedColumn is whether the author ctx carries is the chat's owner,
// checked, as the nullable owner_verified column: nil when not, and for an
// agent's message.
func OwnerVerifiedColumn(ctx context.Context) *bool {
	if _, agent := MessageOriginFrom(ctx); agent {
		return nil
	}
	author, ok := MessageAuthorFrom(ctx)
	if !ok || !author.OwnerVerified || author.UserID != "" {
		return nil
	}
	verified := true
	return &verified
}
