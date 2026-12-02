package runstart

import "context"

type endUserKey struct{}

// WithEndUser returns ctx carrying the Reliant Engine end user (an
// engine_end_users.id) a new chat started under it is attributed to. It is
// the in-process channel from RunService.Start (Options.EndUserID) to the
// chat service's StartChat: never a request field, because StartChatRequest
// is public and only a caller that resolved the end user in its own org may
// attribute a chat to one. "" carries nothing.
func WithEndUser(ctx context.Context, endUserID string) context.Context {
	if endUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, endUserKey{}, endUserID)
}

// EndUserFrom is the end user WithEndUser put on ctx, if any.
func EndUserFrom(ctx context.Context) (string, bool) {
	id, _ := ctx.Value(endUserKey{}).(string)
	return id, id != ""
}
