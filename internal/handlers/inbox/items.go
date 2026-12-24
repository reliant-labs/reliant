package inbox

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// announcedItems is Items whose dismissals reach the person's other clients.
type announcedItems struct {
	Items
	updates chatupdates.UserRefetcher
}

// NewItems is the Inbox's items over db, a dismissal and its undo announced
// through pub once they have committed.
func NewItems(db orm.Context, pub core.UpdatePublisher) Items {
	return announcedItems{Items: store.NewInboxDismissalExtStore(db), updates: chatupdates.NewFromORM(db, db, pub)}
}

func (i announcedItems) DismissInboxItems(ctx context.Context, userID string, itemIDs []string, at time.Time) error {
	if err := i.Items.DismissInboxItems(ctx, userID, itemIDs, at); err != nil {
		return err
	}
	i.announce(ctx, userID, itemIDs)
	return nil
}

func (i announcedItems) RestoreInboxItems(ctx context.Context, userID string, itemIDs []string) error {
	if err := i.Items.RestoreInboxItems(ctx, userID, itemIDs); err != nil {
		return err
	}
	i.announce(ctx, userID, itemIDs)
	return nil
}

func (i announcedItems) announce(ctx context.Context, userID string, itemIDs []string) {
	if len(itemIDs) > 0 {
		chatupdates.AnnounceInbox(ctx, i.updates, userID, "dismissal", itemIDs[0])
	}
}
