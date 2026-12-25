// Copyright (c) 2026 Reliant Labs

package notify

import (
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// OpenItem is one item of a person's Inbox that they may read now.
type OpenItem struct {
	// Item is the Inbox's own, with its Category set.
	Item *reliantv1.InboxItem
	// OrgID is the org it is about; "" when it names none, which is then the
	// person's default org.
	OrgID string
	// Blocks is whether an agent is stopped until the person acts.
	Blocks bool
}

// group is what a person chooses a delivery for.
type group int

const (
	// groupNone is never sent: machine housekeeping.
	groupNone group = iota
	groupBlocked
	groupNeedsYou
	groupAutomations
	groupNotices
)

// group is the item's group. A kind this build does not know needs the person,
// so a new one is delivered without a change here.
func (o OpenItem) group() group {
	switch {
	case o.Item.GetCategory() == reliantv1.InboxCategory_INBOX_CATEGORY_HOUSEKEEPING:
		return groupNone
	case o.Blocks:
		return groupBlocked
	case o.Item.GetKind() == reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE:
		return groupNotices
	case o.Item.GetCategory() == reliantv1.InboxCategory_INBOX_CATEGORY_AUTOMATION:
		return groupAutomations
	}
	return groupNeedsYou
}

// since is when the item started waiting; zero when it does not say.
func (o OpenItem) since() time.Time {
	at, err := time.Parse(time.RFC3339Nano, o.Item.GetWaitingSince())
	if err != nil {
		return time.Time{}
	}
	return at
}

// marksUnread is whether the item's arrival marked its chat unread, so that a
// chat read since says the person may have seen it.
func (o OpenItem) marksUnread() bool {
	switch o.Item.GetKind() {
	case reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL:
		return true
	case reliantv1.InboxItemKind_INBOX_ITEM_KIND_QUESTION:
		return !o.Item.GetQuestion().GetAsync()
	}
	return false
}

// deliveryOf is when s sends the items of g.
func deliveryOf(s *core.NotificationChannel, g group) core.NotificationDelivery {
	switch g {
	case groupBlocked:
		return s.Blocked
	case groupNeedsYou:
		return s.NeedsYou
	case groupAutomations:
		return s.Automations
	case groupNotices:
		return s.Notices
	}
	return core.NotificationOff
}

// carries is whether s may send o at all: its group is on, and an org's
// connection carries only that org's items, so one org's names never pass
// through another org's workspace.
func carries(s *core.NotificationChannel, o OpenItem) bool {
	if s.ConnectionOrgID != "" && s.ConnectionOrgID != o.OrgID {
		return false
	}
	d := deliveryOf(s, o.group())
	return d == core.NotificationNow || d == core.NotificationDigest
}
