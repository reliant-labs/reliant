package connections

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Owners is what a use's owner is read from: the thread, chat or trigger it
// belongs to, over the generated stores. It checks no owner itself: the
// resolver reads the row to learn who the owner is.
type Owners struct {
	store.ThreadExtStore
	store.ChatsWithActivityExtStore
	store.TriggerExtStore
	// Events reads the event that launched a chat, for the repository its
	// activation is bound to (Resolver.ActivationRepositoryOf).
	Events store.TriggerEventExtStore
}

// NewOwners returns the owner reads over db.
func NewOwners(db orm.Context) Owners {
	return Owners{
		ThreadExtStore:            store.NewThreadExtStore(db),
		ChatsWithActivityExtStore: store.NewChatsWithActivityExtStore(db),
		TriggerExtStore:           store.NewTriggerExtStore(db),
		Events:                    store.NewTriggerEventExtStore(db),
	}
}

// GetTriggerEventByChatID reads the event that launched chatID (launchEvents);
// core.ErrTriggerEventNotFound when none did, or when Owners has no event
// reads.
func (o Owners) GetTriggerEventByChatID(ctx context.Context, chatID string) (*core.TriggerEvent, error) {
	if o.Events == nil {
		return nil, core.ErrTriggerEventNotFound
	}
	return o.Events.GetTriggerEventByChatID(ctx, chatID)
}

var (
	_ runOwners    = Owners{}
	_ launchEvents = Owners{}
)
