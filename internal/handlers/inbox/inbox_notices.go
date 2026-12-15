// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Notices a workflow sent the person (inbox_notices, the notify tool): the one
// Inbox kind that is stored rather than derived from run state, because
// nothing else holds its text. Read-only: the person reads one and dismisses
// it (the Inbox's own dismissals, under "notice:<id>"); it also leaves the
// list when it expires.

// inboxNoticePrefix keys a notice: its stored id.
const inboxNoticePrefix = "notice:"

// maxInboxNotices bounds the notices one read lists: the newest. A workflow
// writes at most one or a few per run, so more than this unread is a backlog
// nobody reads, and the Inbox is capped at defaultInboxLimit anyway.
const maxInboxNotices = 50

// noticeItems is userID's notices that have not expired, those of an org the
// caller may no longer read (they left it, or a credential bound to another)
// left out. With no notice store wired it lists none.
func (s *Service) noticeItems(ctx context.Context, userID string) ([]*reliantv1.InboxItem, error) {
	if s.deps.InboxNotices == nil {
		return nil, nil
	}
	notices, err := s.deps.InboxNotices.ListInboxNotices(ctx, userID, time.Now().UTC(), maxInboxNotices)
	if err != nil {
		return nil, err
	}
	notices = authz.Visible(ctx, userID, notices, func(ctx context.Context, userID string, n *core.InboxNotice) bool {
		return authz.CanReadOwn(ctx, userID, n.OrgID)
	})
	items := make([]*reliantv1.InboxItem, 0, len(notices))
	for _, n := range notices {
		items = append(items, noticeItem(n))
	}
	return items, nil
}

// noticeItem is the Inbox item of one notice. It names its run only while the
// run's chat exists, so it never links to a run that cannot be opened.
func noticeItem(n *core.InboxNotice) *reliantv1.InboxItem {
	org := ""
	if n.OrgID != nil {
		org = *n.OrgID
	}
	it := &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE,
		ItemId:       inboxNoticePrefix + n.ID,
		ProjectId:    n.ProjectID,
		ProjectName:  n.ProjectName,
		WorkflowName: n.WorkflowName,
		WaitingSince: n.CreatedAt.UTC().Format(time.RFC3339Nano),
		Payload: &reliantv1.InboxItem_Notice{Notice: &reliantv1.InboxNotice{
			NoticeId: n.ID, Title: n.Title, BodyMd: n.BodyMD, Link: n.Link,
			ExpiresAt: n.ExpiresAt.UTC().Format(time.RFC3339Nano), OrgId: org,
		}},
	}
	if n.ChatLive {
		it.ChatId, it.RunId, it.ChatTitle = n.ChatID, n.RunID, n.ChatTitle
	}
	return it
}

// noticeOrg is the org a notice item belongs to, for ListInbox's org scope:
// the org of the run that sent it, nil for one of no org (the default org
// lists it).
func noticeOrg(it *reliantv1.InboxItem) (*string, bool) {
	if it.Kind != reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE {
		return nil, false
	}
	if org := it.GetNotice().GetOrgId(); org != "" {
		return &org, true
	}
	return nil, true
}
