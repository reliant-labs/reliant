package inbox

import (
	"context"
	"errors"
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/notify"
)

// OpenItems is what userID's Inbox lists now, in every org and project, as
// their filters shape it, for telling them about it outside the app
// (internal/notify). ctx carries no credential of theirs, so what only a
// signed-in person is shown (an org's rejected keys, its secret requests, what
// the control plane lists as the caller) is not in it. An item whose org could
// not be read is left out until it can be.
func (s *Service) OpenItems(ctx context.Context, userID string) ([]notify.OpenItem, error) {
	if userID == "" {
		return nil, errors.New("open inbox items: no person")
	}
	read, err := s.sharedRead(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the inbox: %w", err)
	}
	items, err := s.dropDismissed(ctx, userID, dropSupersededByBroken(read.items()))
	if err != nil {
		return nil, fmt.Errorf("failed to read the dismissed inbox items: %w", err)
	}
	for _, it := range items {
		it.Category = inboxCategory(it)
	}
	items = filterCategories(items, nil, read.filters, nil, &reliantv1.ListInboxResponse{})

	open := make([]notify.OpenItem, 0, len(items))
	for _, it := range items {
		org, placed := read.itemOrg(it)
		if placed == placedUnknown {
			continue
		}
		o := notify.OpenItem{Item: it, Blocks: inboxItemBlocks(it)}
		if org != nil {
			o.OrgID = *org
		}
		open = append(open, o)
	}
	return open, nil
}
