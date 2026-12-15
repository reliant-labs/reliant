// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/store"
)

// --- email threads ---

func (p pgStore) PutEmailMessages(ctx context.Context, rows []*store.GtmEmailMessage) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	for _, r := range rows {
		// A nil list is NULL to the driver; the columns are NOT NULL.
		if r.ToAddrs == nil {
			r.ToAddrs = []string{}
		}
		if r.CcAddrs == nil {
			r.CcAddrs = []string{}
		}
	}
	// A message stored already (the send's own, met again by a refresh) is
	// left as it is, but for the Message-ID header the send could not know.
	res, err := p.db.Bun().NewInsert().Model(&rows).
		On("CONFLICT (org_id, gmail_message_id) DO UPDATE").
		Set("rfc822_message_id = EXCLUDED.rfc822_message_id, updated_at = now()").
		Where("gtm_email_messages.rfc822_message_id = '' AND EXCLUDED.rfc822_message_id <> '' AND gtm_email_messages.item_id = EXCLUDED.item_id").
		Exec(ctx)
	if err != nil {
		if orm.ConstraintName(err) == store.GtmEmailMessageConstraintItemSameOrgFkey {
			return 0, &LinkError{Field: "item_id"}
		}
		return 0, classify(err, "put gtm email messages")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("put gtm email messages: %w", err)
	}
	return int(n), nil
}

func (p pgStore) HeldEmailMessageIDs(ctx context.Context, orgID string, gmailIDs []string) ([]string, error) {
	if len(gmailIDs) == 0 {
		return nil, nil
	}
	rows, err := store.ListGtmEmailMessage(ctx, p.db,
		orm.WhereEq(store.GtmEmailMessageFieldOrgID, orgID),
		orm.WhereIn(store.GtmEmailMessageFieldGmailMessageID, gmailIDs))
	if err != nil {
		return nil, fmt.Errorf("list held gtm email messages: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.GmailMessageID)
	}
	return out, nil
}

func (p pgStore) ListEmailMessages(ctx context.Context, orgID, itemID string, limit int) ([]*store.GtmEmailMessage, error) {
	// The newest limit, read newest first and returned oldest first.
	rows, err := store.ListGtmEmailMessage(ctx, p.db,
		orm.WhereEq(store.GtmEmailMessageFieldOrgID, orgID),
		orm.WhereEq(store.GtmEmailMessageFieldItemID, itemID),
		orm.WithOrderBy("sent_at DESC, id DESC", orm.Desc), pageOpts(limit, 0))
	if err != nil {
		return nil, fmt.Errorf("list gtm email messages: %w", err)
	}
	slices.Reverse(rows)
	return rows, nil
}

func (p pgStore) ListThreadMessages(ctx context.Context, orgID, threadID string, limit int) ([]*store.GtmEmailMessage, error) {
	if threadID == "" {
		return nil, nil
	}
	// Through the items sent in the thread (gtm_items_org_id_gmail_thread_id_idx),
	// then each one's messages (gtm_email_messages_org_id_item_id_sent_at_idx).
	var rows []*store.GtmEmailMessage
	q := p.db.Bun().NewSelect().Model(&rows).
		Where("? = ?", bun.Ident(store.GtmEmailMessageFieldOrgID), orgID).
		Where("? IN (SELECT id FROM gtm_items WHERE org_id = ? AND gmail_thread_id = ?)", bun.Ident(store.GtmEmailMessageFieldItemID), orgID, threadID).
		OrderExpr("sent_at DESC, id DESC")
	if limit > 0 {
		q = q.Limit(int64(limit))
	}
	if err := q.Scan(ctx); err != nil {
		return nil, fmt.Errorf("list gtm thread messages: %w", err)
	}
	slices.Reverse(rows)
	return rows, nil
}

func (p pgStore) RecordMessageRFC822ID(ctx context.Context, orgID, gmailMessageID, rfc822ID string) error {
	_, err := p.db.Exec(ctx, `UPDATE gtm_email_messages SET rfc822_message_id = $1, updated_at = now()
		WHERE org_id = $2 AND gmail_message_id = $3 AND rfc822_message_id = ''`,
		rfc822ID, orgID, gmailMessageID)
	return classify(err, "record gtm email message id")
}

func (p pgStore) RecordSendConnection(ctx context.Context, orgID, id, hash, connectionID string) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET gmail_connection_id = $1
		WHERE org_id = $2 AND id = $3 AND approval_hash = $4 AND approval_hash <> ''`,
		connectionID, orgID, id, hash)
	return execUpdated(res, err, "record gtm item send connection")
}

func (p pgStore) ListSentItemsInThread(ctx context.Context, orgID, threadID, sentBy string) ([]*store.GtmItem, error) {
	rows, err := store.ListGtmItem(ctx, p.db,
		orm.WhereEq(store.GtmItemFieldOrgID, orgID),
		orm.WhereEq(store.GtmItemFieldGmailThreadID, threadID),
		orm.WhereEq(store.GtmItemFieldSentBy, sentBy),
		orm.WhereEq(store.GtmItemFieldStatus, string(ItemSent)),
		orm.WithOrderBy("sent_at ASC, id ASC", orm.Asc), orm.WithLimit(maxThreadItems))
	if err != nil {
		return nil, fmt.Errorf("list gtm items in thread: %w", err)
	}
	return rows, nil
}

func (p pgStore) RecordThreadID(ctx context.Context, orgID, itemID, threadID string) error {
	_, err := p.db.Exec(ctx, `UPDATE gtm_items SET gmail_thread_id = $1
		WHERE org_id = $2 AND id = $3 AND status = $4 AND gmail_thread_id = ''`,
		threadID, orgID, itemID, string(ItemSent))
	return classify(err, "record gtm item thread id")
}

func (p pgStore) SetItemReplyState(ctx context.Context, orgID, itemID string, needsResponse bool, lastInboundAt *time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET needs_response = $1, last_inbound_at = $2
		WHERE org_id = $3 AND id = $4`, needsResponse, lastInboundAt, orgID, itemID)
	return deleted(res, err, "set gtm item reply state")
}

func (p pgStore) DismissItemResponse(ctx context.Context, orgID, itemID, by string, at time.Time) error {
	res, err := p.db.Exec(ctx, `UPDATE gtm_items SET needs_response = false, response_dismissed_at = $1, response_dismissed_by = $2
		WHERE org_id = $3 AND id = $4 AND status = $5`, at, by, orgID, itemID, string(ItemSent))
	return deleted(res, err, "dismiss gtm item response")
}
