// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// MessageAuthor is the human a message is from, defined in core.
type MessageAuthor = core.MessageAuthor

// WithMessageAuthor returns ctx carrying author (core.WithMessageAuthor).
func WithMessageAuthor(ctx context.Context, author MessageAuthor) context.Context {
	return core.WithMessageAuthor(ctx, author)
}

// WithoutMessageAuthor returns ctx carrying no author (core.WithoutMessageAuthor).
func WithoutMessageAuthor(ctx context.Context) context.Context {
	return core.WithoutMessageAuthor(ctx)
}

// MessageAuthorFrom reports the author ctx carries, if any.
func MessageAuthorFrom(ctx context.Context) (MessageAuthor, bool) {
	return core.MessageAuthorFrom(ctx)
}

// AuthorColumns is the author ctx carries as the nullable author columns
// (core.AuthorColumns).
func AuthorColumns(ctx context.Context) (userID, name *string) { return core.AuthorColumns(ctx) }

// OwnerVerifiedColumn is whether ctx carries the chat's owner, checked, as
// the nullable owner_verified column (core.OwnerVerifiedColumn).
func OwnerVerifiedColumn(ctx context.Context) *bool { return core.OwnerVerifiedColumn(ctx) }
