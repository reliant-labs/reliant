// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/chatwrite"
	"github.com/reliant-labs/reliant/internal/store"
)

// chatWrites is the chat writes over r, wired as rowreads.ChatWritesOf wires
// them in production (internal/rowreads imports this package, so its tests
// here build the service themselves).
func chatWrites(r *Repo) chatwrite.Service {
	s, err := chatwrite.New(chatwrite.Deps{
		Tx:          r,
		Chats:       store.NewChatExtStore(r.ORM()),
		Views:       store.NewChatsWithActivityExtStore(r.ORM()),
		Worktrees:   store.NewWorktreeExtStore(r.ORM()),
		Orgs:        store.NewTriggerOwnerExtStore(r.ORM()),
		Activity:    ChatActivity(r),
		UserUpdates: r,
		Refetch:     r.UpdateWriter(),
	})
	if err != nil {
		panic(err)
	}
	return s
}
